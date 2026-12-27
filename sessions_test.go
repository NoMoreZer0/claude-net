package main

import (
	"fmt"
	"math"
	"math/rand"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// logHome makes an empty Claude Code folder and returns it.
func logHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", home)
	return home
}

func writeFile(t *testing.T, path, text string, age time.Duration) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	at := time.Now().Add(-age)
	if err := os.Chtimes(path, at, at); err != nil {
		t.Fatal(err)
	}
}

func TestOpenSessions(t *testing.T) {
	const m = time.Minute
	noProcess := 1 << 30 // above what any system hands out
	for _, c := range []struct {
		name       string
		log, agent time.Duration // since they changed; no agent log if 0
		list       string        // in the list of running sessions; "-" if there is no list, "" if it is empty
		open       bool
	}{
		{"running, and silent for long", 24 * time.Hour, 0, fmt.Sprintf(`{"pid":%d,"sessionId":"s"}`, os.Getpid()), true},
		{"its process is gone", 3 * m, 0, fmt.Sprintf(`{"pid":%d,"sessionId":"s"}`, noProcess), false},
		{"its process is gone, but only just", 1 * m, 0, fmt.Sprintf(`{"pid":%d,"sessionId":"s"}`, noProcess), true},
		{"another one is running", 3 * m, 0, fmt.Sprintf(`{"pid":%d,"sessionId":"other"}`, os.Getpid()), false},
		{"not listed, but at work", 1 * m, 0, fmt.Sprintf(`{"pid":%d,"sessionId":"other"}`, os.Getpid()), true},
		{"not listed, but an agent is at work", 30 * m, 1 * m, fmt.Sprintf(`{"pid":%d,"sessionId":"other"}`, os.Getpid()), true},
		{"a process id that means every process", 3 * m, 0, `{"pid":-1,"sessionId":"s"}`, false},
		{"the last one on the list was closed", 50 * m, 0, "", false},
		{"it was closed just now", 1 * m, 0, "", true},
		{"the list can't be read", 50 * m, 0, `{"pid":`, false},
		{"the list is of something else", 50 * m, 0, `{"version":1}`, false},
		{"no list, not long ago", 50 * m, 0, "-", true},
		{"no list, long ago", 70 * m, 0, "-", false},
	} {
		home := logHome(t)
		dir := filepath.Join(home, "projects", "-p")
		writeFile(t, filepath.Join(dir, "s.jsonl"), "{}\n", c.log)
		if c.agent > 0 {
			writeFile(t, filepath.Join(dir, "s", "subagents", "agent-a.jsonl"), "{}\n", c.agent)
		}
		if c.list == "" {
			writeFile(t, filepath.Join(home, "sessions", "1.abc.key"), "", 0)
		} else if c.list != "-" {
			writeFile(t, filepath.Join(home, "sessions", "1.json"), c.list, 0)
			writeFile(t, filepath.Join(home, "sessions", "1.abc.key"), `{"pid":1,"sessionId":"s"}`, 0)
		}
		got := new(roster).open(time.Now(), dir)
		if (len(got) == 1) != c.open {
			t.Errorf("%s: got %v, want open: %v", c.name, got, c.open)
		}
	}
}

// A session that was on the list and no longer is has ended, though its log is
// fresh. It makes room at once for the next one in its folder. Alone it stays for
// a while: after /clear it takes a moment until the next one has a log.
func TestEndedSessionMakesRoom(t *testing.T) {
	home := logHome(t)
	log := func(project, id string) {
		writeFile(t, filepath.Join(home, "projects", project, id+".jsonl"), "{}\n", 0)
	}
	list := func(file, text string) { writeFile(t, filepath.Join(home, "sessions", file), text, 0) }
	runs := func(file, id string) { list(file, fmt.Sprintf(`{"pid":%d,"sessionId":%q}`, os.Getpid(), id)) }
	var r roster
	check := func(when, want string) {
		t.Helper()
		var got []string
		for _, s := range r.open(time.Now(), filesIn(filepath.Join(home, "projects"), "*")...) {
			got = append(got, s.ID)
		}
		if slices.Sort(got); strings.Join(got, " ") != want {
			t.Errorf("%s: open are %v, want %s", when, got, want)
		}
	}
	log("-p", "old")
	log("-q", "other")
	log("-q", "loose")
	runs("1.json", "old")
	runs("2.json", "other")
	check("at first, one of them unlisted", "loose old other")
	runs("1.json", "new")
	check("after /clear, without a log yet", "loose old other")
	log("-p", "new")
	check("with a log", "loose new other")
	list("1.json", `{"pid":12`)
	check("its file is being written", "loose new other")
	runs("1.json", "new")
	check("and is there", "loose new other")
	time.Sleep(10 * time.Millisecond) // files have a coarser clock
	log("-p", "old/subagents/agent-a")
	check("an agent of the old one is still at work", "loose new old other")
	log("-q", "other") // its last words
	log("-q", "other/subagents/agent-a")
	if err := os.Remove(filepath.Join(home, "sessions", "2.json")); err != nil {
		t.Fatal(err)
	}
	check("the other one was closed", "loose new old")
	check("a second later", "loose new old")
	time.Sleep(10 * time.Millisecond)
	log("-q", "other")
	check("something still writes its log", "loose new old other")
	time.Sleep(10 * time.Millisecond)
	check("and again a second later", "loose new old other")
	runs("3.json", "old")
	check("back to the old one, in another terminal", "loose new old other")
	if err := os.Remove(filepath.Join(home, "sessions", "1.json")); err != nil {
		t.Fatal(err)
	}
	check("the new one was closed", "loose old other")
	if err := os.RemoveAll(filepath.Join(home, "sessions")); err != nil {
		t.Fatal(err)
	}
	check("there is no list any more", "loose new old other")
}

// A replay shows one session, so it needs no titles. They must not count as steps.
func TestReplayWithoutTitles(t *testing.T) {
	dir := filepath.Join(logHome(t), "projects", "-p")
	title := `{"type":"ai-title","aiTitle":"Fix it"}` + "\n"
	queue := `{"type":"queue-operation","operation":"enqueue","timestamp":"2026-01-02T03:04:05Z","content":"hi"}` + "\n"
	writeFile(t, filepath.Join(dir, "steps.jsonl"), sessionLog("steps", "5 /p/a.go")+title, 0)
	writeFile(t, filepath.Join(dir, "none.jsonl"), queue+title, 0)
	if _, evs, err := loadReplay(options{session: "steps"}); err != nil || len(evs) != 3 {
		t.Errorf("%v, %d events; a prompt, a call and its result", err, len(evs))
	}
	if _, _, err := loadReplay(options{session: "none"}); err == nil || !strings.Contains(err.Error(), "no activity") {
		t.Errorf("nothing was done in there: %v", err)
	}
}

func TestTitleOfASession(t *testing.T) {
	title := `{"type":"ai-title","aiTitle":"Fix \u001b[31mthe\nlogin page","sessionId":"s"}`
	dated := `{"type":"user","timestamp":"2026-01-02T03:04:05Z","message":{"content":"hi"}}`
	p := newParser("", agentMeta{})
	if evs := p.parse([]byte(title)); len(evs) != 0 {
		t.Errorf("without a time it can't be put in order: %+v", evs)
	}
	p.parse([]byte(dated))
	evs := p.parse([]byte(title))
	if len(evs) != 1 || evs[0].Kind != EvTitle || evs[0].Text != "Fix [31mthe login page" || evs[0].T.Second() != 5 {
		t.Errorf("got %+v", evs)
	}
	if evs := p.parse([]byte(title)); len(evs) != 0 {
		t.Errorf("the log repeats it all the time: %+v", evs)
	}
	p = newParser("a1", agentMeta{})
	p.parse([]byte(dated))
	if evs := p.parse([]byte(title)); len(evs) != 0 {
		t.Errorf("an agent has a task, not a title: %+v", evs)
	}
}

// editRecords is an edit of a file as Claude Code logs it: the call, its result.
func editRecords(id string, at int, path string) string {
	when := time.Unix(int64(at), 0).UTC().Format(time.RFC3339)
	return fmt.Sprintf(`{"type":"assistant","uuid":"%[1]s-1","cwd":"/p","timestamp":"%[2]s","message":{"id":"m%[1]s","content":[{"type":"tool_use","id":"%[1]s","name":"Edit","input":{"file_path":"%[3]s"}}]}}
{"type":"user","uuid":"%[1]s-2","cwd":"/p","timestamp":"%[2]s","message":{"content":[{"type":"tool_result","tool_use_id":"%[1]s","content":"ok"}]}}
`, id, when, path)
}

// A turn is also over when the user stops it, or when a request fails, as it does
// when the usage limit is reached.
func TestStoppedTurnIsOver(t *testing.T) {
	const at = `"timestamp":"2026-01-02T03:04:05Z",`
	for _, c := range []struct {
		line      string
		main, sub string // the kinds of its events, for a session and for an agent
	}{
		{`{"type":"user",` + at + `"message":{"content":[{"type":"text","text":"[Request interrupted by user]"}]}}`, "prompt idle", "prompt"},
		{`{"type":"user",` + at + `"message":{"content":[{"type":"text","text":"[Request interrupted by user for tool use]"}]}}`, "prompt idle", "prompt"},
		{`{"type":"user",` + at + `"message":{"content":"[Request interrupted by user]"}}`, "prompt idle", "prompt"},
		{`{"type":"user",` + at + `"message":{"content":"Why was the [Request interrupted by user]?"}}`, "prompt", "prompt"},
		{`{"type":"assistant","isApiErrorMessage":true,` + at + `"message":{"stop_reason":"stop_sequence","content":[{"type":"text","text":"You've hit your limit"}]}}`, "text idle", "text"},
		{`{"type":"assistant",` + at + `"message":{"stop_reason":"end_turn","content":[{"type":"text","text":"Done"}]}}`, "text idle", "text finish"},
		{`{"type":"assistant",` + at + `"message":{"stop_reason":"tool_use","content":[{"type":"text","text":"Let me see"}]}}`, "text", "text"},
	} {
		for agent, want := range map[string]string{"": c.main, "a1": c.sub} {
			p := newParser(agent, agentMeta{})
			p.started = true
			if got := kinds(p.parse([]byte(c.line))); got != want {
				t.Errorf("agent %q, %s: got %q want %q", agent, c.line, got, want)
			}
		}
	}

	// What others do before it goes on is no conflict.
	stop := `{"type":"user","uuid":"stop","timestamp":"1970-01-01T00:00:06Z","message":{"content":[{"type":"text","text":"[Request interrupted by user]"}]}}` + "\n"
	for _, stopped := range []bool{true, false} {
		repo := t.TempDir()
		a := filepath.Join(repo, "a.go")
		one, two := sessionLog("one", "100 "+a), sessionLog("two", "5 "+a)
		if stopped {
			two += stop
		}
		dir := folder(t, map[string]string{"one": one, "two": two + editRecords("two201", 201, a)})
		p, err := openProject(options{repo: repo}, "/p", []Session{session(dir, "one"), session(dir, "two")}, time.Unix(210, 0))
		if err != nil {
			t.Fatal(err)
		}
		if got := len(p.w.clashes()) == 0; got != stopped {
			t.Errorf("stopped %v: conflicts %q", stopped, clashText(p.w))
		}
	}
}

func TestSplitOffSession(t *testing.T) {
	dir := t.TempDir()
	past := editRecords("old", 5, "/p/a.go")
	writeFile(t, filepath.Join(dir, "one.jsonl"), past+editRecords("one", 9, "/p/b.go"), 0)
	writeFile(t, filepath.Join(dir, "two.jsonl"), past+editRecords("two", 12, "/p/c.go"), 0)
	for _, id := range []string{"one", "two"} {
		agent := filepath.Join(dir, id, "subagents", "agent-a")
		writeFile(t, agent+".meta.json", `{"agentType":"t"}`, 0)
		writeFile(t, agent+".jsonl", editRecords("inside", 7, "/p/a.go"), 0)
	}
	for _, shared := range []bool{true, false} {
		seen, got := map[string]string{}, ""
		for _, id := range []string{"one", "two"} {
			f := newFeed(Session{File: filepath.Join(dir, id+".jsonl"), ID: id})
			if shared {
				f.share(seen)
			}
			evs, err := f.poll()
			if err != nil {
				t.Fatal(err)
			}
			for _, e := range evs {
				if e.Session != id {
					t.Errorf("an event of %s says %q", id, e.Session)
				}
				if e.Kind == EvCall {
					got += id + ":" + e.CallID + " "
				}
			}
			if f.cwd() != "/p" {
				t.Errorf("%s was started in %q", id, f.cwd())
			}
		}
		want := "one:old one:inside one:one two:two"
		if !shared {
			want = "one:old one:inside one:one two:old two:inside two:two"
		}
		if strings.TrimSpace(got) != want {
			t.Errorf("shared %v: got %q want %q", shared, got, want)
		}
	}
}

// from says whose log an event is in.
func from(session string, s int, e Event) Event {
	e.Session = session
	return sec(s, e)
}

func prompt(text string) Event {
	return Event{Kind: EvPrompt, Label: text, Text: text}
}

// twoSessions has the main hub and agent x of session s1, and those of s2 with
// agent y.
func twoSessions() *World {
	w := newWorld(testRepo())
	for _, e := range []Event{
		from("s1", 1, prompt("Fix the login")), from("s1", 2, ev(EvSpawn, "x", "")),
		from("s2", 3, prompt("Write the docs")), from("s2", 4, ev(EvSpawn, "y", "")),
		from("s2", 5, ev(EvCall, "", "c1")), from("s2", 6, ev(EvCall, "y", "c2")),
	} {
		w.Apply(e, true)
	}
	w.Settle()
	return w
}

func TestSecondSessionJoins(t *testing.T) {
	w := newWorld(testRepo())
	w.Apply(from("s1", 1, prompt("one")), true)
	w.Apply(from("s1", 2, ev(EvCall, "", "c1")), true)
	w.Settle()
	if x, y := w.hub(w.Main); w.several() || len(w.Agents) != 0 || x != 0 || y != 0 {
		t.Fatalf("one session belongs in the middle: %v %v, %d more hubs", x, y, len(w.Agents))
	}
	w.Apply(from("s2", 3, prompt("two")), false)
	w.Apply(from("s2", 4, ev(EvCall, "", "c2")), false)
	w.Apply(from("s2", 5, ev(EvSpawn, "y", "")), false)
	two := w.byID["s2"]
	if !w.several() || two == nil || two.Parent != nil || ids(w) != "s2 y" || len(two.calls) != 1 || len(w.Main.calls) != 1 {
		t.Fatalf("the second session should have a hub of its own: %s", ids(w))
	}
	if two.Color == w.Main.Color {
		t.Error("both hubs have one colour")
	}
	if y := w.byID["y"]; y.Parent != two || y.main() != two || y.Session != "s2" {
		t.Error("its agent hangs on another hub")
	}
	for _, m := range w.mains() {
		if x, y := w.hub(m); math.Hypot(x, y) > 0.01 {
			t.Error("hubs should fly out from the middle, not jump")
		}
	}
	for i := 0; i < 60; i++ {
		w.Step(0.05)
	}
	x1, y1 := w.hub(w.Main)
	x2, y2 := w.hub(two)
	if math.Hypot(x1, y1) < 0.5 || math.Hypot(x2, y2) < 0.5 || math.Hypot((x1-x2)*w.Aspect, y1-y2) < 1 {
		t.Errorf("both should be on the rim, and apart: %.2f,%.2f and %.2f,%.2f", x1, y1, x2, y2)
	}
	w.Settle()
	if a, b := w.radius(w.Main), w.radius(two); math.Abs(a-b) > 0.001 {
		t.Errorf("with as many calls, they should be of one size: %.2f and %.2f", a, b)
	}
	w.Apply(from("s2", 6, ev(EvResult, "", "c2")), false)
	if _, ok := w.thinking(two); !ok {
		t.Error("it is between two steps")
	}
	w.Step(121)
	if _, ok := w.thinking(two); ok {
		t.Error("after two minutes a session rather waits for something")
	}
	if w.Active() != 1 || w.subagents() != 1 {
		t.Errorf("a session is not an agent: %d/%d", w.Active(), w.subagents())
	}
	w.RetireStale(time.Unix(5000, 0), staleAfter)
	if two.State != Working || w.byID["y"].State != Done {
		t.Error("silence ends agents, not sessions")
	}
}

func TestOneSessionLooksTheSame(t *testing.T) {
	picture := func(session, title string) string {
		w, c := newWorld(testRepo()), newCanvas(200, 50)
		if title != "" {
			w.Apply(Event{Kind: EvTitle, Session: session, Text: title}, false)
		}
		for i, e := range []Event{prompt("Fix it"), ev(EvSpawn, "x", ""), ev(EvSpawn, "y", ""), ev(EvCall, "", "c1"), ev(EvCall, "x", "c2"), ev(EvIdle, "", "")} {
			w.Apply(from(session, i+1, e), false)
			w.Step(0.3)
		}
		draw(c, w, Status{Mode: "LIVE"}, &UI{Picked: true, Open: true, follow: true})
		return c.flush()
	}
	if picture("", "") != picture("s1", "Fix the login") {
		t.Error("the id and the title of the only session should change nothing")
	}
}

func TestSessionEnds(t *testing.T) {
	w, u := twoSessions(), &UI{}
	w.Step(5)
	x0, y0 := w.hub(w.sessions["s2"])
	if !w.ended("s2") || w.several() {
		t.Fatal("the second session should leave")
	}
	if x, y := w.hub(w.sessions["s2"]); x != x0 || y != y0 {
		t.Errorf("its hub jumps from %v, %v to %v, %v", x0, y0, x, y)
	}
	if w.ended("s2") || w.ended("s1") {
		t.Error("one is leaving already, and the other is the last")
	}
	w.Apply(from("s2", 20, prompt("wait")), false)
	if two := w.byID["s2"]; two.leaving || two.State != Working || len(w.mains()) != 2 {
		t.Error("it goes on before it is gone")
	}
	w.ended("s2")
	run4(u, w)
	for i := 0; i < 80; i++ {
		w.Step(0.05)
	}
	if x, y := w.hub(w.Main); ids(w) != "x" || math.Hypot(x, y) > 0.01 {
		t.Errorf("%q is left, and the first hub is at %v, %v", ids(w), x, y)
	}
	if w.ended("s1") || w.ended("s2") || w.ended("nobody") {
		t.Error("the last session stays, and the others aren't there")
	}

	w = twoSessions()
	one, two := w.Main, w.byID["s2"]
	if !w.ended("s1") || w.Main != two {
		t.Fatal("the second session should take over")
	}
	run4(u, w)
	w.Step(5)
	draw(newCanvas(200, 50), w, Status{}, u)
	if ids(w) != "y" || w.byID[""] != one || !one.gone || len(order(w)) != 2 {
		t.Errorf("%q is left", ids(w))
	}
	w.Apply(from("s1", 50, prompt("again")), false)
	x := w.byID["x"]
	if one.gone || ids(w) != "y  x" || w.Main != two || one.State != Working || x.State != Done {
		t.Errorf("a session that goes on should come back, and then its agent: %q", ids(w))
	}
	w.Apply(from("s1", 51, ev(EvCall, "x", "more")), false)
	if ids(w) != "y  x" || x.State != Working {
		t.Errorf("the agent is at work again: %q", ids(w))
	}
	draw(newCanvas(200, 50), w, Status{}, u)

	// With the session come the agents that left with it, but not a deleted one.
	w = twoSessions()
	w.Apply(from("s2", 7, ev(EvSpawn, "deleted", "")), true)
	w.byID["deleted"].State = Done
	(&UI{}).remove(w, []*Agent{w.byID["deleted"]})
	run4(u, w)
	w.ended("s2")
	run4(u, w)
	w.Apply(from("s2", 50, prompt("again")), false)
	if y := w.byID["y"]; y.gone || y.State != Done || !w.byID["deleted"].gone {
		t.Errorf("y %+v, deleted gone %v", y, w.byID["deleted"].gone)
	}
	(&UI{}).remove(w, []*Agent{w.byID["y"]})
	run4(u, w)
	w.ended("s2")
	run4(u, w)
	if w.Apply(from("s2", 60, prompt("once more")), false); !w.byID["y"].gone {
		t.Error("y was deleted since")
	}

	// An agent that is heard of first brings its session back.
	for _, e := range []Event{ev(EvCall, "y", "more"), ev(EvSpawn, "z", "")} {
		w = twoSessions()
		w.ended("s2")
		run4(u, w)
		w.Apply(from("s2", 50, e), false)
		if two := w.byID["s2"]; two.gone || w.byID[e.Agent].gone {
			t.Errorf("%s is there without its session", e.Agent)
		}
		draw(newCanvas(200, 50), w, Status{}, u)
	}
}

// The header is about the sessions in the picture. An agent counts even after it
// was deleted: it was part of the work.
func TestHeaderCountsWhoIsThere(t *testing.T) {
	t.Setenv("CLAUDE_NET_HOME", t.TempDir())
	w, u := twoSessions(), &UI{}
	for i, e := range []Event{
		from("s1", 0, Event{Kind: EvTokens, Tokens: 1000}), from("s2", 0, Event{Kind: EvTokens, Tokens: 2000}), from("s2", 0, Event{Kind: EvTokens, Agent: "y", Tokens: 3000}),
		from("s1", 0, ev(EvCall, "x", "c3")), from("s1", 0, Event{Kind: EvResult, Agent: "x", CallID: "c3", Err: true}), from("s2", 0, ev(EvFail, "y", "")),
		from("s2", 0, Event{Kind: EvResult, Agent: "y", CallID: "c2", Err: true}),
	} {
		e.T = time.Unix(int64(10+i), 0)
		w.Apply(e, true)
	}
	check := func(when, clock, want string) {
		t.Helper()
		c := newCanvas(200, 50)
		draw(c, w, Status{Mode: "LIVE", Elapsed: w.age(time.Unix(101, 0))}, u)
		if got := screen(c)[0]; !strings.HasPrefix(got, " LIVE  "+clock) || !strings.Contains(got, want) {
			t.Errorf("%s: %q", when, strings.TrimSpace(got))
		}
	}
	check("both", "00:01:40", "3 calls   6.0k tokens written   3 failures")
	u.removeUnused(w)
	run4(u, w)
	check("without the agent that failed", "00:01:40", "3 calls   6.0k tokens written   3 failures")
	w.ended("s1")
	check("the first one has ended", "00:01:38", "2 calls   5.0k tokens written   2 failures")
	run4(u, w)
	w.Apply(from("s1", 90, prompt("again")), false)
	check("it is back", "00:01:40", "3 calls   6.0k tokens written   3 failures")
	w.ended("s1")
	w.ended("s2") // the last one stays
	check("the last one", "00:01:38", "2 calls   5.0k tokens written   2 failures")

	w = newWorld(testRepo())
	check("nothing yet", "00:00:00", "0 calls   0 tokens written   0 failures")
	w.Apply(from("s1", 41, ev(EvFinish, "a background command", "")), false)
	w.Apply(from("s1", 71, ev(EvFinish, "another one", "")), false)
	check("nothing but commands in the background", "00:01:00", "0 calls   0 tokens written   0 failures")
}

// Over a day there can be many sessions, but only those in the picture need to
// be told apart.
func TestHubsHaveColoursOfTheirOwn(t *testing.T) {
	w, u, r := newWorld(testRepo()), &UI{}, rand.New(rand.NewSource(1))
	for i := 0; i < 300; i++ {
		s := fmt.Sprint("s", r.Intn(12))
		if m := w.sessions[s]; len(w.mains()) == len(pale) || m != nil && !m.gone && r.Intn(2) == 0 {
			w.ended(s)
			run4(u, w)
			continue
		}
		isNew := w.sessions[s] == nil
		w.Apply(from(s, i, prompt(s)), true)
		if isNew && len(w.sessions) > 1 && w.sessions[s].Color == mainColor && len(w.mains()) < len(pale) {
			t.Fatalf("step %d: white is the first one's, as long as there is another", i)
		}
		seen := map[RGB]string{}
		for _, m := range w.mains() {
			if o, taken := seen[m.Color]; taken {
				t.Fatalf("step %d: %s and %s have one colour, and there are only %d", i, o, m.Session, len(w.mains()))
			}
			seen[m.Color] = m.Session
		}
	}
	for i := 0; i < 20; i++ { // more than there are colours
		w.Apply(from(fmt.Sprint("more", i), 400, prompt("")), true)
	}
	n := map[RGB]int{}
	for _, m := range w.mains() {
		if n[m.Color]++; n[m.Color] > 4 {
			t.Fatalf("%d of %d have the same colour", n[m.Color], len(w.mains()))
		}
	}
}

func TestSessionsKeepApart(t *testing.T) {
	far := func(w *World, a, b *Agent) float64 { return math.Hypot((a.NX-b.NX)*w.Aspect, a.NY-b.NY) }
	w := twoSessions()
	w.ended("s2")
	run4(&UI{}, w)
	for i := 0; i < 12; i++ { // they fill the rim while the first session is in the middle
		w.Apply(from("s1", 20, ev(EvSpawn, fmt.Sprint("a", i), "")), true)
	}
	w.Apply(from("s2", 30, prompt("again")), true)
	for i := 0; i < 6; i++ {
		w.Apply(from("s1", 40, ev(EvSpawn, fmt.Sprint("b", i), "")), true)
		w.Apply(from("s2", 40, ev(EvSpawn, fmt.Sprint("c", i), "")), true)
	}
	w.Settle()
	hubs := append([]*Agent{w.Main}, w.Agents...)
	for i, a := range hubs {
		for _, b := range hubs[:i] {
			if far(w, a, b) < 0.1 {
				t.Errorf("%q and %q are on one spot", a.ID, b.ID)
			}
		}
	}
	own, other := 0.0, 0.0
	for i := 0; i < 6; i++ {
		b, c := w.byID[fmt.Sprint("b", i)], w.byID[fmt.Sprint("c", i)]
		own += far(w, b, b.Parent) + far(w, c, c.Parent)
		other += far(w, b, c.Parent) + far(w, c, b.Parent)
	}
	if own > other*0.8 {
		t.Errorf("agents should be near their own session: %.1f to it, %.1f to the other", own, other)
	}

	// The camera and the lines go to where the first hub is now.
	x, y := w.hub(w.Main)
	if cam := (&UI{Picked: true, Open: true}).aim(w); cam.x != x || cam.y != y || math.Hypot(x, y) < 0.5 {
		t.Errorf("the camera goes to %v, the hub is at %v, %v", cam, x, y)
	}
	v := mapView(w, 0, 0)
	hx, hy := v.hub(w.Main)
	if ex, ey := v.edge(w.Main, 200, 100); math.Hypot(ex-hx, ey-hy) < 5 {
		t.Error("lines should end at its cluster, as those of the others do")
	}
}

// Agents are reeled in by their hub, so it has to be the last to go.
func TestSessionFallsApart(t *testing.T) {
	for _, id := range []string{"s1", "s2"} {
		w, u := twoSessions(), &UI{}
		for i := 0; i < 60; i++ {
			w.Apply(from(id, 8, ev(EvSpawn, fmt.Sprint(id, i), "")), true)
		}
		// The user has just deleted some of its agents: they go one by one, too.
		for i := 0; i < 20; i++ {
			w.byID[fmt.Sprint(id, i)].State = Done
		}
		u.Open = true // that takes a moment longer
		u.removeUnused(w)
		m := w.sessions[id]
		w.ended(id)
		c := newCanvas(120, 40)
		for i := 0; i < 100; i++ {
			w.Step(0.05)
			u.advance(w, 0.05)
			draw(c, w, Status{}, u)
			for _, a := range w.Agents {
				if a.main() == m && m.broken() > 0.45 && a.broken() < 0.6 && a != m {
					t.Fatalf("%s has lost its hub", a.ID)
				}
			}
		}
		if n := len(w.Agents); n != 1 || w.Main.leaving {
			t.Errorf("%d agents are left: %q", n, ids(w))
		}
	}
}

// Logs and keys can bring anything in any order. Each step is drawn.
func TestSessionsInAnyOrder(t *testing.T) {
	kinds := []Kind{EvSpawn, EvSpawn, EvCall, EvCall, EvCall, EvResult, EvPrompt, EvIdle, EvFinish, EvFail, EvTokens}
	keys := []string{"down", "down", "up", "enter", "esc", "x", "X", "m", "a"}
	for seed := int64(1); seed <= 40; seed++ {
		r := rand.New(rand.NewSource(seed))
		w, u, c := newWorld(testRepo()), &UI{}, newCanvas(120, 40)
		agents := []string{"", ""}
		for i := 0; i < 80; i++ {
			s, call := fmt.Sprint("s", r.Intn(3)), fmt.Sprint("c", r.Intn(i+1))
			switch n := r.Intn(12); {
			case n == 0:
				w.ended(s)
			case n == 1:
				w.arrive(s, []Event{from(s, i, ev(EvCall, "", fmt.Sprint("old", i)))})
			case n < 5:
				u.handle(input{key: keys[r.Intn(len(keys))]}, w, c.W)
			default:
				e := ev(kinds[r.Intn(len(kinds))], agents[r.Intn(len(agents))], call)
				e.Paths, e.Tokens = []string{"/p/a.go"}, r.Intn(900)
				if e.Kind == EvSpawn {
					e.Agent = fmt.Sprint("a", i)
					agents = append(agents, e.Agent)
				}
				w.Apply(from(s, i, e), n == 5)
			}
			w.Step(0.2)
			u.advance(w, 0.2)
			draw(c, w, Status{}, u)
			if m := w.Main; m.leaving || m.gone || m.Parent != nil || slices.Contains(w.Agents, m) {
				t.Fatalf("seed %d, step %d: %+v can't be the first hub", seed, i, m)
			}
		}
	}
}

func TestSessionsInTheList(t *testing.T) {
	w := twoSessions()
	got := ""
	for _, a := range order(w) {
		got += a.ID + ","
	}
	if got != ",x,s2,y," {
		t.Errorf("order: %q", got)
	}
	column := func(w *World, id string) int {
		c, u := newCanvas(200, 50), &UI{List: 1}
		draw(c, w, Status{}, u)
		for y, row := range u.rows {
			if row == id {
				return strings.IndexAny(string([]rune(screen(c)[y])[:listWidth]), "t") // the type of the agents
			}
		}
		return -1
	}
	if a, b := column(w, "x"), column(play(testRepo(), "x says 2"), "x"); a != b+2 {
		t.Errorf("an agent starts in column %d, and with one session in %d", a, b)
	}
}

func TestSessionTitles(t *testing.T) {
	w := twoSessions()
	text := func() string {
		c := newCanvas(200, 50)
		draw(c, w, Status{}, &UI{List: 1})
		return strings.Join(screen(c), "\n")
	}
	for _, want := range []string{"2/2 agents working", "claude · Fix the login", "claude · Write the docs", "claude Fix the login", "claude Write the docs"} {
		if !strings.Contains(text(), want) {
			t.Errorf("%q is not on screen", want)
		}
	}
	w.Apply(Event{Kind: EvTitle, Session: "s2", Text: clean("Docs\x1b]0;T\a for\u202e all")}, true)
	if got := text(); !strings.Contains(got, "claude · Docs]0;T for· all") || strings.Contains(got, "claude · Write the docs") {
		t.Error("the title should replace the first prompt")
	}
	w.Apply(from("s2", 8, ev(EvCall, "", "c3")), true)
	w.Apply(from("s2", 9, ev(EvCall, "y", "c4")), true)
	if n := len(w.Ticker); w.Ticker[n-2].Who != "Docs]0;T for· all" || w.Ticker[n-1].Who != "t" {
		t.Errorf("the bottom lines should tell sessions apart: %+v", w.Ticker[n-2:])
	}
	w.Apply(from("s3", 10, ev(EvCall, "", "c5")), true) // no prompt, no title
	if n := len(w.Ticker); w.Ticker[n-1].Who != "claude" {
		t.Errorf("who is that? %+v", w.Ticker[n-1])
	}
	w.ended("s3")
	w.ended("s2")
	if strings.Contains(text(), "claude · ") {
		t.Error("one session needs no title")
	}
}

func TestConflictBetweenSessions(t *testing.T) {
	type step struct {
		session, agent string
		at             int
		kind           Kind // EvCall is an edit of a.go
	}
	const min = 60
	for _, c := range []struct {
		name  string
		steps []step
		want  bool
	}{
		{"both in the middle of a turn", []step{{"s1", "", 1, EvPrompt}, {"s2", "", 2, EvPrompt}, {"s1", "", 5, EvCall}, {"s2", "", 9, EvCall}}, true},
		{"the first had ended its turn", []step{{"s1", "", 1, EvPrompt}, {"s2", "", 2, EvPrompt}, {"s1", "", 5, EvCall}, {"s1", "", 6, EvIdle}, {"s2", "", 9, EvCall}}, false},
		{"the first goes on after the second's turn", []step{{"s1", "", 1, EvCall}, {"s1", "", 2, EvIdle}, {"s2", "", 5, EvCall}, {"s2", "", 6, EvIdle}, {"s1", "", 9, EvCall}}, false},
		{"a new turn, begun before the other's edit", []step{{"s2", "", 1, EvPrompt}, {"s1", "", 1, EvCall}, {"s1", "", 2, EvIdle}, {"s1", "", 4, EvCall}, {"s2", "", 5, EvCall}}, true},
		{"a new turn that begins with the edit", []step{{"s1", "", 1, EvPrompt}, {"s2", "", 1, EvPrompt}, {"s2", "", 2, EvIdle}, {"s2", "", 3, EvPrompt}, {"s1", "", 5, EvCall}, {"s2", "", 9, EvCall}}, true},
		{"a message from here begins one too", []step{{"s1", "", 1, EvPrompt}, {"s2", "", 1, EvPrompt}, {"s2", "", 2, EvIdle}, {"s2", "", 3, EvMail}, {"s1", "", 5, EvCall}, {"s2", "", 9, EvCall}}, true},
		{"asked again after the other's edit", []step{{"s1", "", 1, EvPrompt}, {"s2", "", 1, EvPrompt}, {"s2", "", 2, EvIdle}, {"s1", "", 5, EvCall}, {"s2", "", 6, EvPrompt}, {"s2", "", 9, EvCall}}, false},
		{"stopped before it did anything, and woken later", []step{{"s1", "", 1, EvPrompt}, {"s2", "", 1, EvPrompt}, {"s2", "", 2, EvIdle}, {"s2", "", 3, EvPrompt}, {"s2", "", 3, EvIdle}, {"s1", "", 5, EvCall}, {"s2", "", 9, EvCall}}, false},
		{"an agent's log says that it was stopped", []step{{"s1", "x", 1, EvSpawn}, {"s2", "", 1, EvPrompt}, {"s1", "x", 2, EvFinish}, {"s1", "x", 3, EvPrompt}, {"s2", "", 5, EvCall}, {"s1", "x", 9, EvCall}}, false},
		{"the second starts after the first's edit", []step{{"s1", "", 1, EvPrompt}, {"s1", "", 5, EvCall}, {"s2", "", 6, EvPrompt}, {"s2", "", 9, EvCall}}, false},
		{"the first has been silent for long", []step{{"s1", "", 1, EvCall}, {"s2", "", 1 + 11*min, EvCall}}, false},
		{"an agent and another session", []step{{"s1", "x", 1, EvSpawn}, {"s2", "", 2, EvPrompt}, {"s1", "x", 5, EvCall}, {"s2", "", 9, EvCall}}, true},
		{"an agent and its own session, idle", []step{{"s1", "x", 1, EvSpawn}, {"s1", "", 3, EvCall}, {"s1", "", 4, EvIdle}, {"s1", "x", 9, EvCall}}, true},
		{"agents of two sessions", []step{{"s1", "x", 1, EvSpawn}, {"s2", "y", 2, EvSpawn}, {"s1", "x", 5, EvCall}, {"s2", "y", 9, EvCall}}, true},
	} {
		w := newWorld(testRepo())
		for _, s := range c.steps {
			if s.kind != EvCall {
				w.Apply(from(s.session, s.at, ev(s.kind, s.agent, "")), true)
				continue
			}
			for _, e := range changeEvents(s.at, s.agent, "/p/a.go") {
				e.CallID += s.session
				w.Apply(from(s.session, s.at, e), true)
			}
		}
		if got := len(w.clashes()) == 1; got != c.want {
			t.Errorf("%s: %q, want a conflict: %v", c.name, clashText(w), c.want)
		}
	}

	const both = `claude "Fix the login"`
	for _, c := range []struct {
		first, last string // an agent, or a session for its hub
		gone        string // a session that leaves in between
		want        string // who made the first change
	}{
		{"s1", "s2", "", both},
		{"s1", "x", "", both}, // the bottom line doesn't say whose agent x is
		{"s1", "x", "s2", "claude"},
		{"s1", "x", "s2 falls apart", "claude"},
		{"s2", "s1", "s2", "another claude"}, // it was killed in the middle of a turn
	} {
		w := twoSessions()
		gone, falls := strings.CutSuffix(c.gone, " falls apart")
		for i, who := range []string{c.first, c.last} {
			session, agent := who, ""
			if who == "x" {
				session, agent = "s1", who
			}
			for _, e := range changeEvents(10+i, agent, "/p/a.go") {
				e.CallID += who
				w.Apply(from(session, 10+i, e), true)
			}
			if w.ended(gone); !falls {
				run4(&UI{}, w)
			}
		}
		at := time.Unix(10, 0).Local().Format("15:04:05")
		if got, want := w.Ticker[len(w.Ticker)-1].Text, "! a.go edited, "+c.want+" edited it "+at; got != want {
			t.Errorf("%+v\ngot  %s\nwant %s", c, got, want)
		}
	}
}

// After /compact the log has a summary that looks like a prompt. It asks for
// nothing, so it doesn't start a turn. Nor does it end one.
func TestSummaryStartsNoTurn(t *testing.T) {
	summary := func(mark string) string {
		return `{"type":"user","uuid":"sum",` + mark + `"timestamp":"1970-01-01T00:00:04Z","message":{"content":"This session is being continued"}}` + "\n"
	}
	const marked = `"isCompactSummary":true,`
	repo := t.TempDir()
	a, b := filepath.Join(repo, "a.go"), filepath.Join(repo, "b.go")
	for _, c := range []struct {
		name, two string // the log of the second session up to second 4
		want      int
	}{
		{"compacted between two turns", sessionLog("two") + endOfTurn("two", 3) + summary(marked), 0},
		{"a prompt between two turns", sessionLog("two") + endOfTurn("two", 3) + summary(""), 1},
		{"compacted in the middle of a turn", sessionLog("two", "3 "+b) + summary(marked), 1},
	} {
		dir := folder(t, map[string]string{"one": sessionLog("one", "5 "+a), "two": c.two + editRecords("two9", 9, a)})
		p, err := openProject(options{repo: repo}, "/p", []Session{session(dir, "one"), session(dir, "two")}, time.Unix(10, 0))
		if err != nil {
			t.Fatal(err)
		}
		if n := len(p.w.clashes()); n != c.want {
			t.Errorf("%s: %d conflicts, want %d", c.name, n, c.want)
		}
	}
}

func TestMessageGoesToItsSession(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CLAUDE_NET_HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	project := t.TempDir()
	if _, err := connect(project, "/bin/claude-net"); err != nil {
		t.Fatal(err)
	}
	w := twoSessions()
	u := &UI{post: &post{project: project}}
	u.handle(input{key: "m"}, w, 200)
	if u.Writing {
		t.Error("nothing is picked, so it isn't clear who should get it")
	}
	for id, box := range map[string]string{"": "s1/main", "x": "s1/x", "s2": "s2/main", "y": "s2/y"} {
		if err := u.post.send(w, w.byID[id], "hello"); err != nil {
			t.Fatal(err)
		}
		if n := len(filesIn(filepath.Join(home, "mail", box), "*.json")); n != 1 {
			t.Errorf("%d messages in %s", n, box)
		}
	}
	w.Apply(from("s2", 9, ev(EvFinish, "y", "")), false)
	if err := u.post.send(w, w.byID["y"], "pass it on"); err != nil {
		t.Fatal(err)
	}
	inbox := func() []string { return filesIn(filepath.Join(home, "mail", "s2/main"), "*.json") }
	if n := len(inbox()); n != 2 {
		t.Errorf("the session of a finished agent has %d messages", n)
	}
	u.post.check(w, time.Now()) // y finished without reading its own
	u.post.check(w, time.Now().Add(6*time.Second))
	if n := len(inbox()); n != 3 {
		t.Errorf("then it has %d", n)
	}
	for _, f := range inbox() {
		os.Remove(f)
	}
	w.Step(1)
	u.post.check(w, time.Now())
	if w.byID["s2"].Flash != w.Now || w.Main.Flash == w.Now {
		t.Error("the session that got it should light up")
	}

	// Whether claude can be woken depends on the agent's own session.
	w.Apply(from("s2", 10, ev(EvIdle, "", "")), false)
	writeFile(t, filepath.Join(home, "mail", "s2", "waiter"), fmt.Sprint(os.Getpid()), 0)
	if a, b := u.deliveryHint(w, w.byID["s2"]), u.deliveryHint(w, w.Main); !strings.Contains(a, "this wakes it up") || strings.Contains(b, "idle") {
		t.Errorf("s2: %q, s1: %q", a, b)
	}

	w.ended("s1") // with one left it is clear again
	u.handle(input{key: "m"}, w, 200)
	if !u.Writing || u.selected(w) != w.byID["s2"] {
		t.Error("the message should be for the session that is left")
	}
}

func TestDeletionsAreKeptPerSession(t *testing.T) {
	t.Setenv("CLAUDE_NET_HOME", t.TempDir())
	w, u := twoSessions(), &UI{post: &post{}}
	w.Apply(from("s1", 9, ev(EvFinish, "x", "")), true)
	w.Apply(from("s2", 9, ev(EvFinish, "y", "")), true)
	u.Picked, u.ID = true, "s2"
	u.removeOne(w)
	if w.byID["s2"].leaving || !strings.Contains(w.Ticker[len(w.Ticker)-1].Text, "main session") {
		t.Error("a session that is open can't be deleted")
	}
	u.removeUnused(w)
	for session, id := range map[string]string{"s1": "x", "s2": "y"} {
		if was, err := loadDeleted(session); err != nil || len(was) != 1 || was[id] == 0 && id == "y" {
			t.Errorf("%s: %v %v", session, was, err)
		}
	}

	// The list of one session can name an agent that another shows, if it was
	// split off. Main hubs stay in any case.
	w = twoSessions()
	was := map[string]int{"y": 9, "s2": 9}
	if w.dropDeleted("s1", was); ids(w) != "x s2 y" {
		t.Errorf("what was deleted in one session is gone from the other: %s", ids(w))
	}
	if w.dropDeleted("s2", was); ids(w) != "x s2" {
		t.Errorf("only y was deleted: %s", ids(w))
	}
	for _, id := range []string{"", "s2"} {
		w.byID[id].State = Done
		c, u := newCanvas(200, 50), &UI{Picked: true, ID: id, Open: true, follow: true}
		run4(u, w)
		draw(c, w, Status{}, u)
		if slices.ContainsFunc(u.buttons, func(b button) bool { return b.key == "x" }) || len(w.unused()) != 0 {
			t.Errorf("hub %q can be deleted", id)
		}
	}
}

func TestSeveralSessionsDrawAtAnySize(t *testing.T) {
	w := newWorld(testRepo())
	for i := 0; i < 8; i++ {
		s := fmt.Sprint("s", i)
		w.Apply(from(s, i, prompt("Do "+s)), true)
		w.Apply(from(s, i, ev(EvSpawn, "x"+fmt.Sprint(i), "")), true)
		w.Apply(from(s, i, ev(EvCall, "", "c"+s)), true)
	}
	w.Apply(from("s3", 9, ev(EvSpawn, "x", "")), true) // the one drawAnySize opens
	w.Settle()
	for _, m := range w.mains() {
		if x, y := w.hub(m); math.Hypot(x, y) < 0.5 {
			t.Errorf("%s is in the middle", m.Session)
		}
	}
	drawAnySize(w, func(*Canvas, *UI) {})
	colors := map[RGB]bool{}
	for _, m := range w.mains() {
		colors[m.Color] = true
		if m.Color == yellow || m.Color == crimson {
			t.Errorf("%v means something else", m.Color)
		}
	}
	if len(w.mains()) != 8 || len(colors) < 7 {
		t.Errorf("%d sessions in %d colours", len(w.mains()), len(colors))
	}
}
