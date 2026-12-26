package main

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// sessionLog has the records of a session: a prompt at second 1, and then edits,
// given as "second file".
func sessionLog(name string, edits ...string) string {
	out := fmt.Sprintf(`{"type":"user","uuid":"%s-0","cwd":"/p","timestamp":"%s","message":{"content":"Task of %s"}}`+"\n",
		name, time.Unix(1, 0).UTC().Format(time.RFC3339), name)
	for _, e := range edits {
		var at int
		var file string
		fmt.Sscan(e, &at, &file)
		out += editRecords(fmt.Sprint(name, at), at, file)
	}
	return out
}

func endOfTurn(name string, at int) string {
	return fmt.Sprintf(`{"type":"assistant","uuid":"%s-end%d","timestamp":"%s","message":{"id":"e%[2]d","stop_reason":"end_turn","content":[{"type":"text","text":"Done"}]}}`+"\n",
		name, at, time.Unix(int64(at), 0).UTC().Format(time.RFC3339))
}

func session(dir, id string) Session {
	return Session{File: filepath.Join(dir, id+".jsonl"), ID: id}
}

// folder is a project folder with a log for each name.
func folder(t *testing.T, logs map[string]string) string {
	t.Helper()
	t.Setenv("CLAUDE_NET_HOME", t.TempDir())
	dir := filepath.Join(logHome(t), "projects", "-p")
	for id, text := range logs {
		writeFile(t, filepath.Join(dir, id+".jsonl"), text, 0)
	}
	return dir
}

func open(t *testing.T, dir string, ids ...string) *project {
	t.Helper()
	var list []Session
	for _, id := range ids {
		list = append(list, session(dir, id))
	}
	p, err := openProject(options{repo: t.TempDir()}, "/p", list, time.Unix(20, 0))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// follow waits for the sessions that join.
func follow(p *project, now time.Time, open ...Session) error {
	p.follow(open)
	for p.fresh != nil {
		if err := p.join(now); err != nil {
			return err
		}
		time.Sleep(time.Millisecond)
	}
	return nil
}

func sessionsOf(p *project) string {
	var out []string
	for _, m := range p.w.mains() {
		out = append(out, m.Session)
	}
	return strings.Join(out, " ")
}

func TestProjectLoadsOpenSessions(t *testing.T) {
	dir := folder(t, map[string]string{"one": "", "two": ""})
	repo := t.TempDir()
	a, b := filepath.Join(repo, "a.go"), filepath.Join(repo, "b.go")
	// Read one after the other, two would seem to be long past one's edits.
	writeFile(t, filepath.Join(dir, "one.jsonl"), sessionLog("one", "5 "+a, "900 "+b), 0)
	writeFile(t, filepath.Join(dir, "two.jsonl"), sessionLog("two", "9 "+a, "2000 "+b), 0)
	for _, id := range []string{"one", "two"} {
		agent := filepath.Join(dir, id, "subagents", "agent-of-"+id)
		writeFile(t, agent+".meta.json", `{"agentType":"t"}`, 0)
		writeFile(t, agent+".jsonl", editRecords("in"+id, 3, "/elsewhere"), 0)
	}
	if err := saveDeleted("two", []*Agent{{ID: "of-two", calls: make([]callNode, 1)}}); err != nil {
		t.Fatal(err)
	}
	p, err := openProject(options{repo: repo}, "/elsewhere", []Session{session(dir, "two"), session(dir, "one")}, time.Unix(2010, 0))
	if err != nil {
		t.Fatal(err)
	}
	if len(p.w.mains()) != 2 {
		t.Fatalf("sessions: %s", sessionsOf(p))
	}
	if got := clashText(p.w); !strings.Contains(got, "a.go") || strings.Contains(got, "b.go") {
		t.Errorf("both edited a.go at once, and b.go long after each other: %q", got)
	}
	if one, two := p.w.byID["of-one"], p.w.byID["of-two"]; one.gone || !two.gone {
		t.Error("each session has its own deleted agents")
	}
	if p.u.post == nil || p.u.post.project != "/p" {
		t.Error("messages need the folder that the logs name")
	}
	if p.w.apart != 1 || p.w.byID["of-one"].State != Done {
		t.Error("what is past should be settled")
	}
	if st := p.status(time.Unix(2010, 0)); st.Mode != "LIVE" || st.Extra != "2 sessions" {
		t.Errorf("%+v", st)
	}
}

func TestSplitOffSessionOnTheMap(t *testing.T) {
	repo := t.TempDir()
	a, b := filepath.Join(repo, "a.go"), filepath.Join(repo, "b.go")
	past := sessionLog("past", "5 "+a, "6 "+b)
	dir := folder(t, map[string]string{"one": past + editRecords("one", 9, a), "two": past + editRecords("two", 700, b)})
	p, err := openProject(options{repo: repo}, "/p", []Session{session(dir, "one"), session(dir, "two")}, time.Unix(710, 0))
	if err != nil {
		t.Fatal(err)
	}
	if p.w.Calls != 4 || len(p.w.mains()) != 2 || len(p.w.clashes()) != 0 {
		t.Errorf("%d calls, sessions %s, conflicts %q", p.w.Calls, sessionsOf(p), clashText(p.w))
	}

	// The call that launched an agent can be in both logs. It belongs to its own.
	w := twoSessions()
	w.Apply(from("s2", 7, ev(EvCall, "", "launch")), true)
	w.Apply(from("s1", 8, ev(EvSpawn, "z", "launch")), true)
	if w.byID["z"].main() != w.Main {
		t.Error("an agent hangs on another session's hub")
	}
}

func TestSessionJoinsAndLeaves(t *testing.T) {
	dir := folder(t, map[string]string{"one": sessionLog("one", "5 /p/a.go"), "two": sessionLog("two", "9 /p/a.go"), "three": sessionLog("three")})
	agent := filepath.Join(dir, "two", "subagents", "agent-of-two")
	writeFile(t, agent+".meta.json", `{"agentType":"t"}`, 0)
	writeFile(t, agent+".jsonl", editRecords("intwo", 3, "/elsewhere"), 0)
	p := open(t, dir, "one")
	if st := p.status(time.Unix(20, 0)); st.Extra != "one" {
		t.Errorf("one session shows its id: %+v", st)
	}
	w := p.w
	p.u.pick("")
	see := func(ids ...string) {
		t.Helper()
		var list []Session
		for _, id := range ids {
			list = append(list, session(dir, id))
		}
		if err := follow(p, time.Unix(30, 0), list...); err != nil {
			t.Fatal(err)
		}
		run4(p.u, p.w)
	}
	see("one", "two")
	if sessionsOf(p) != "one two" || p.w != w || p.u.selected(w) != w.Main {
		t.Fatalf("it should join the picture and leave the pick alone: %s", sessionsOf(p))
	}
	if n := len(w.byID["two"].calls); n != 1 {
		t.Errorf("%d calls of the new one", n)
	}

	p.u.pick("two")
	p.u.Open = true
	see("one", "three")
	if sessionsOf(p) != "one two three" {
		t.Errorf("its history is open, so it stays: %s", sessionsOf(p))
	}
	p.u.pick("of-two")
	see("one", "three")
	if sessionsOf(p) != "one two three" {
		t.Errorf("so does its agent's: %s", sessionsOf(p))
	}
	p.u.Open = false
	see("one", "three")
	if sessionsOf(p) != "one three" {
		t.Errorf("it has ended: %s", sessionsOf(p))
	}
	see("one", "three", "two") // claude --resume
	if sessionsOf(p) != "one three two" || len(p.w.byID["two"].calls) != 1 || p.w.byID["of-two"].gone {
		t.Errorf("it is open again: %s, %d calls", sessionsOf(p), len(p.w.byID["two"].calls))
	}
	see()
	if len(p.w.mains()) != 1 {
		t.Errorf("the last one stays: %s", sessionsOf(p))
	}
}

// What a session did before it joined is no news, and its log isn't in step with
// the others' any more.
func TestSessionJoinsWithAPast(t *testing.T) {
	dir, repo := folder(t, nil), t.TempDir()
	file := filepath.Join(repo, "a.go")
	edit := func(name string, at int) string { return editRecords(fmt.Sprint(name, at), at, file) }
	writeFile(t, filepath.Join(dir, "one.jsonl"), sessionLog("one", "100 "+file), 0)
	p, err := openProject(options{repo: repo}, "/p", []Session{session(dir, "one")}, time.Unix(110, 0))
	if err != nil {
		t.Fatal(err)
	}
	run4(p.u, p.w)
	first, lines := p.w.First, len(p.w.Ticker)

	// By its log, two had finished its turn long before one made its change.
	past := sessionLog("two", "9 "+file) + endOfTurn("two", 10)
	past = strings.Replace(past, time.Unix(1, 0).UTC().Format(time.RFC3339), time.Unix(0, 5e8).UTC().Format(time.RFC3339Nano), 1)
	now := fmt.Sprintf(`{"type":"user","uuid":"two-now","timestamp":"%s","message":{"content":"Go on"}}`+"\n", time.Unix(119, 0).UTC().Format(time.RFC3339))
	writeFile(t, filepath.Join(dir, "two.jsonl"), past+now, 0)
	agent := filepath.Join(dir, "two", "subagents", "agent-x")
	writeFile(t, agent+".meta.json", `{"agentType":"t"}`, 0)
	writeFile(t, agent+".jsonl", editRecords("x", 5, "/elsewhere"), 0)
	agent = filepath.Join(dir, "two", "subagents", "agent-deleted")
	writeFile(t, agent+".meta.json", `{"agentType":"t"}`, 0)
	writeFile(t, agent+".jsonl", editRecords("d", 5, "/elsewhere"), 0)
	if err := saveDeleted("two", []*Agent{{ID: "deleted", calls: make([]callNode, 1)}}); err != nil {
		t.Fatal(err)
	}
	if err := follow(p, time.Unix(120, 0), session(dir, "two"), session(dir, "one")); err != nil {
		t.Fatal(err)
	}
	if a := p.w.byID["deleted"]; a == nil || !a.gone {
		t.Error("an agent that was deleted before is back")
	}
	if sessionsOf(p) != "one two" || len(p.w.byID["two"].calls) != 1 || p.w.byID["x"] == nil {
		t.Fatalf("sessions %s", sessionsOf(p))
	}
	if n := len(p.w.clashes()); n != 0 {
		t.Errorf("a false conflict: %q", clashText(p.w))
	}
	if n := len(p.w.Ticker); n != lines+1 || p.w.Ticker[n-1].Text != "prompt Go on" {
		t.Errorf("only its new prompt is news: %+v", p.w.Ticker[lines:])
	}
	if !p.w.First.Before(first) {
		t.Error("the clock should count from the earliest start")
	}
	for _, id := range []string{"two", "x"} {
		if x, y := p.w.hub(p.w.byID[id]); math.Hypot(x, y) > 0.01 {
			t.Errorf("%q should fly in", id)
		}
	}

	// From now on it is like any other.
	// One's log is read first, and has the end of its turn already.
	writeFile(t, filepath.Join(dir, "one.jsonl"), sessionLog("one", "100 "+file)+edit("one", 125)+endOfTurn("one", 127), 0)
	writeFile(t, filepath.Join(dir, "two.jsonl"), past+now+editRecords("two122", 122, "/elsewhere")+edit("two", 126), 0)
	p.u.post.pending = []outgoing{{agent: p.w.Main, box: mainBox, path: filepath.Join(dir, "read")}}
	if err := p.poll(time.Unix(127, 0)); err != nil {
		t.Fatal(err)
	}
	if len(p.w.clashes()) != 1 {
		t.Error("both changed the file at the same time now")
	}
	if len(p.u.post.pending) != 0 {
		t.Error("nobody noticed that a message was read")
	}
	if p.w.byID["x"].State != Working {
		t.Error("two minutes of silence are nothing")
	}
	if err := p.poll(time.Unix(1000, 0)); err != nil || p.w.byID["x"].State != Done {
		t.Errorf("%v; but after a quarter of an hour it won't go on", err)
	}
}

// A new session is on the map from its first step. Until then the old one stays.
func TestSessionWithoutAnyStep(t *testing.T) {
	empty := `{"type":"mode","mode":"normal"}` + "\n"
	dir := folder(t, map[string]string{"old": sessionLog("old", "5 /p/a.go"), "new": empty})
	p := open(t, dir, "new")
	if st := p.status(time.Unix(30, 0)); st != (Status{Mode: "LIVE", Extra: "new"}) {
		t.Errorf("it is open, but there is no time to count from: %+v", st)
	}
	if p.follow(nil); p.status(time.Unix(30, 0)).Mode != "WAITING" {
		t.Errorf("%+v", p.status(time.Unix(30, 0)))
	}
	if st := open(t, dir, "new", "old").status(time.Unix(30, 0)); st.Extra != "old" {
		t.Errorf("the header should name the one on the map: %+v", st)
	}

	p = open(t, dir, "old")
	see := func() {
		t.Helper()
		if err := follow(p, time.Unix(30, 0), session(dir, "new")); err != nil {
			t.Fatal(err)
		}
		if err := p.poll(time.Unix(30, 0)); err != nil {
			t.Fatal(err)
		}
		run4(p.u, p.w)
	}
	see()
	see()
	if st := p.status(time.Unix(30, 0)); sessionsOf(p) != "old" || st.Extra != "old" {
		t.Errorf("on the map: %s, in the header: %+v", sessionsOf(p), st)
	}
	writeFile(t, filepath.Join(dir, "new.jsonl"), empty+sessionLog("new"), 0)
	see()
	see()
	if st := p.status(time.Unix(30, 0)); sessionsOf(p) != "new" || st.Extra != "new" {
		t.Errorf("on the map: %s, in the header: %+v", sessionsOf(p), st)
	}
}

func TestRestartedSession(t *testing.T) {
	dir := folder(t, map[string]string{"old": sessionLog("old", "5 /p/a.go")})
	p := open(t, dir, "old")
	if p.follow(nil); sessionsOf(p) != "old" {
		t.Fatal(sessionsOf(p))
	}
	writeFile(t, filepath.Join(dir, "new.jsonl"), sessionLog("new"), 0)
	for i := 0; i < 2; i++ {
		if err := follow(p, time.Unix(31, 0), session(dir, "new")); err != nil {
			t.Fatal(err)
		}
		run4(p.u, p.w)
	}
	p.w.Settle()
	if x, y := p.w.hub(p.w.Main); sessionsOf(p) != "new" || x != 0 || y != 0 {
		t.Errorf("%s at %v, %v", sessionsOf(p), x, y)
	}

	// Nothing was open at first.
	p = open(t, dir)
	if st := p.status(time.Now()); st.Mode != "WAITING" {
		t.Errorf("%+v", st)
	}
	if err := p.poll(time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := follow(p, time.Unix(31, 0), session(dir, "new")); err != nil || sessionsOf(p) != "new" {
		t.Errorf("%v, %s", err, sessionsOf(p))
	}
}

func TestLostLog(t *testing.T) {
	dir := folder(t, map[string]string{"one": sessionLog("one"), "two": sessionLog("two"), "three": sessionLog("three")})
	p := open(t, dir, "one", "two")
	for _, id := range []string{"one", "three"} {
		if err := os.Remove(filepath.Join(dir, id+".jsonl")); err != nil {
			t.Fatal(err)
		}
	}
	if err := follow(p, time.Unix(30, 0), session(dir, "one"), session(dir, "two"), session(dir, "three")); err != nil {
		t.Errorf("one that can't be read doesn't matter to the rest: %v", err)
	}
	if err := p.poll(time.Unix(31, 0)); err != nil {
		t.Errorf("the others go on: %v", err)
	}
	run4(p.u, p.w)
	if sessionsOf(p) != "two" {
		t.Errorf("left: %s", sessionsOf(p))
	}
	if p = open(t, dir, "one", "two"); sessionsOf(p) != "two" {
		t.Errorf("only two can be read: %s", sessionsOf(p))
	}
	os.Remove(filepath.Join(dir, "two.jsonl"))
	if p.poll(time.Unix(32, 0)) == nil {
		t.Error("nothing is left to show, and nobody is told")
	}
	if _, err := openProject(options{}, "/p", []Session{session(dir, "one")}, time.Unix(33, 0)); err == nil {
		t.Error("nor when it starts")
	}
	if p = open(t, dir); follow(p, time.Unix(33, 0), session(dir, "one")) == nil {
		t.Error("nor when it was waiting")
	}
}

// Nothing may wait for a log: it can be hundreds of megabytes. This one can't be
// read until it is released, and then it has some text.
func slowLog(t *testing.T, path, text string) (release func()) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Skip("no named pipes here: ", err)
	}
	return func() {
		f, err := os.OpenFile(path, os.O_WRONLY, 0) // waits for the reader
		if err != nil {
			t.Error(err)
			return
		}
		os.Remove(path)
		writeFile(t, path, text, 0)
		f.Close()
	}
}

// inTime fails if f takes long.
func inTime(t *testing.T, what string, f func()) {
	t.Helper()
	done := make(chan bool)
	go func() { f(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal(what, "waits for a log")
	}
}

func TestJoiningDoesNotWait(t *testing.T) {
	log := sessionLog("one", "5 /p/a.go")
	dir := folder(t, map[string]string{"one": log})
	p := open(t, dir, "one")
	release := slowLog(t, filepath.Join(dir, "big.jsonl"), sessionLog("big", "7 /p/a.go"))
	list, now := []Session{session(dir, "big"), session(dir, "one")}, time.Unix(20, 0)
	writeFile(t, filepath.Join(dir, "one.jsonl"), log+editRecords("more", 6, "/p/b.go"), 0)
	inTime(t, "the picture", func() {
		p.follow(list)
		first := p.fresh
		if p.follow(list); p.fresh != first {
			t.Error("it is being read already")
		}
		if err := p.poll(now); err != nil {
			t.Error(err)
		}
	})
	if sessionsOf(p) != "one" || len(p.w.Main.calls) != 1 {
		t.Errorf("%s with %d calls", sessionsOf(p), len(p.w.Main.calls))
	}
	inTime(t, "the end of it", release)
	for i := 0; sessionsOf(p) != "one big"; i++ {
		if err := p.poll(now); err != nil || i > 5000 {
			t.Fatalf("%v; the big one never came", err)
		}
		time.Sleep(time.Millisecond)
	}
	if n := len(p.w.Main.calls); n != 2 {
		t.Errorf("%d calls, the others should go on", n)
	}
}
