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
	p.follow(open, now)
	for p.fresh != nil || p.next != nil {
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
	if n := p.w.totals().calls; n != 4 || len(p.w.mains()) != 2 || len(p.w.clashes()) != 0 {
		t.Errorf("%d calls, sessions %s, conflicts %q", n, sessionsOf(p), clashText(p.w))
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
	age, lines := p.w.age(time.Unix(110, 0)), len(p.w.Ticker)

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
	if p.w.age(time.Unix(110, 0)) <= age {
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

// canWrite sets up claude-net's hook for all projects.
func canWrite(t *testing.T) {
	t.Helper()
	writeFile(t, filepath.Join(filepath.Dir(projectsDir()), "settings.json"), `{"hooks":{"Stop":[{"hooks":[{"command":"'/bin/claude-net' hook"}]}]}}`, 0)
}

// mailTo types a message, as the user does, and tells who has mail then.
func mailTo(t *testing.T, p *project, text string) string {
	t.Helper()
	for _, k := range append(append([]string{"m"}, strings.Split(text, "")...), "enter", "esc", "esc", "esc") {
		p.u.handle(input{key: k}, p.w, 200)
	}
	home := os.Getenv("CLAUDE_NET_HOME")
	var out []string
	for _, s := range filesIn(filepath.Join(home, "mail"), "*") {
		for _, box := range filesIn(s, "*") {
			for _, f := range filesIn(box, "*.json") {
				rel, _ := filepath.Rel(filepath.Join(home, "mail"), box)
				out = append(out, rel)
				os.Remove(f)
			}
		}
	}
	return strings.Join(out, " ")
}

const unasked = `{"type":"mode","mode":"normal"}` + "\n" // the log of a session that has just been opened

// When nothing on the map is open any more, the next session gets a map of its
// own, as if claude-net was started again.
func TestNextSessionGetsANewMap(t *testing.T) {
	repo := t.TempDir()
	writeFile(t, filepath.Join(repo, "a.go"), "", 0)
	dir := folder(t, map[string]string{"old": sessionLog("old", "5 "+repo+"/a.go", "6 "+repo+"/a.go"), "gone": sessionLog("gone")})
	canWrite(t)
	p, err := openProject(options{repo: repo}, "/p", []Session{session(dir, "old"), session(dir, "gone")}, time.Unix(20, 0))
	if err != nil {
		t.Fatal(err)
	}
	u, now := p.u, time.Unix(1000, 0)
	u.List = -1
	u.pick("") // but its history isn't open any more
	u.logLines(p.w.Main, 60)
	writeFile(t, filepath.Join(repo, "b.go"), "", 0)
	writeFile(t, filepath.Join(dir, "new.jsonl"), unasked, 0)
	if err := follow(p, now, session(dir, "new")); err != nil {
		t.Fatal(err)
	}
	if st := p.status(now); sessionsOf(p) != "new" || st != (Status{Mode: "LIVE", Extra: "new"}) {
		t.Fatalf("on the map: %s, in the header: %+v", sessionsOf(p), st)
	}
	if x, y := p.w.hub(p.w.Main); x != 0 || y != 0 || p.w.Main.Color != mainColor || p.w.totals() != (totals{}) || len(p.w.Agents) != 0 {
		t.Errorf("it should look like a new start: %v,%v %+v %+v", x, y, p.w.Main.Color, p.w.totals())
	}
	if _, _, ok := p.w.Repo.Find(filepath.Join(repo, "b.go")); !ok || p.w.Repo.Files != 2 {
		t.Errorf("the project has a new file, and the map shows %d", p.w.Repo.Files)
	}
	if p.u != u || u.List != -1 || u.Picked {
		t.Error("the list should stay as it is, but the pick is gone")
	}
	if u.cache.key != "" || u.cache.lines != nil {
		t.Error("a new agent can get the address of an old one, and would show its history")
	}
	if got := mailTo(t, p, "hi"); got != "new/main" {
		t.Errorf("the message went to %q", got)
	}
	for _, id := range []string{"old", "gone"} {
		if err := os.Remove(filepath.Join(dir, id+".jsonl")); err != nil {
			t.Fatal(err)
		}
	}
	writeFile(t, filepath.Join(dir, "new.jsonl"), unasked+sessionLog("new", "990 "+repo+"/b.go"), 0)
	if err := p.poll(now); err != nil || p.w.totals().calls != 1 {
		t.Errorf("%v, %+v; it goes on without the old logs", err, p.w.totals())
	}

	// One that can't be read changes nothing, until it can.
	was := p.w
	for i := 0; i < 2; i++ {
		if err := follow(p, now, session(dir, "bad")); err != nil || p.w != was {
			t.Errorf("%v, new map: %v", err, p.w != was)
		}
	}
	writeFile(t, filepath.Join(dir, "bad.jsonl"), sessionLog("bad"), 0)
	now = now.Add(patience)
	if err := follow(p, now, session(dir, "bad")); err != nil || sessionsOf(p) != "bad" {
		t.Errorf("%v, on the map: %s", err, sessionsOf(p))
	}

	// Nor does the old map go away from someone who reads or writes there.
	was = p.w
	writeFile(t, filepath.Join(dir, "next.jsonl"), sessionLog("next"), 0)
	p.follow([]Session{session(dir, "next")}, now)
	u.pick("")
	u.Open = true
	for i := 0; i < 2; i++ {
		if err := follow(p, now, session(dir, "next")); err != nil || p.w != was {
			t.Fatalf("%v, new map: %v", err, p.w != was)
		}
	}
	if sessionsOf(p) != "bad next" || !u.Open {
		t.Errorf("on the map: %s; it should have joined, as the history of the other one is open", sessionsOf(p))
	}
	u.Open = false
	if err := follow(p, now, session(dir, "next")); err != nil || sessionsOf(p) != "next" || p.w != was {
		t.Errorf("%v, on the map: %s; now the other one can go", err, sessionsOf(p))
	}
}

func TestWaitingForASession(t *testing.T) {
	dir := folder(t, nil)
	canWrite(t)
	p := open(t, dir)
	now := time.Unix(30, 0)
	if st := p.status(now); st.Mode != "WAITING" {
		t.Errorf("%+v", st)
	}
	if err := p.poll(now); err != nil {
		t.Fatal(err)
	}
	p.u.handle(input{key: "m"}, p.w, 200)
	if p.u.Writing {
		t.Error("there is nobody to write to")
	}
	p.u.handle(input{key: "enter"}, p.w, 200) // looks at what isn't there
	writeFile(t, filepath.Join(dir, "first.jsonl"), unasked, 0)
	if err := follow(p, now, session(dir, "first")); err != nil || sessionsOf(p) != "first" {
		t.Fatalf("%v, on the map: %s", err, sessionsOf(p))
	}
	if got := mailTo(t, p, "hi"); got != "first/main" {
		t.Errorf("the message went to %q", got)
	}
}

func TestWhoseHistoryIsOpen(t *testing.T) {
	p := &project{w: twoSessions(), u: &UI{}}
	for id, want := range map[string]string{"": "s1", "x": "s1", "s2": "s2", "y": "s2", "who": ""} {
		p.u.Open = false
		if p.u.pick(id); p.onScreen() != "" {
			t.Errorf("%q is only picked", id)
		}
		p.u.Open = true
		if got := p.onScreen(); got != want {
			t.Errorf("%q is one of %q, not of %q", id, want, got)
		}
	}
}

// One that joins others is there at once, too, though it hasn't done anything.
func TestSessionIsThereBeforeItsFirstStep(t *testing.T) {
	dir := folder(t, map[string]string{"one": sessionLog("one", "5 /p/a.go"), "new": unasked})
	canWrite(t)
	p, now := open(t, dir, "one"), time.Unix(30, 0)
	was := p.w
	if err := follow(p, now, session(dir, "one"), session(dir, "new")); err != nil || sessionsOf(p) != "one new" || p.w != was {
		t.Fatalf("%v, on the map: %s", err, sessionsOf(p))
	}
	if st := p.status(now); st.Extra != "2 sessions" || st.Elapsed != 29*time.Second {
		t.Errorf("%+v", st)
	}
	if p.follow([]Session{session(dir, "new"), session(dir, "one")}, now); p.fresh != nil || p.next != nil || len(p.on) != 2 {
		t.Errorf("both are here already, and it follows %d", len(p.on))
	}
	p.u.pick("new")
	if got := mailTo(t, p, "hi"); got != "new/main" {
		t.Errorf("the message went to %q", got)
	}
	if got := sessionsOf(open(t, dir, "new", "one")); got != "one new" {
		t.Errorf("on the map: %s; the one with a past is the first", got)
	}
}

// A pick that has no agent any more would swallow keys.
func TestPickLeavesWithItsSession(t *testing.T) {
	dir := folder(t, map[string]string{"one": sessionLog("one"), "two": sessionLog("two"), "three": sessionLog("three")})
	now := time.Unix(30, 0)
	for picked, stays := range map[string]bool{"": true, "two": false} {
		p := open(t, dir, "one", "two", "three")
		if p.u.pick(picked); p.w.Main.Session != "one" {
			t.Fatal(sessionsOf(p))
		}
		if err := follow(p, now, session(dir, "one"), session(dir, "three")); err != nil {
			t.Fatal(err)
		}
		if p.u.Picked != stays {
			t.Errorf("%q was picked, and now something is: %v", picked, p.u.Picked)
		}
	}

	// Even an open one can go: its log can't be read any more.
	p := open(t, dir, "one", "two")
	p.u.pick("")
	p.u.Open, p.u.Writing = true, true
	if err := os.Remove(filepath.Join(dir, "one.jsonl")); err != nil {
		t.Fatal(err)
	}
	if err := p.poll(now); err != nil || sessionsOf(p) != "two" || p.u.Picked || p.u.Open || p.u.Writing {
		t.Errorf("%v, on the map: %s, %+v", err, sessionsOf(p), p.u)
	}
}

// With /branch a session goes on under a new name, and with a copy of its log.
func TestSplitOffSessionTakesThePastAlong(t *testing.T) {
	past := sessionLog("past", "5 /p/a.go", "6 /p/b.go")
	dir := folder(t, map[string]string{"one": past, "other": sessionLog("other"), "two": past + editRecords("two", 9, "/p/a.go")})
	now := time.Unix(30, 0)
	for _, others := range [][]Session{nil, {session(dir, "other")}} {
		p := open(t, dir, "one")
		if len(others) > 0 {
			p = open(t, dir, "one", "other")
		}
		if err := follow(p, now, append(others, session(dir, "two"))...); err != nil {
			t.Fatal(err)
		}
		two := p.w.sessions["two"]
		if two == nil || len(two.calls) != 3 || p.w.sessions["one"] != nil && !p.w.sessions["one"].leaving {
			t.Fatalf("on the map: %s, %+v", sessionsOf(p), two)
		}
		if got := p.w.totals().calls; got != 3 || p.w.age(now) != 29*time.Second {
			t.Errorf("%d calls in %v", got, p.w.age(now))
		}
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

// Until the next map is there the last one stays, whatever happens to its logs.
func TestNextMapDoesNotWait(t *testing.T) {
	dir := folder(t, map[string]string{"one": sessionLog("one", "5 /p/a.go")})
	p, now := open(t, dir, "one"), time.Unix(20, 0)
	release := slowLog(t, filepath.Join(dir, "big.jsonl"), sessionLog("big", "7 /p/a.go", "8 /p/a.go"))
	list := []Session{session(dir, "big")}
	inTime(t, "the picture", func() {
		p.follow(list, now)
		first := p.next
		if p.follow(list, now); p.next != first {
			t.Error("it is being loaded already")
		}
		if err := os.Remove(filepath.Join(dir, "one.jsonl")); err != nil {
			t.Error(err)
		}
		if err := p.poll(now); err != nil {
			t.Errorf("%v; that one is over", err)
		}
	})
	if sessionsOf(p) != "one" || len(p.w.Main.calls) != 1 {
		t.Errorf("%s with %d calls", sessionsOf(p), len(p.w.Main.calls))
	}
	inTime(t, "the end of it", release)
	for i := 0; sessionsOf(p) != "big"; i++ {
		if err := p.poll(now); err != nil || i > 5000 {
			t.Fatalf("%v; the big one never came", err)
		}
		time.Sleep(time.Millisecond)
	}
	if n := len(p.w.Main.calls); n != 2 {
		t.Errorf("%d calls", n)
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
		p.follow(list, now)
		first := p.fresh
		if p.follow(list, now); p.fresh != first {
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

// While paused the map stays as it is, whoever comes or goes.
func TestPausedMapStays(t *testing.T) {
	dir := folder(t, map[string]string{"one": sessionLog("one"), "two": sessionLog("two")})
	p := open(t, dir, "one", "two")
	next := watch(p, &roster{}, dir)
	if err := os.Remove(filepath.Join(dir, "two.jsonl")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := next("", 0); err != nil || sessionsOf(p) != "one two" {
		t.Errorf("paused: %s %v", sessionsOf(p), err)
	}
	if _, _, err := next("", 0.05); err != nil || sessionsOf(p) != "one" {
		t.Errorf("not paused any more: %s %v", sessionsOf(p), err)
	}
	writeFile(t, filepath.Join(dir, "two.jsonl"), sessionLog("two"), 0)
	for only, joins := range map[string]bool{"one": false, "": true} {
		p = open(t, dir, "one")
		p.o.session = only
		if watch(p, &roster{}, dir)("", 0.05); (p.fresh != nil) != joins {
			t.Errorf("with -session %q the other one joins: %v", only, !joins)
		}
	}
}

// Reading a log can take a second. One that can't be read is not tried again and
// again, as the others would have to wait each time.
func TestUnreadableLogCanWait(t *testing.T) {
	dir := folder(t, map[string]string{"one": sessionLog("one")})
	one, two := session(dir, "one"), session(dir, "two") // two has no log
	p, now := open(t, dir, "one"), time.Unix(30, 0)
	tries := func(after time.Duration, list ...Session) bool {
		t.Helper()
		p.follow(list, now.Add(after))
		tried := p.fresh != nil || p.next != nil
		for p.fresh != nil || p.next != nil {
			if err := p.join(now.Add(after)); err != nil {
				t.Fatal(err)
			}
			time.Sleep(time.Millisecond)
		}
		return tried
	}
	if !tries(0, one, two) || tries(time.Second, one, two) || !tries(patience+time.Second, one, two) {
		t.Error("two should be tried now and after a while, not in between")
	}
	now = now.Add(time.Minute) // the same if one is over, and two gets a new map
	if !tries(0, two) || tries(time.Second, two) || sessionsOf(p) != "one" {
		t.Error("the next map should be tried now, and not a second later")
	}
	writeFile(t, two.File, sessionLog("two"), 0)
	if tries(patience+time.Second, two); sessionsOf(p) != "two" {
		t.Errorf("two can be read now: %s", sessionsOf(p))
	}
}
