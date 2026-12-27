package main

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

// sec puts an event at a second of the session.
func sec(s int, e Event) Event {
	e.T = time.Unix(int64(s), 0)
	return e
}

func changeEvents(s int, agent, path string) []Event {
	id := fmt.Sprint(agent, s, path)
	call, done := ev(EvCall, agent, id), ev(EvResult, agent, id)
	call.Changes = []string{path}
	call.Paths, call.Explicit = []string{path}, true
	return []Event{sec(s, call), sec(s, done)}
}

func changeFile(w *World, s int, agent, path string) {
	for _, e := range changeEvents(s, agent, path) {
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
	w := play(testRepo(), "x edits 5")
	evs := changeEvents(9, "y", "/p/a.go")
	evs[1].Err = true
	for _, e := range evs {
		w.Apply(e, true)
	}
	if got := clashText(w); got != "" {
		t.Errorf("the second edit failed: %q", got)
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
		changeFile(w, 9, "y", "/p/a.go")
		return w
	}
	w := start("tester", "Check it")
	x, y := w.byID["x"], w.byID["y"]
	last := w.Ticker[len(w.Ticker)-1]
	if last.Who != "developer" || !last.Warn || last.Text != "! a.go edited, tester edited it "+at(5) {
		t.Errorf("%+v", last)
	}
	if got := conflictLog(x); len(got) != 1 || got[0] != "! a.go edited "+at(5)+", developer edited it "+at(9) {
		t.Errorf("x: %q", got)
	}
	if got := conflictLog(y); len(got) != 1 || got[0] != "! a.go edited "+at(9)+", tester edited it "+at(5) {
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
	if got := conflictLog(w.byID["x"]); !strings.Contains(got[0], `developer "Write it" edited it`) {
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
	var got []string
	for _, c := range w.clashes() {
		got = append(got, w.Repo.Nodes[c.node].Path)
	}
	if !slices.Equal(got, []string{"src/new.go", "src/b.go"}) {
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
