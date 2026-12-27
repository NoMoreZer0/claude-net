package main

import (
	"math"
	"os"
	"strings"
	"testing"
)

// crowd has the working agent w, and x and y, which are finished. All of them
// touched a.go.
func crowd() *World {
	w := newWorld(testRepo())
	for _, id := range []string{"w", "x", "y"} {
		w.Apply(ev(EvSpawn, id, "launch-"+id), true)
		e := ev(EvCall, id, "c-"+id)
		e.Paths, e.Explicit = []string{"/p/a.go"}, true
		w.Apply(e, true)
	}
	w.Apply(ev(EvFinish, "x", ""), true)
	w.Apply(ev(EvFinish, "y", ""), true)
	w.Settle()
	return w
}

func ids(w *World) string {
	var out []string
	for _, a := range w.Agents {
		out = append(out, a.ID)
	}
	return strings.Join(out, " ")
}

func run4(u *UI, w *World) {
	for i := 0; i < 80; i++ {
		u.advance(w, 0.05)
	}
}

func clickButton(t *testing.T, u *UI, w *World, key string) {
	t.Helper()
	for _, b := range u.buttons {
		if b.key == key {
			u.handle(input{key: "click", x: b.x0, y: b.y}, w, 200)
			return
		}
	}
	t.Fatalf("no %q button on screen", key)
}

func TestDeleteOpenAgent(t *testing.T) {
	t.Setenv("CLAUDE_NET_HOME", t.TempDir())
	w := crowd()
	c, u := newCanvas(200, 50), &UI{Picked: true, ID: "x", Open: true, Writing: true, follow: true, post: &post{session: "s"}}
	run4(u, w)
	draw(c, w, Status{}, u)
	clickButton(t, u, w, "x") // also while the message box is open
	if u.Open || u.Writing || u.Picked {
		t.Fatal("the chat should close")
	}
	u.advance(w, 0.05)
	if ids(w) != "w x y" || w.byID["x"].broken() != 0 {
		t.Fatal("it should wait for the camera")
	}
	for i := 0; i < 40 && w.byID["x"].broken() < 0.5; i++ {
		u.advance(w, 0.05)
		draw(c, w, Status{}, u)
	}
	if z := u.camera(w).z; z != 1 {
		t.Fatalf("still zoomed to %v while it falls apart", z)
	}
	run4(u, w)
	draw(c, w, Status{}, u)
	if ids(w) != "w y" {
		t.Fatalf("left: %s", ids(w))
	}
	if f, _, _ := w.Repo.Find("/p/a.go"); len(w.files[f].agents) != 2 {
		t.Fatal("its mark on the file should be gone")
	}
}

func TestDeleteUnused(t *testing.T) {
	w := crowd()
	c, u := newCanvas(200, 50), &UI{follow: true}
	draw(c, w, Status{}, u)
	clickButton(t, u, w, "X")
	run4(u, w)
	draw(c, w, Status{}, u)
	if ids(w) != "w" {
		t.Fatalf("left: %s", ids(w))
	}
	for _, b := range u.buttons {
		t.Fatalf("nothing left to delete, but there is a button %+v", b)
	}
	u.ID, u.Picked = "w", true
	u.handle(input{key: "x"}, w, 200)
	u.ID = ""
	u.handle(input{key: "x"}, w, 200)
	run4(u, w)
	if ids(w) != "w" || u.selected(w) != w.Main {
		t.Fatal("working agents and claude must stay")
	}
}

func TestNewWorkBringsAgentBack(t *testing.T) {
	w := crowd()
	u := &UI{}
	u.removeUnused(w)
	u.advance(w, 0.1) // x is falling apart, y waits
	w.Apply(ev(EvCall, "y", "more"), false)
	run4(u, w)
	if ids(w) != "w y" {
		t.Fatalf("left: %s", ids(w))
	}
	w.Apply(ev(EvText, "x", ""), false)
	if ids(w) != "w y" {
		t.Fatal("late text should not bring it back")
	}
	w.Apply(ev(EvCall, "x", "more"), false)
	f, _, _ := w.Repo.Find("/p/a.go")
	if ids(w) != "w y x" || !w.files[f].agents[w.byID["x"]] {
		t.Fatalf("x should be back with its files: %s", ids(w))
	}
}

func TestChildOfDeletedAgent(t *testing.T) {
	w := crowd()
	w.Apply(ev(EvCall, "x", "launch-z"), true)
	w.Apply(ev(EvSpawn, "z", "launch-z"), true)
	w.Apply(ev(EvFinish, "x", ""), true)
	u := &UI{}
	u.removeUnused(w)
	run4(u, w)
	if ids(w) != "w z" || w.launcher(w.byID["z"]) != w.Main {
		t.Fatalf("z should hang on the main session now: %s", ids(w))
	}
	draw(newCanvas(200, 50), w, Status{}, u)
}

func TestDeletedIsRemembered(t *testing.T) {
	t.Setenv("CLAUDE_NET_HOME", t.TempDir())
	w := crowd()
	u := &UI{post: &post{session: "s"}}
	u.removeUnused(w)

	again := crowd()
	was, _ := loadDeleted("s")
	again.dropDeleted("", was)
	if ids(again) != "w" {
		t.Fatalf("after a restart: %s", ids(again))
	}
	// x worked again while claude-net was closed.
	busy := crowd()
	busy.Apply(ev(EvCall, "x", "more"), true)
	busy.Apply(ev(EvFinish, "x", ""), true)
	busy.dropDeleted("", was)
	if ids(busy) != "w x" {
		t.Fatalf("after more work: %s", ids(busy))
	}
	// A late result makes an agent look busy, but is not new work.
	late := crowd()
	late.byID["x"].State = Working
	late.dropDeleted("", was)
	if ids(late) != "w" {
		t.Fatalf("after a late result: %s", ids(late))
	}
	late.Apply(ev(EvCall, "x", "more"), false)
	if ids(late) != "w x" {
		t.Fatal("new work should still bring it back")
	}
	path, _ := deletedFile("s")
	os.Chmod(path, 0)
	if os.Getuid() != 0 && saveDeleted("s", nil) == nil {
		t.Fatal("a file that can't be read must not be replaced")
	}
	os.Chmod(path, 0o600)
	for _, bad := range []string{"", "null", "[1]", `{"x":"y"}`} {
		os.WriteFile(path, []byte(bad), 0o600)
		if got, err := loadDeleted("s"); err != nil || got == nil || len(got) != 0 {
			t.Fatalf("%q gave %v", bad, got)
		}
	}
	if _, err := deletedFile("../x"); err == nil {
		t.Fatal("a session id must not lead elsewhere")
	}
}

func TestNoDeleteButtonWhilePanelSlidesAway(t *testing.T) {
	w := crowd()
	c, u := newCanvas(200, 50), &UI{Picked: true, ID: "x", Open: true, follow: true}
	run4(u, w)
	u.handle(input{key: "esc"}, w, 200)
	u.handle(input{key: "up"}, w, 200) // another agent is picked now
	u.advance(w, 0.05)
	draw(c, w, Status{}, u)
	if u.logX < 0 {
		t.Fatal("the panel should still be sliding")
	}
	for _, b := range u.buttons {
		if b.key == "x" {
			t.Fatal("this button would delete the wrong agent")
		}
	}
}

func TestReturningAgentGetsItsOwnSpot(t *testing.T) {
	w := crowd()
	u := &UI{}
	u.removeUnused(w)
	run4(u, w)
	x := w.byID["x"]
	w.Apply(ev(EvSpawn, "new", ""), false)
	n := w.byID["new"]
	n.NX, n.NY = x.NX, x.NY // took the place of x
	w.Apply(ev(EvCall, "x", "more"), false)
	if math.Hypot((n.NX-x.NX)*w.Aspect, n.NY-x.NY) < 0.3 {
		t.Fatal("two agents in one spot")
	}
}
