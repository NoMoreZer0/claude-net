package main

import (
	"fmt"
	"math"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// sec puts an event at a second of the session.
func sec(s int, e Event) Event {
	e.T = time.Unix(int64(s), 0)
	return e
}

func changeEvents(s int, agent, path string) []Event {
	id := fmt.Sprint(agent, s, path)
	call, done := ev(EvCall, agent, id), ev(EvResult, agent, id)
	call.Changes, done.Ran = []change{{path, true}}, true
	call.Paths, call.Explicit = []string{path}, true
	return []Event{sec(s, call), sec(s, done)}
}

func changeFile(w *World, s int, agent, path string) {
	for _, e := range changeEvents(s, agent, path) {
		w.Apply(e, true)
	}
}

// guessFile is a change like that, but it was read out of a shell command.
func guessFile(w *World, s int, agent, path string) {
	evs := changeEvents(s, agent, path)
	evs[0].Changes[0].sure, evs[0].Explicit = false, false
	for _, e := range evs {
		w.Apply(e, true)
	}
}

// play applies steps such as "x edits 5, y ends 6" to a new world. An edit is to
// /p/a.go unless the step names another file. The agents x and y start at second
// 1, unless there is a step for it.
func play(repo *Repo, steps string) *World {
	w := newWorld(repo)
	kinds := map[string]Kind{"starts": EvSpawn, "ends": EvFinish, "fails": EvFail, "calls": EvCall, "says": EvText, "idles": EvIdle}
	for _, id := range []string{"x", "y"} {
		if !strings.Contains(steps, id+" starts") {
			steps = id + " starts 1, " + steps
		}
	}
	for _, step := range strings.Split(steps, ", ") {
		var s int
		f := strings.Fields(step + " /p/a.go")
		fmt.Sscan(f[2], &s)
		agent := strings.TrimPrefix(f[0], "main")
		if f[1] == "edits" {
			changeFile(w, s, agent, f[3])
			continue
		}
		call := ""
		if f[1] == "calls" {
			call = step
		}
		w.Apply(sec(s, ev(kinds[f[1]], agent, call)), true)
	}
	return w
}

// clashText is like "a.go x5>y9": x changed it at second 5, then y at 9.
func clashText(w *World) string {
	name := func(l lastChange) string {
		if l.agent == w.Main {
			return fmt.Sprint("main", l.at.Unix())
		}
		return fmt.Sprint(l.agent.ID, l.at.Unix())
	}
	var out []string
	for _, c := range w.clashes() {
		out = append(out, w.short(c.path)+" "+name(c.first)+">"+name(c.last))
	}
	return strings.Join(out, ", ")
}

func TestWhenItWarns(t *testing.T) {
	for _, c := range [][2]string{
		{"x edits 5, y edits 9", "a.go x5>y9"},
		{"x edits 5, y edits 9, x edits 11", "a.go y9>x11"},
		{"x edits 5, x edits 6", ""},
		{"x edits 5, y edits 4", "a.go y4>x5"}, // the logs are read one after the other

		{"x edits 5, y edits 9, x edits 10 /p/src/b.go, y edits 11 /p/src/b.go, x edits 12", "a.go y9>x12, src/b.go x10>y11"},

		// One picks up after the other
		{"x edits 5, x ends 6, y edits 9", ""},
		{"x edits 5, x fails 6, y edits 9", ""},
		{"x edits 5, y starts 7, y edits 9", ""},

		// Given new work
		{"x edits 5, x ends 6, x calls 7, y edits 9", "a.go x5>y9"},
		{"x edits 5, x ends 6, y edits 9, x calls 12, x edits 13", ""},

		// Silent for more than ten minutes
		{"x edits 5, y says 300, y says 600, y edits 605", "a.go x5>y605"},
		{"x edits 5, y says 300, y says 600, y edits 606", ""},
		{"x says 5, y edits 9, y says 300, y says 600, x edits 700", ""},

		// The main session
		{"main edits 5, x edits 9", "a.go main5>x9"},
		{"main edits 5, x starts 7, x edits 9", ""},
		{"x edits 5, main idles 6, main edits 9", "a.go x5>main9"},
		{"x edits 5, x ends 6, main edits 9", ""},

		// Other places
		{"x edits 5, y edits 9 /p/.claude/worktrees/w/a.go", ""},
		{"x edits 5 /etc/hosts, y edits 9 /etc/hosts", ""},
		{"x edits 5 /p/src, y edits 9 /p/src", ""},
		{"x edits 5 /p/src/new.go, y edits 9 /p/src/new.go", "src/new.go x5>y9"},
	} {
		if got := clashText(play(testRepo(), c[0])); got != c[1] {
			t.Errorf("%s\n got %q\nwant %q", c[0], got, c[1])
		}
	}
}

func TestThreeAgentsOneFile(t *testing.T) {
	w := play(testRepo(), "z starts 1, x edits 5, y edits 7, z edits 9")
	if got := clashText(w); got != "a.go y7>z9, a.go x5>z9, a.go x5>y7" {
		t.Fatal(got)
	}
}

func TestFoldedFolderIsNotAConflict(t *testing.T) {
	var many []string
	for i := 0; i < 5000; i++ {
		many = append(many, fmt.Sprintf("d%d/sub/f%d.go", i%50, i))
	}
	w := play(buildRepo("/p", many), "x edits 5 /p/d1/sub/f1.go, y edits 9 /p/d1/sub/f51.go")
	if got := clashText(w); got != "" {
		t.Fatalf("two files that share a dot: %s", got)
	}
}

func TestOnlyRealChangesCount(t *testing.T) {
	for _, c := range []struct {
		sure, ran bool
		want      string
	}{
		{true, false, ""},
		{true, true, ""},
		{false, false, ""},
		{false, true, "a.go x5>y9"}, // it may have written before it failed
	} {
		w := play(testRepo(), "x edits 5")
		evs := changeEvents(9, "y", "/p/a.go")
		evs[0].Changes[0].sure = c.sure
		evs[1].Err, evs[1].Ran = true, c.ran
		for _, e := range evs {
			w.Apply(e, true)
		}
		if got := clashText(w); got != c.want {
			t.Errorf("%+v: got %q", c, got)
		}
	}
}

func TestConflictsFollowTheLogNotTheClock(t *testing.T) {
	for _, how := range []string{"at once", "played", "live, after a long silence"} {
		w := newWorld(testRepo())
		evs := []Event{sec(1, ev(EvSpawn, "x", "")), sec(1, ev(EvSpawn, "y", ""))}
		evs = append(evs, changeEvents(5, "x", "/p/a.go")...)
		evs = append(evs, changeEvents(9, "y", "/p/a.go")...)
		evs = append(evs, changeEvents(11, "x", "/p/a.go")...)
		for i, e := range evs {
			w.Apply(e, how == "at once")
			if how == "live, after a long silence" && i == 3 {
				if w.RetireStale(time.Unix(5000, 0), staleAfter); w.Active() != 0 {
					t.Fatal("the agents should count as finished on screen")
				}
			}
		}
		if got := clashText(w); got != "a.go y9>x11" {
			t.Errorf("%s: %q", how, got)
		}
	}
}

// conflictLog returns the conflict entries in an agent's history.
func conflictLog(a *Agent) []string {
	var out []string
	for _, e := range a.Log {
		if e.Kind == EvConflict {
			out = append(out, e.Text)
		}
	}
	return out
}

func TestConflictText(t *testing.T) {
	at := func(s int64) string { return time.Unix(s, 0).Local().Format("15:04:05") }
	start := func(typ, desc string, others ...string) *World {
		w := newWorld(testRepo())
		for i, typ := range others {
			e := sec(1, ev(EvSpawn, fmt.Sprint("other", i), ""))
			e.AgentType = typ
			w.Apply(e, true)
		}
		x, y := sec(1, ev(EvSpawn, "x", "")), sec(1, ev(EvSpawn, "y", ""))
		x.AgentType, x.Desc = typ, desc
		y.AgentType, y.Desc = "developer", "Write it"
		w.Apply(x, true)
		w.Apply(y, true)
		changeFile(w, 5, "x", "/p/a.go")
		guessFile(w, 9, "y", "/p/a.go")
		return w
	}
	w := start("tester", "Check it")
	x, y := w.byID["x"], w.byID["y"]
	last := w.Ticker[len(w.Ticker)-1]
	if last.Who != "developer" || !last.Warn || last.Text != "! a.go probably edited, tester edited it "+at(5) {
		t.Errorf("%+v", last)
	}
	if got := conflictLog(x); len(got) != 1 || got[0] != "! a.go edited "+at(5)+", developer probably edited it "+at(9) {
		t.Errorf("x: %q", got)
	}
	if got := conflictLog(y); len(got) != 1 || got[0] != "! a.go probably edited "+at(9)+", tester edited it "+at(5) {
		t.Errorf("y: %q", got)
	}

	changeFile(w, 11, "x", "/p/a.go")
	warnings := 0
	for _, l := range w.Ticker {
		if l.Warn {
			warnings++
		}
	}
	if warnings != 1 {
		t.Errorf("%d warnings for one conflict", warnings)
	}
	for _, a := range []*Agent{x, y} {
		if got := conflictLog(a); len(got) != 1 || !strings.Contains(got[0], at(11)) || strings.Contains(got[0], at(5)) || a.rev == 0 {
			t.Errorf("%s should have the new time: %q, rev %d", a.ID, got, a.rev)
		}
	}

	// Two of a kind are told apart.
	if got := conflictLog(start("developer", "Test it").byID["y"]); !strings.Contains(got[0], `developer "Test it" edited it`) {
		t.Errorf("%q", got)
	}
	if got := conflictLog(start("developer", "").byID["y"]); !strings.Contains(got[0], "another developer edited it") {
		t.Errorf("%q", got)
	}
	w = start("tester", "Check it", "developer", "developer")
	if got := conflictLog(w.byID["x"]); !strings.Contains(got[0], `developer "Write it" probably edited it`) {
		t.Errorf("there are three developers: %q", got)
	}
	if last := w.Ticker[len(w.Ticker)-1].Text; !strings.Contains(last, "tester edited it") {
		t.Errorf("but one tester: %q", last)
	}
	if got := conflictLog(start("tester", "", "tester").byID["y"]); !strings.Contains(got[0], ", tester edited it") {
		t.Errorf("nothing tells the testers apart, and the reader isn't one: %q", got)
	}
	if got := conflictLog(start("claude", "Look around").byID["y"]); !strings.Contains(got[0], `claude "Look around" edited it`) {
		t.Errorf("the main session is claude too: %q", got)
	}
	w = newWorld(testRepo())
	z := sec(1, ev(EvSpawn, "z", ""))
	z.AgentType = w.Main.Type
	w.Apply(z, true)
	changeFile(w, 5, "", "/p/a.go")
	changeFile(w, 9, "z", "/p/a.go")
	if got := conflictLog(w.byID["z"]); len(got) != 1 || !strings.Contains(got[0], "the main session edited it") {
		t.Errorf("%q", got)
	}
}

func TestLongPathKeepsItsEnd(t *testing.T) {
	w := newWorld(testRepo())
	got := w.short("/p/" + strings.Repeat("deep/", 40) + "a.go")
	if !strings.HasSuffix(got, "deep/a.go") || !strings.HasPrefix(got, "…") || len([]rune(got)) > 50 {
		t.Fatalf("%q", got)
	}
}

func TestConflictIsOnTheMap(t *testing.T) {
	w := play(testRepo(), "x edits 5 /p/src/b.go, y edits 9 /p/src/b.go, x edits 11 /p/src/new.go, y edits 12 /p/src/new.go")
	guessFile(w, 13, "x", "/p/src/named.go") // only commands name this one, so it gets its dot now
	guessFile(w, 14, "y", "/p/src/named.go")
	var got []string
	for _, c := range w.clashes() {
		got = append(got, w.Repo.Nodes[c.node].Path)
	}
	if !slices.Equal(got, []string{"src/named.go", "src/new.go", "src/b.go"}) {
		t.Fatal(got)
	}
}

func TestConflictsHaveALimit(t *testing.T) {
	w := newWorld(testRepo())
	for i := 0; i < 40; i++ {
		id := fmt.Sprint("a", i)
		w.Apply(sec(1, ev(EvSpawn, id, "")), true)
		changeFile(w, 5+i, id, "/p/a.go")
	}
	if n := len(w.clashes()); n != 500 { // of 780 pairs
		t.Fatalf("%d conflicts", n)
	}
}

func TestDeletingClearsConflicts(t *testing.T) {
	for _, c := range [][2]string{{"x", "y"}, {"y", "x"}} { // the first to change it, then the last
		id, stays := c[0], c[1]
		w := play(testRepo(), "x edits 5, y edits 9, "+id+" ends 10")
		if got := clashText(w); got != "a.go x5>y9" {
			t.Fatalf("it should stay when %s finishes: %q", id, got)
		}
		w.Remove(w.byID[id], 0)
		if got := clashText(w); got != "" {
			t.Errorf("while %s falls apart: %q", id, got)
		}
		run4(&UI{}, w)
		if got := clashText(w); got != "" || ids(w) != stays {
			t.Errorf("%s is gone: %q", id, got)
		}
		w.Apply(sec(20, ev(EvCall, id, "more")), false)
		if got := clashText(w); got != "a.go x5>y9" {
			t.Errorf("%s is back: %q", id, got)
		}
	}
}

// screen is the text on a canvas, one line per row, without the dots.
func screen(c *Canvas) []string {
	var rows []string
	for y := 0; y < c.H; y++ {
		var b strings.Builder
		for _, p := range c.text[y*c.W : (y+1)*c.W] {
			if p.isText {
				b.WriteRune(p.r)
			} else {
				b.WriteByte(' ')
			}
		}
		rows = append(rows, b.String())
	}
	return rows
}

// colorOf is the colour of some text in a row, black if it isn't there.
func colorOf(c *Canvas, y int, text string) RGB {
	i := strings.Index(screen(c)[y], text)
	if i < 0 {
		return RGB{}
	}
	return c.text[y*c.W+utf8.RuneCountInString(screen(c)[y][:i])].fg
}

// onMap is the text between the header and the bottom lines, which name the
// files as well.
func onMap(c *Canvas) string {
	return strings.Join(screen(c)[1:max(1, c.H-tickerRows)], "\n")
}

func TestConflictOnScreen(t *testing.T) {
	for _, c := range []struct {
		steps, header string
		names         []string
	}{
		{"x edits 5", "", nil},
		{"x edits 5, y edits 9", "   1 conflict   ", []string{"! a.go"}},
		{"x edits 5, y edits 9, x edits 10 /p/src/b.go, y edits 11 /p/src/b.go", "   2 conflicts   ", []string{"! a.go", "! b.go"}},
	} {
		w := play(testRepo(), c.steps)
		w.Settle()
		cv := newCanvas(200, 50)
		draw(cv, w, Status{Mode: "LIVE"}, &UI{follow: true})
		if c.header == "" && strings.Contains(strings.Join(screen(cv), "\n"), "conflict") {
			t.Errorf("%s: there is none to speak of", c.steps)
		}
		if !strings.Contains(screen(cv)[0], c.header) {
			t.Errorf("%s: header %q", c.steps, screen(cv)[0])
		}
		if n := strings.Count(onMap(cv), "! "); n != len(c.names) {
			t.Errorf("%s: %d names on the map", c.steps, n)
		}
		for _, name := range c.names {
			if !strings.Contains(onMap(cv), name+" ") {
				t.Errorf("%s: %q is not on the map", c.steps, name)
			}
		}
		if c.names != nil && (colorOf(cv, 0, c.header[3:]) != yellow || colorOf(cv, cv.H-1, "! ") != yellow) {
			t.Errorf("%s: it should be yellow at the top and at the bottom", c.steps)
		}
	}
}

func TestConflictNamesAreLimited(t *testing.T) {
	var files []string
	for i := 0; i < 7; i++ {
		files = append(files, fmt.Sprintf("dir%d/f%d.go", i, i))
	}
	repo := buildRepo("/p", files)
	repo.layout()
	w := play(repo, "z starts 1, x says 2")
	for i, f := range files {
		changeFile(w, 10+i*2, "x", "/p/"+f)
		changeFile(w, 11+i*2, "y", "/p/"+f)
	}
	changeFile(w, 40, "z", "/p/dir6/f6.go") // a third agent at the same file
	w.Settle()
	c := newCanvas(200, 50)
	draw(c, w, Status{}, &UI{follow: true})
	if n := len(w.clashes()); n != 9 {
		t.Fatalf("%d conflicts", n)
	}
	got := strings.Count(onMap(c), "! f")
	if got < 1 || got > 5 {
		t.Errorf("%d names", got)
	}
	for _, old := range []string{"! f0.go", "! f1.go"} {
		if strings.Contains(onMap(c), old) {
			t.Errorf("%s should make way for later ones", old)
		}
	}
	if n := strings.Count(onMap(c), "! f6.go"); n != 1 {
		t.Errorf("the file of three agents is named %d times", n)
	}
}

// neighbours has five files in conflict that lie close together, as those of a
// deep folder do in a big project.
func neighbours() *World {
	var files []string
	for i := 0; i < 90; i++ {
		files = append(files, fmt.Sprintf("dir%d/part%d/x%d.go", i%6, i%18, i))
	}
	for i := 0; i < 5; i++ {
		files = append(files, fmt.Sprintf("src/ui/shared/f%d.go", i))
	}
	repo := buildRepo("/p", files)
	repo.layout()
	w := play(repo, "x says 2")
	for i, f := range files[90:] {
		changeFile(w, 10+i, "x", "/p/"+f)
		changeFile(w, 20+i, "y", "/p/"+f)
	}
	w.Settle()
	return w
}

// mapView is a view of the map alone, moved by some dots.
func mapView(w *World, dx, dy float64) *view {
	return &view{c: newCanvas(200, 50), w: w, cx: 200 + dx, cy: 100 + dy, hw: 200, hh: 100, unit: 100, cam: camera{0, 0, 1}, x1: 200, y0: 1, y1: 47}
}

// everyPlace has all the places in a cell, each rounded down and up.
func everyPlace(check func(dx, dy float64)) {
	for i := 0; i < 32; i++ {
		check(float64(i%4/2)+float64(i%2)*0.6, float64(i/8)+float64(i/4%2)*0.6)
	}
}

func TestConflictNamePlaces(t *testing.T) {
	w := play(testRepo(), "x edits 5, y edits 9")
	var taken [][4]int
	for _, want := range []string{"right", "left", "below", "above", "nowhere"} {
		v, got := mapView(w, 0, 0), "nowhere"
		v.occupied = append(v.occupied, taken...)
		v.conflictNames()
		fx, fy := v.file(w.clashes()[0].node)
		for y, row := range screen(v.c) {
			x := strings.Index(row, "! a.go")
			switch {
			case x < 0:
				continue
			case y > int(fy)/4:
				got = "below"
			case y < int(fy)/4:
				got = "above"
			case x > int(fx)/2:
				got = "right"
			default:
				got = "left"
			}
			taken = append(taken, [4]int{x, y, x + 6, y + 1})
		}
		if got != want {
			t.Errorf("got %s want %s", got, want)
		}
	}
}

func TestLongNameIsCut(t *testing.T) {
	long := strings.Repeat("abcdefghi_", 5)
	v := mapView(play(testRepo(), "x edits 5 /p/"+long+".go, y edits 9 /p/"+long+".go"), 0, 0)
	v.conflictNames()
	if got := strings.TrimSpace(onMap(v.c)); got != "! "+long[:23]+"…" {
		t.Errorf("got %q", got)
	}
}

func TestNamesStayReadable(t *testing.T) {
	name := regexp.MustCompile(`! f\d\.go`)
	check := func(v *view) {
		v.core()
		v.conflictNames()
		text := onMap(v.c)
		if n := len(name.FindAllString(text, -1)); n == 0 || n != strings.Count(text, "!") {
			t.Fatalf("%d names, %d of them whole, when moved by %v, %v dots", strings.Count(text, "!"), n, v.cx-200, v.cy-100)
		}
		for i, p := range v.c.text {
			if p.isText && v.c.bits[lHot][i] != 0 {
				t.Fatalf("%q hides a ring when moved by %v, %v dots", p.r, v.cx-200, v.cy-100)
			}
		}
	}
	crowd, one, same := neighbours(), play(testRepo(), "x edits 5 /p/f0.go, y edits 9 /p/f0.go"), neighbours()
	for _, c := range same.conflicts { // as files are that have no dot of their own
		c.node = same.conflicts[0].node
	}
	everyPlace(func(dx, dy float64) {
		check(mapView(crowd, dx, dy))
		check(mapView(same, dx, dy))
		v := mapView(one, dx, dy) // too narrow for a name beside its ring
		x, _ := v.file(one.conflicts[0].node)
		v.x0, v.x1 = int(x)/2-6, int(x)/2+7
		check(v)
	})
}

// A cell shows only its top layer, so a ring could hide the dot inside of it.
func TestRingShowsItsFile(t *testing.T) {
	check := func(w *World) {
		everyPlace(func(dx, dy float64) {
			v := mapView(w, dx, dy)
			v.core()
			shown := func(fx, fy float64) RGB { // the colour of a dot, black if there is none
				x, y := int(math.Round(fx)), int(math.Round(fy))
				c := v.c.at(y/4*v.c.W + x/2)
				if c.r < 0x2800 || uint8(c.r-0x2800)&brailleBit[y%4][x%2] == 0 {
					return RGB{}
				}
				return c.fg
			}
			for _, f := range w.clashes() {
				x, y := v.file(f.node)
				if shown(x, y) == (RGB{}) {
					t.Errorf("the dot of %s is hidden at %v, %v", f.path, x, y)
				}
				if shown(x+ringSize, y) != yellow {
					t.Errorf("%s has no ring at %v, %v", f.path, x, y)
				}
			}
		})
	}
	check(neighbours())
	unknown := play(testRepo(), "x says 2") // only commands name the file, so it isn't on the map yet
	guessFile(unknown, 5, "x", "/p/new.go")
	guessFile(unknown, 9, "y", "/p/new.go")
	check(unknown)
}

func TestConflictInHistory(t *testing.T) {
	w := play(testRepo(), "x edits 5, y edits 9")
	w.Settle()
	c, u := newCanvas(200, 50), &UI{Picked: true, ID: "y", Open: true, follow: true}
	for _, s := range []int{5, 11} { // y does nothing in between, but its history changes
		if s != 5 {
			changeFile(w, s, "x", "/p/a.go")
		}
		draw(c, w, Status{}, u)
		want := "another t edited it " + time.Unix(int64(s), 0).Local().Format("15:04:05")
		if !strings.Contains(onMap(c), want) {
			t.Errorf("%q is not in the open history", want)
		}
	}
}

func TestConflictDrawsAtAnySize(t *testing.T) {
	w := play(testRepo(), "x edits 5, y edits 9, x edits 10 /p/src/b.go, y edits 11 /p/src/b.go")
	w.Settle()
	named := 0
	drawAnySize(w, func(c *Canvas, u *UI) {
		for _, row := range strings.Split(onMap(c), "\n") {
			r := []rune(row)
			if u.logX >= 0 && u.logX < len(r) {
				r = r[:u.logX] // the history beside the map wraps its lines
			}
			s := string(r)
			whole := strings.Count(s, "! a.go") + strings.Count(s, "! b.go")
			if strings.Count(s, "!") != whole {
				t.Fatalf("%dx%d: something covers a name: %q", c.W, c.H, s)
			}
			named += whole
		}
	})
	if named == 0 {
		t.Fatal("no name was ever drawn, so this test proves nothing")
	}
}

func TestConflictTextIsSafe(t *testing.T) {
	bad := "\x1b]0;T\a\u009b2J\u202e\u200b\u0301字"
	w := play(testRepo(), "x says 2")
	changeFile(w, 5, "x", "/p/"+bad)
	changeFile(w, 9, "y", "/p/"+bad)
	w.Settle()
	for _, open := range []bool{false, true} { // on the map, then in the history
		c := newCanvas(200, 50)
		draw(c, w, Status{}, &UI{Picked: open, ID: "y", Open: open, follow: true})
		if !strings.Contains(onMap(c), "! ]0;T2J") || !strings.Contains(strings.Join(screen(c)[c.H-tickerRows:], ""), "0;T") {
			t.Fatal("the name isn't on screen, so this test proves nothing")
		}
		out := c.flush()
		for _, r := range []string{"\x1b]", "\a", "\u009b", "\u202e", "\u200b", "\u0301", "字"} {
			if strings.Contains(out, r) {
				t.Errorf("%q reached the terminal", r)
			}
		}
	}
}
