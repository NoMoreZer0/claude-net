package main

import (
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// shown is an overview of n made-up projects, each with two sessions.
func shown(n int) *overview {
	v := &overview{}
	for i := 0; i < n; i++ {
		t := &tile{dir: fmt.Sprint("dir", i), open: 2}
		t.p = &project{cwd: fmt.Sprintf("/work/shop%d", i), w: twoSessions(), u: &UI{follow: true}}
		t.p.u.post = &post{project: t.p.cwd}
		for _, id := range []string{"s1", "s2"} { // their logs stay empty
			t.p.on = append(t.p.on, newFeed(Session{File: os.DevNull, ID: id}))
		}
		v.tiles = append(v.tiles, t)
	}
	if n > 0 {
		v.pick = v.tiles[0]
	}
	return v
}

// fly lets the overview run for as long as a tile needs to grow.
func fly(v *overview) {
	for i := 0; i < 20; i++ {
		v.advance(time.Unix(20, 0), 0, 0.05)
	}
}

func TestGrid(t *testing.T) {
	for _, c := range [][5]int{ // projects, width, height, columns, rows
		{1, 200, 50, 1, 1}, {2, 200, 50, 2, 1}, {2, 80, 50, 1, 2}, {3, 200, 50, 3, 1}, {4, 200, 50, 2, 2}, {6, 200, 50, 3, 2}, {0, 200, 50, 1, 1},
		{4, 200, 48, 2, 2}, {9, 200, 48, 5, 2}, // names need width, but not at any price
	} {
		if cols, rows := grid(c[0], c[1], c[2]); cols != c[3] || rows != c[4] {
			t.Errorf("%d projects on %dx%d: %dx%d, want %dx%d", c[0], c[1], c[2], cols, rows, c[3], c[4])
		}
	}
	for n := 0; n <= 40; n++ {
		for w := 1; w < 250; w += 7 {
			for h := 1; h < 80; h += 3 {
				cols, rows := grid(n, w, h)
				if cols < 1 || rows < 1 || cols > 1 && w/cols < 30 || rows > 1 && h/rows < 9 {
					t.Fatalf("%d projects on %dx%d: %dx%d tiles are too small", n, w, h, cols, rows)
				}
				if cols*rows < n && (w/(cols+1) >= 30 || h/(rows+1) >= 9) {
					t.Fatalf("%d projects on %dx%d: %dx%d leaves some out, and there is room", n, w, h, cols, rows)
				}
			}
		}
	}
}

func TestOverviewKeys(t *testing.T) {
	v, c := shown(5), newCanvas(200, 50) // three above two
	v.draw(c, false)
	press := func(keys string) {
		for _, k := range strings.Fields(keys) {
			v.handle(input{key: k}, c.W)
			v.draw(c, false)
		}
	}
	for _, s := range []struct {
		keys string
		want int
	}{
		{"right", 1}, {"l", 2}, {"right", 3}, {"left", 2}, {"down", 4}, {"down", 4}, {"up", 1}, {"k", 1}, {"h", 0}, {"left", 0}, {"j", 3}, {"j", 3},
		{"up tab", 1}, {"backtab", 0}, {"wheeldown", 1}, {"wheelup", 0}, {"esc", 0}, {"down right right right", 4},
	} {
		if press(s.keys); v.pick != v.tiles[s.want] || v.in != nil {
			t.Fatalf("%s: at %d, want %d", s.keys, slices.Index(v.tiles, v.pick), s.want)
		}
	}
	if v.typing() || v.handle(input{key: "q"}, c.W) {
		t.Error("q should end the program")
	}

	u := v.pick.p.u
	press("enter")
	if fly(v); v.in != v.pick || v.zoom != 1 {
		t.Fatal("enter should fly in")
	}
	if v.draw(c, false); !strings.Contains(screen(c)[0], "LIVE") || !strings.Contains(screen(c)[0], "shop4  2 sessions") {
		t.Errorf("which project is this? %q", screen(c)[0])
	}
	if v.draw(c, true); !strings.Contains(screen(c)[0], "PAUSED") {
		t.Error("nothing says that it is paused")
	}
	press("down enter") // an agent of this project
	if !u.Picked || !u.Open || v.pick != v.tiles[4] {
		t.Error("inside, the keys belong to the project")
	}
	u.Writing = true
	v.handle(input{key: "q"}, c.W)
	if !v.typing() || string(u.draft) != "q" {
		t.Errorf("typed %q", string(u.draft))
	}
	press("esc") // closes the box
	press("esc") // the panel
	if u.Writing || u.Open || !u.Picked || v.out {
		t.Errorf("esc takes one step at a time: %+v", u)
	}
	press("esc") // unpicks
	if u.Picked || v.out {
		t.Error("esc should first let go of the agent")
	}
	press("esc")
	if !v.out {
		t.Error("nothing is open or picked, so esc should fly out")
	}
	if fly(v); v.in != nil || v.pick != v.tiles[4] {
		t.Error("back at the overview, where it was")
	}

	v.handle(input{key: "click", x: 199, y: 3}, c.W)
	v.advance(time.Unix(20, 0), 0, 0.1)
	if v.in != v.tiles[2] || v.pick != v.in {
		t.Fatal("a click on a tile should fly in")
	}
	press("esc") // turns around halfway
	v.advance(time.Unix(20, 0), 0, 0.05)
	at := v.zoom
	if !v.out || at <= 0 || at >= 1 {
		t.Errorf("out %v at %v", v.out, at)
	}
	if v.handle(input{key: "click", x: 5, y: 3}, c.W); v.in != v.tiles[2] || !v.out {
		t.Fatal("a click went to a project that is hidden below it")
	}
	press("enter") // and once more
	if v.zoom != at {
		t.Error("it should turn around where it is")
	}
	if fly(v); v.zoom != 1 || v.in != v.tiles[2] {
		t.Error("it should have turned around")
	}
	v.draw(c, false)
	press("esc")
	v.advance(time.Unix(20, 0), 0, 0.1)
	press("left enter")
	if v.in != v.tiles[1] || v.zoom != 0 || v.out {
		t.Error("another one can grow while that one is on its way back")
	}
	press("esc")
	fly(v)
	press("right enter")
	v.advance(time.Unix(20, 0), 0, 0.1)
	hub := v.in.p.u.hubs[0] // as it was the last time
	if v.handle(input{key: "click", x: hub.x, y: hub.y}, c.W); v.in.p.u.Picked {
		t.Error("clicks have to wait until it is there")
	}
	press("esc")
	fly(v)
	for _, at := range [][2]int{{5, 0}, {5, 49}, {190, 40}} {
		if v.handle(input{key: "click", x: at[0], y: at[1]}, c.W); v.in != nil {
			t.Errorf("there is no project at %v", at)
		}
	}

	press("paste")
	if !v.typing() {
		t.Error("pasted text isn't a command")
	}
	press("enter down pasted")
	if v.in != nil || v.pick != v.tiles[2] || v.typing() {
		t.Error("pasted text should do nothing")
	}
	v.pick.p = nil // still loading
	if press("enter"); v.in != nil {
		t.Error("there is nothing to fly into yet")
	}
	v = shown(0)
	press("down enter esc tab")
}

// Neither a long name nor an error should push out that it is paused.
func TestHeaderInsideAProject(t *testing.T) {
	v, c := shown(1), newCanvas(100, 30)
	v.pick.p.cwd, v.pick.err = "/work/"+strings.Repeat("long", 40), errors.New("it is gone")
	v.enter(v.pick)
	fly(v)
	if v.draw(c, true); !strings.Contains(screen(c)[0], strings.Repeat("long", 5)+"lon…  2 sessions  PAUSED  can't read a log: it is gone") {
		t.Errorf("header %q", screen(c)[0])
	}
}

// Pasted text can hold anything, also what would leave the project.
func TestPasteInsideAProject(t *testing.T) {
	v, c := shown(1), newCanvas(200, 50)
	v.draw(c, false)
	v.handle(input{key: "enter"}, c.W)
	fly(v)
	for _, k := range []string{"paste", "esc", "x"} {
		v.handle(input{key: k}, c.W)
	}
	if v.out || !v.typing() {
		t.Error("pasted text left the project")
	}
	v.handle(input{key: "pasted"}, c.W)
	if v.handle(input{key: "esc"}, c.W); !v.out || v.typing() {
		t.Error("the text is over, so esc is a key again")
	}
}

func TestOverviewDrawsAtAnySize(t *testing.T) {
	for _, n := range []int{0, 1, 2, 5, 20} {
		for _, s := range [][2]int{{1, 1}, {3, 9}, {20, 6}, {60, 5}, {45, 8}, {31, 12}, {80, 24}, {200, 50}, {400, 120}} {
			v, c := shown(n), newCanvas(s[0], s[1])
			seen := map[*tile]bool{}
			for i := 0; i < max(1, n); i++ {
				v.draw(c, false)
				c.flush()
				if n > 0 && v.pick.w == 0 {
					t.Fatalf("%d projects on %v: the picked one isn't shown", n, s)
				}
				for _, a := range v.tiles {
					if a.w > 0 {
						seen[a] = true
					}
				}
				checkTiles(t, v, c)
				v.handle(input{key: "right"}, c.W)
			}
			if len(seen) != n {
				t.Errorf("%d projects on %v: only %d can be reached", n, s, len(seen))
			}
			v.handle(input{key: "enter"}, c.W)
			for i := 0; i < 40; i++ {
				v.advance(time.Unix(20, 0), 0.05, 0.05)
				v.draw(c, i%2 == 0)
				c.flush()
				if i == 20 {
					v.handle(input{key: "esc"}, c.W)
				}
			}
			if v.in != nil {
				t.Errorf("%d projects on %v: still inside", n, s)
			}
		}
	}
}

// checkTiles fails if tiles overlap, or if there is anything but lines between them.
func checkTiles(t *testing.T, v *overview, c *Canvas) {
	t.Helper()
	of := make([]*tile, c.W*c.H)
	for _, a := range v.tiles {
		for y := a.y; y < a.y+a.h; y++ {
			for x := a.x; x < a.x+a.w; x++ {
				if of[y*c.W+x] != nil {
					t.Fatalf("two tiles at %d,%d", x, y)
				}
				of[y*c.W+x] = a
			}
		}
	}
	top, bottom := 1, c.H-1
	if c.H < 6 { // no room for the header
		top, bottom = 0, c.H
	}
	for y := top; y < bottom; y++ {
		for x := 0; x < c.W; x++ {
			if p := c.at(y*c.W + x); of[y*c.W+x] == nil && len(v.tiles) > 0 && !strings.ContainsRune(" │─┼", p.r) {
				t.Fatalf("%q at %d,%d of %dx%d, between the tiles", p.r, x, y, c.W, c.H)
			}
		}
	}
}

// The map glides into the place it has on the full screen, so nothing jumps when
// the list and the header appear.
func TestTileGrowsIntoTheScreen(t *testing.T) {
	for _, s := range [][2]int{{200, 50}, {70, 30}} { // with the list, and without
		v, c := shown(3), newCanvas(s[0], s[1])
		v.draw(c, false)
		small := [2]int{v.pick.w, v.pick.h}
		v.handle(input{key: "enter"}, c.W)
		last := 0
		for v.zoom < 1 {
			v.draw(c, false)
			if size := v.pick.c.W * v.pick.c.H; size < last {
				t.Fatalf("it shrinks on its way in, to %d", size)
			} else {
				last = size
			}
			v.advance(time.Unix(20, 0), 0, 0.02)
		}
		full := newCanvas(s[0], s[1])
		v.zoom = 0.99999
		v.draw(c, false)
		v.zoom = 1
		v.draw(full, false)
		x0 := v.pick.p.u.listEdge
		for l := range c.bits {
			for y := 1; y < c.H-tickerRows; y++ {
				if a, b := c.bits[l][y*c.W+x0:(y+1)*c.W], full.bits[l][y*c.W+x0:(y+1)*c.W]; !slices.Equal(a, b) {
					t.Fatalf("from %v to %v: row %d of the map moves at the end", small, s, y)
				}
			}
		}
	}
}

func TestOverviewTitles(t *testing.T) {
	v, c := shown(6), newCanvas(300, 60)
	name := func(i int, dir string) { v.tiles[i].p.cwd = dir }
	name(0, "/work/shop")
	name(1, "/home/me/web")
	name(2, "/srv/web")
	name(3, "/work/\x1b]0;evil\a\u202egpj")
	name(4, "/work/"+strings.Repeat("long", 40))
	v.tiles[1].open = 1
	w := v.tiles[1].p.w // sessions idle, agents done
	w.ended("s2")
	run4(&UI{}, w)
	w.Apply(from("s1", 20, ev(EvIdle, "", "")), true)
	w.byID["x"].State = Done
	w = v.tiles[2].p.w // no agent at work, but a session
	w.byID["x"].State, w.byID["y"].State = Done, Done
	w = v.tiles[0].p.w
	for i, s := range []string{"s1", "s2"} {
		for _, e := range changeEvents(30+i, "", "/p/a.go") {
			e.CallID += s
			w.Apply(from(s, 30+i, e), true)
		}
	}
	w.Main.sum.fails, w.sessions["s2"].sum.fails = 1, 2
	v.tiles[5].p, v.tiles[5].dir = nil, "/logs/-work-later"
	v.draw(c, false)
	rows := screen(c)
	for i, want := range []string{
		"shop  2 sessions · 1 conflict · 2 working · 3 failures", "me/web  1 session · idle", "srv/web  2 sessions · working",
		"]0;evil·gpj  2 sessions · 2 working", strings.Repeat("long", 12) + "…  2 sessions · 2 working", "-work-later",
	} {
		a := v.tiles[i]
		if got := strings.TrimSpace(string([]rune(rows[a.y])[a.x : a.x+a.w])); got != want {
			t.Errorf("title %d is %q, want %q", i, got, want)
		}
	}
	if strings.Contains(rows[59], "more") {
		t.Errorf("all are on screen: %q", rows[59])
	}
	was := v.tiles[2].p.w.sessions["s1"]
	v.tiles[2].polled = was.LastEvent.Add(staleAfter + 10*time.Second)
	if v.draw(c, false); !strings.Contains(screen(c)[v.tiles[2].y], "srv/web  2 sessions · idle") {
		t.Error("nobody has worked there for a while, whatever the logs say")
	}
	v.tiles[2].polled = time.Unix(10, 0)
	was.Idle, v.tiles[2].p.w.sessions["s2"].LastEvent = true, time.Time{}
	if v.draw(c, false); !strings.Contains(screen(c)[v.tiles[2].y], "srv/web  2 sessions · idle") {
		t.Error("one is idle, the other was never asked anything")
	}
	a := v.tiles[0]
	if colorOf(c, a.y, "1 conflict") != yellow || colorOf(c, a.y, "3 failures") != crimson {
		t.Error("conflicts are yellow, failures red")
	}
	if !strings.Contains(strings.Join(rows, "\n"), "loading…") {
		t.Error("the last project is still loading")
	}
	if want := " ALL  6 projects   11 sessions   6 agents working   1 conflict"; !strings.HasPrefix(rows[0], want) {
		t.Errorf("header %q, want %q", strings.TrimSpace(rows[0]), want)
	}
	if v.draw(c, true); !strings.Contains(screen(c)[0], "PAUSED") {
		t.Error("nothing says that it is paused")
	}

	// A small tile has no room for everything. The conflict matters most.
	c = newCanvas(31, 12)
	if v.draw(c, false); !strings.Contains(screen(c)[1], "shop  1 conflict") {
		t.Errorf("small title %q", screen(c)[1])
	}
	if !strings.Contains(screen(c)[11], "5 more") {
		t.Errorf("nothing says that there are more: %q", screen(c)[11])
	}
	v, c = shown(5), newCanvas(80, 24)
	for i, want := range []string{" 1 more project ", " 1 more project ", " 1 more project ", " 1 more project ", " 4 more projects "} { // four fit
		v.pick = v.tiles[i]
		if v.draw(c, false); !strings.HasPrefix(screen(c)[23], want) {
			t.Errorf("at project %d: %q, want %q", i, strings.TrimSpace(screen(c)[23]), want)
		}
	}
	v, c = shown(0), newCanvas(80, 24)
	none := func() bool {
		v.draw(c, false)
		return strings.Contains(strings.Join(screen(c), "\n"), "no open session")
	}
	if none() || strings.TrimSpace(screen(c)[0]) != "ALL  0 projects   0 sessions   0 agents working" {
		t.Errorf("it hasn't looked yet, and says %q", screen(c)[0])
	}
	if v.looked = true; !none() {
		t.Error("it should say that it waits")
	}
}

// One hub is enough for a name here: several projects are on screen.
func TestTileNamesItsHubs(t *testing.T) {
	v, c := shown(2), newCanvas(200, 50)
	w := v.tiles[1].p.w
	w.ended("s2")
	run4(&UI{}, w)
	v.draw(c, false)
	a := v.tiles[1]
	var text []string
	for _, r := range screen(c)[a.y : a.y+a.h] {
		text = append(text, string([]rune(r)[a.x:a.x+a.w]))
	}
	if got := strings.Join(text, "\n"); !strings.Contains(got, "Fix the login") || strings.Contains(got, " · Fix") {
		t.Error("the hub has no name, or a long one")
	}
	if strings.Contains(strings.Join(text, "\n"), "t · ") {
		t.Error("there is no room for the names of agents")
	}

	w = v.pick.p.w
	w.byID["x"].Desc, w.byID["x"].Log = "Check it", []logEntry{{Kind: EvPrompt, Text: "You are a tester"}}
	v.enter(v.pick)
	v.pick.p.u.pick("x")
	for _, v.zoom = range []float64{0.9, 1} {
		v.draw(c, false)
		if got := strings.Join(screen(c), "\n"); !strings.Contains(got, "t · Check it") || strings.Contains(got, "You are") {
			t.Errorf("at %v the agent that was picked on the way in has another name", v.zoom)
		}
	}

	v, c = shown(2), newCanvas(60, 12)
	one, two := v.tiles[0].p.w, v.tiles[1].p.w
	one.ended("s2")
	two.ended("s2")
	one.Main.title, two.Main.Log = strings.Repeat("long ", 9), nil
	if v.draw(c, false); !strings.Contains(strings.Join(screen(c), "\n"), "long lo") {
		t.Error("a long name should be cut, not left out")
	}
	if !strings.Contains(strings.Join(screen(c), "\n"), "claude") {
		t.Error("this one was never asked anything, it has no title")
	}
}

func TestTileIsDrawnAfresh(t *testing.T) {
	v, c := shown(1), newCanvas(100, 30)
	v.draw(c, false)
	v.pick.p = nil
	v.draw(c, false)
	for i := c.W; i < c.W*(c.H-1); i++ {
		if p := c.at(i); p.r != ' ' && !strings.ContainsRune("shop0dir loading…", p.r) {
			t.Fatalf("%q is still there from the last time", p.r)
		}
	}
	v.pick.err = errors.New("it is gone")
	if v.draw(c, false); strings.Contains(strings.Join(screen(c), ""), "loading") {
		t.Error("it isn't loading, it failed")
	}
}

func TestListNeedsRoom(t *testing.T) {
	u := &UI{}
	if u.listFits(120, 9) || !u.listFits(120, 10) || u.listFits(80, 40) {
		t.Error("the list needs 10 rows and 90 columns")
	}
}

func TestSoloSaysWhenPaused(t *testing.T) {
	s, c := &solo{u: &UI{}, w: twoSessions(), st: Status{Mode: "LIVE"}}, newCanvas(200, 50)
	s.draw(c, true)
	if s.draw(c, true); strings.Count(screen(c)[0], "PAUSED") != 1 {
		t.Errorf("it should say once that it is paused: %q", screen(c)[0])
	}
}

func TestPickIsEasyToSee(t *testing.T) {
	v, c := shown(4), newCanvas(200, 50)
	v.pick = v.tiles[2]
	v.draw(c, false)
	for i, a := range v.tiles {
		name := c.text[a.y*c.W+a.x+1]
		after := c.text[a.y*c.W+a.x+1+len("shop0  ")]
		if name.r != 's' || name.inv != (i == 2) || after.r != '2' || after.inv {
			t.Errorf("tile %d: %+v, %+v", i, name, after)
		}
	}
	if a := v.tiles[0]; c.at((a.y+a.h)*c.W+a.x+a.w).r != '┼' {
		t.Error("the lines should meet")
	}
}

func TestGrowingTileHasAnEdge(t *testing.T) {
	v, c := shown(6), newCanvas(200, 50)
	v.draw(c, false)
	v.enter(v.tiles[1]) // above, in the middle
	v.zoom = 0.4
	v.draw(c, false)
	w, h := v.in.c.W, v.in.c.H
	at := func(x, y int) rune { return c.at(y*c.W + x).r }
	left := 0
	for left+w+1 < c.W-1 && (at(left, h/2) != '│' || at(left+w+1, h/2) != '│') {
		left++
	}
	below := h / 2
	for below < c.H-1 && at(left, below) == '│' {
		below++
	}
	if at(left, below) != '└' || at(left+w/2, below) != '─' || at(left+w+1, below) != '┘' {
		t.Errorf("no edge around it, looked at %d,%d", left, below)
	}
}

// By the time a tile is on its way back, its place can be on another page, and
// the screen a smaller one.
func TestTileFliesBackToAnotherPage(t *testing.T) {
	v := shown(20)
	v.pick = v.tiles[19]
	v.draw(newCanvas(200, 50), false)
	v.enter(v.pick)
	fly(v)
	v.handle(input{key: "esc"}, 200)
	v.pick = v.tiles[0]
	for v.in != nil {
		c := newCanvas(40, 12)
		v.draw(c, false)
		if size := v.in.c.W * v.in.c.H; v.zoom < 0.1 && size > 100 {
			t.Errorf("it is almost gone, and still has %d cells", size)
		}
		v.advance(time.Unix(20, 0), 0, 0.05)
	}
}

func TestProjectsComeAndGo(t *testing.T) {
	t.Setenv("CLAUDE_NET_HOME", t.TempDir())
	dir := filepath.Join(logHome(t), "projects")
	log := func(project, id string) Session {
		s := session(filepath.Join(dir, project), id)
		writeFile(t, s.File, strings.ReplaceAll(sessionLog(id, "5 /p/a.go"), `"cwd":"/p"`, `"cwd":"/work/`+project+`"`), 0)
		return s
	}
	a1, a2, b, c := log("a", "a1"), log("a", "a2"), log("b", "b1"), log("c", "c1")
	v, clock := &overview{}, time.Unix(20, 0)
	update := func(list ...Session) {
		t.Helper()
		v.update(list, clock)
		for i := 0; ; i++ {
			clock = clock.Add(50 * time.Millisecond)
			v.advance(clock, 0.01, 0.01)
			busy := func(a *tile) bool { return a.load != nil || a.p != nil && (a.p.fresh != nil || a.p.next != nil) }
			if !slices.ContainsFunc(v.tiles, busy) {
				return
			}
			if time.Sleep(time.Millisecond); i > 5000 {
				t.Fatal("it takes forever to load")
			}
		}
	}
	names := func() string {
		var out []string
		for _, a := range v.tiles {
			out = append(out, fmt.Sprint(v.name(a), " ", sessionsOf(a.p)))
		}
		return strings.Join(out, ", ")
	}
	if update(b, a1); names() != "b b1, a a1" || v.pick != v.tiles[0] {
		t.Fatalf("%s; the latest should be first, and picked", names())
	}

	// New steps show up a few times a second, but not while it is paused.
	b1, more := v.tiles[0].p.w, 0
	steps := func(after time.Duration, dt float64) int {
		more++
		log("b", "b1")
		f, err := os.OpenFile(b.File, os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		for i := 0; i < more; i++ {
			fmt.Fprint(f, editRecords(fmt.Sprint("more", i), 6, "/p/a.go"))
		}
		f.Close()
		clock = clock.Add(after)
		v.advance(clock, dt, 0.01)
		return len(b1.Main.calls)
	}
	v.advance(clock.Add(time.Second), 0.01, 0.01)
	clock = clock.Add(time.Second)
	was := b1.Now
	if got := fmt.Sprint(steps(time.Second, 0), steps(10*time.Millisecond, 0.01), steps(10*time.Millisecond, 0.01), steps(time.Second, 0.01)); got != "1 3 3 5" {
		t.Errorf("%s steps", got)
	}
	if d := b1.Now - was; math.Abs(d-0.03) > 1e-9 {
		t.Errorf("its clock went on by %v", d)
	}
	v.pick = v.tiles[1]
	if update(c, a2, b, a1); names() != "b b1, a a1 a2, c c1" {
		t.Fatalf("%s; places are kept, new ones go to the end", names())
	}
	if v.pick != v.tiles[1] {
		t.Error("the pick moved")
	}
	if v.tiles[1].open != 2 || v.tiles[2].open != 1 {
		t.Error("the numbers of sessions are wrong")
	}
	update(c, b, a1)
	for i := 0; i < 100; i++ {
		clock = clock.Add(50 * time.Millisecond)
		v.advance(clock, 0.05, 0.05)
	}
	if n := len(v.tiles[1].p.w.Agents); n != 0 {
		t.Error("a2 is over, and its hub is still there")
	}
	if update(b, c); names() != "b b1, c c1" || v.pick != v.tiles[1] {
		t.Errorf("%s; a's sessions are over, its neighbour is picked", names())
	}
	v.draw(newCanvas(200, 50), false)
	v.handle(input{key: "enter"}, 200)
	if update(b); names() != "b b1, c c1" {
		t.Errorf("%s; you are still inside c", names())
	}
	fly(v)
	v.handle(input{key: "esc"}, 200)
	fly(v)
	if update(b); names() != "b b1" || v.pick != v.tiles[0] {
		t.Errorf("%s; now c can go", names())
	}
	if update(); len(v.tiles) != 0 || v.pick != nil {
		t.Errorf("%s; none is left", names())
	}

	// Loading fails, and works the next time. Others aren't touched by that.
	bad := session(filepath.Join(dir, "d"), "d1")
	update(b, bad)
	d := v.tiles[1]
	screenHas := func(text string) bool {
		c := newCanvas(200, 50)
		v.draw(c, false)
		return strings.Contains(strings.Join(screen(c), "\n"), text)
	}
	if d.p != nil || d.err == nil || v.tiles[0].p == nil || !screenHas("no such file") {
		t.Errorf("d's log can't be read: %v", d.err)
	}
	writeFile(t, bad.File, `{"type":"mode"}`+"\n", 0)
	if update(b, bad); d.err == errUnasked {
		t.Error("a log that can't be read shouldn't be tried again and again")
	}
	clock = clock.Add(patience)
	if update(b, bad); d.p != nil || d.err != errUnasked {
		t.Error("d has just begun, its folder isn't known yet")
	}
	if screenHas("loading…") || screenHas("can't read") || !screenHas("waiting for its first prompt") {
		t.Error("nothing is loading and nothing is wrong, it waits for its user")
	}
	log("d", "d1")
	if update(b, bad); d.p == nil || names() != "b b1, d d1" {
		t.Errorf("d can be read now: %v", d.err)
	}
	next := session(filepath.Join(dir, "d"), "d2")
	writeFile(t, next.File, unasked, 0)
	if update(b, next); names() != "b b1, d d2" {
		t.Errorf("%s; the folder is known from the session before", names())
	}
	bad = next
	os.Remove(bad.File) // the log is lost while it is on screen
	v.advance(clock.Add(time.Second), 0.01, 0.01)
	if d.err == nil || v.tiles[0].err != nil || !screenHas("no such file") {
		t.Error("nothing tells that d's log is lost")
	}
	v.enter(d)
	if fly(v); !screenHas("LIVE") || !screenHas("no such file") {
		t.Error("nor inside")
	}
}

// Until a log names its folder, there are no files to load. Those where claude-net
// runs are none of its business.
func TestNoFilesOfAnotherFolder(t *testing.T) {
	bin := t.TempDir()
	ran := filepath.Join(bin, "ran")
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte("#!/bin/sh\necho >> '"+ran+"'\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	dir := folder(t, map[string]string{"new": unasked, "asked": sessionLog("asked")})
	if _, err := openProject(options{}, "", []Session{session(dir, "new")}, time.Unix(20, 0)); err != errUnasked {
		t.Errorf("got %v", err)
	}
	if _, err := os.Stat(ran); err == nil {
		t.Error("it has read some folder")
	}
	if _, err := openProject(options{}, "", []Session{session(dir, "new"), session(dir, "asked")}, time.Unix(20, 0)); err != nil {
		t.Errorf("the other one knows the folder: %v", err)
	}
	if _, err := os.Stat(ran); err != nil {
		t.Error("this check doesn't work: ", err)
	}
}

func TestOverviewDoesNotWaitForLogs(t *testing.T) {
	dir := folder(t, map[string]string{"one": sessionLog("one", "5 /p/a.go")})
	slow := filepath.Join(filepath.Dir(dir), "-slow", "big.jsonl")
	release := slowLog(t, slow, strings.ReplaceAll(sessionLog("big", "7 /p/a.go"), `"cwd":"/p"`, `"cwd":"/slow"`))
	v := &overview{}
	inTime(t, "the overview", func() {
		v.update([]Session{session(dir, "one"), session(filepath.Dir(slow), "big")}, time.Unix(20, 0))
		for v.tiles[0].p == nil {
			v.advance(time.Unix(20, 0), 0.01, 0.01)
			time.Sleep(time.Millisecond)
		}
		first := v.tiles[1].load
		v.update([]Session{session(dir, "one"), session(filepath.Dir(slow), "big")}, time.Unix(20, 0))
		if v.tiles[1].load != first {
			t.Error("it is being loaded already")
		}
		v.draw(newCanvas(200, 50), false)
	})
	if v.tiles[1].p != nil || v.tiles[1].load == nil {
		t.Error("the second one can't be there yet")
	}
	inTime(t, "the end of loading", release)
	for i := 0; v.tiles[1].p == nil; i++ {
		v.update([]Session{session(dir, "one"), session(filepath.Dir(slow), "big")}, time.Unix(20, 0))
		v.advance(time.Unix(20, 0), 0.01, 0.01)
		if time.Sleep(time.Millisecond); i > 5000 {
			t.Fatal("it never came")
		}
	}
}

func TestOverviewFindsSessions(t *testing.T) {
	t.Setenv("CLAUDE_NET_HOME", t.TempDir())
	repo := t.TempDir()
	log := strings.ReplaceAll(sessionLog("one", "5 /p/a.go"), `"cwd":"/p"`, fmt.Sprintf(`"cwd":%q`, repo))
	home := logHome(t)
	v := &overview{}
	until := func(what string, ok func() bool) {
		t.Helper()
		for i := 0; !ok(); i++ {
			if err := v.tick("", 0.01, 0.01); err != nil {
				t.Fatal(err)
			}
			if time.Sleep(time.Millisecond); i > 5000 {
				t.Fatal(what)
			}
		}
	}
	release := slowLog(t, filepath.Join(home, "sessions", "1.json"), "{}")
	inTime(t, "the overview", func() { v.tick("", 0.01, 0.01) })
	first := v.found
	if v.looked || first == nil {
		t.Error("it can't have found anything yet")
	}
	v.last = time.Time{}
	if v.tick("", 0.01, 0.01); v.found != first {
		t.Error("one search at a time")
	}
	inTime(t, "the search", release)
	until("it never looked", func() bool { return v.looked })
	if len(v.tiles) != 0 {
		t.Fatal("there is no session yet")
	}
	if v.found != nil {
		t.Error("however long it took, the next search has to wait")
	}
	v.last = time.Now()
	if v.tick("", 0.01, 0.01); v.found != nil {
		t.Error("once a second is enough")
	}
	writeFile(t, filepath.Join(home, "projects", "-p", "one.jsonl"), log, 0)
	v.last = v.last.Add(-2 * time.Second) // it is time to look again
	until("the new session wasn't found", func() bool { return len(v.tiles) == 1 && v.tiles[0].p != nil })
	if got := v.name(v.tiles[0]); got != filepath.Base(repo) {
		t.Errorf("name %q", got)
	}

	// While paused nothing comes or goes, not even what was found just before.
	if err := os.Remove(filepath.Join(home, "projects", "-p", "one.jsonl")); err != nil {
		t.Fatal(err)
	}
	for _, dt := range []float64{0.01, 0} {
		v.last = time.Time{}
		v.tick("", dt, 0.01)
		for i := 0; i < 50; i++ {
			v.tick("", 0, 0.01)
			time.Sleep(time.Millisecond)
		}
		if len(v.tiles) != 1 {
			t.Fatal("it is paused, and a project went")
		}
	}
	until("the project is still there", func() bool { return len(v.tiles) == 0 })
	v = &overview{}
	for i := 0; !v.looked; i++ {
		v.last = time.Time{} // it takes long
		v.tick("", 0, 0.01)
		if time.Sleep(time.Millisecond); i > 5000 {
			t.Fatal("it should look around once, even if it was paused right away")
		}
	}
	if v.found != nil {
		t.Error("it should look around only once")
	}
}

// What is loaded while paused isn't polled, so the time of loading has to do.
func TestLoadedWhilePaused(t *testing.T) {
	dir := folder(t, map[string]string{"one": sessionLog("one", "5 /p/a.go"), "new": unasked})
	for since, want := range map[time.Duration]string{time.Minute: "2 sessions · working", time.Hour: "2 sessions · idle"} {
		v, now := &overview{}, time.Unix(5, 0).Add(since)
		v.update([]Session{session(dir, "one"), session(dir, "new")}, now)
		for i := 0; v.tiles[0].p == nil; i++ {
			v.advance(now, 0, 0.01)
			if time.Sleep(time.Millisecond); i > 5000 {
				t.Fatal("it never came")
			}
		}
		c := newCanvas(100, 30)
		if v.draw(c, true); !strings.Contains(screen(c)[1], want) {
			t.Errorf("%v after the last step: %q, want %q", since, strings.TrimSpace(screen(c)[1]), want)
		}
	}
}

func TestAllTakesNoSession(t *testing.T) {
	for _, args := range [][]string{{"all", "abc"}, {"all", "-repo", "/p"}, {"all", "-session", "abc"}} {
		if err := run(args); err == nil || !strings.Contains(err.Error(), "every project") {
			t.Errorf("%v: %v", args, err)
		}
	}
}

func TestPasteCanvas(t *testing.T) {
	c, o := newCanvas(8, 4), newCanvas(3, 2)
	for i := range c.text {
		c.text[i] = cell{r: 'x', isText: true}
	}
	c.dot(lNode, 9, 9, yellow)
	o.dot(lNode, 1, 1, crimson)
	o.print(2, 1, "a", yellow)
	c.paste(o, 4, 1)
	if got := strings.Join(screen(c), "/"); got != "xxxxxxxx/xxxx   x/xxxx  ax/xxxxxxxx" {
		t.Errorf("%q", got)
	}
	if p := c.at(1*8 + 4); p.fg != crimson || c.at(2*8+4).r != ' ' {
		t.Errorf("the dots of the pasted one should replace those below: %+v", p)
	}
}

func TestFlightIsSmooth(t *testing.T) {
	v, c := shown(4), newCanvas(200, 50)
	v.pick = v.tiles[3]
	v.draw(c, false)
	v.handle(input{key: "enter"}, c.W)
	last, biggest := v.zoom, 0.0
	n := 0
	for ; v.zoom < 1 && n < 100; n++ {
		v.advance(time.Unix(20, 0), 0, 0.05)
		biggest = math.Max(biggest, v.zoom-last)
		last = v.zoom
	}
	if n < 8 || n > 20 || biggest > 0.2 {
		t.Errorf("%d steps of 0.05 s, the biggest %v", n, biggest)
	}
}
