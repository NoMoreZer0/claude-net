package main

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const (
	callLine   = `{"type":"assistant","timestamp":"2026-01-01T00:00:01Z","cwd":"/p","message":{"id":"m1","stop_reason":"tool_use","usage":{"output_tokens":500},"content":[{"type":"tool_use","id":"t1","name":"Read","input":{"file_path":"/p/a.go"}}]}}`
	resultLine = `{"type":"user","timestamp":"2026-01-01T00:00:02Z","message":{"content":[{"type":"tool_result","tool_use_id":"t1","is_error":true,"content":"x\ny"}]}}`
	backCall   = `{"type":"assistant","timestamp":"2026-01-01T00:00:03Z","message":{"id":"m2","content":[{"type":"tool_use","id":"t2","name":"SubagentHandback","input":{}}]}}`
	backResult = `{"type":"user","timestamp":"2026-01-01T00:00:04Z","message":{"content":[{"type":"tool_result","tool_use_id":"t2","content":"ok"}]}}`
)

func kinds(evs []Event) string {
	names := []string{"spawn", "call", "result", "tokens", "finish", "fail", "prompt", "text", "mail", "idle"}
	var out []string
	for _, e := range evs {
		out = append(out, names[e.Kind])
	}
	return strings.Join(out, " ")
}

func TestParseAgentLife(t *testing.T) {
	p := newParser("x", agentMeta{AgentType: "tester", ToolUseID: "launch"})
	var evs []Event
	for _, l := range []string{callLine, callLine, resultLine, backCall, backResult, "not json", `{"type":"new-kind"}`} {
		evs = append(evs, p.parse([]byte(l))...)
	}
	// The repeated record must not count its tokens twice.
	if got, want := kinds(evs), "spawn tokens call call result finish"; got != want {
		t.Fatalf("got %q want %q", got, want)
	}
	if evs[0].CallID != "launch" || evs[2].Paths[0] != "/p/a.go" || !evs[4].Err || evs[4].Lines != 2 {
		t.Fatalf("wrong details: %+v", evs)
	}
}

func TestNotifications(t *testing.T) {
	for status, want := range map[string]Kind{"completed": EvFinish, "failed": EvFail, "killed": EvFail} {
		l := fmt.Sprintf(`{"type":"queue-operation","operation":"enqueue","content":"<task-notification>\n<task-id>x</task-id>\n<status>%s</status>"}`, status)
		evs := newParser("", agentMeta{}).parse([]byte(l))
		if len(evs) != 1 || evs[0].Kind != want || evs[0].Agent != "x" {
			t.Errorf("%s: %+v", status, evs)
		}
	}
	quoted := `{"type":"queue-operation","operation":"enqueue","content":"look: <task-notification><task-id>x</task-id><status>failed</status>"}`
	if evs := newParser("", agentMeta{}).parse([]byte(quoted)); len(evs) != 0 {
		t.Errorf("quoted notification was believed: %+v", evs)
	}
}

func TestCleanStripsTerminalCodes(t *testing.T) {
	if got := clean("a\x1b[31m\nПривет\u009b界"); got != "a[31m Привет·" {
		t.Fatalf("%q", got)
	}
}

func TestCommandPaths(t *testing.T) {
	got := strings.Join(commandPaths(`cat src/a.go | grep "x" > /tmp/o && ls ..`, "/p"), " ")
	if got != "/p/src/a.go /tmp/o" {
		t.Fatal(got)
	}
}

func TestCallChanges(t *testing.T) {
	for _, c := range []struct{ tool, key, value, want string }{
		{"Edit", "file_path", "a.go", "[{/p/a.go true}]"},
		{"MultiEdit", "file_path", "a.go", "[{/p/a.go true}]"},
		{"Write", "file_path", "a.go", "[{/p/a.go true}]"},
		{"NotebookEdit", "notebook_path", "/p/n.ipynb", "[{/p/n.ipynb true}]"},
		{"Bash", "command", "rm a.go", "[{/p/a.go false}]"},
		{"Read", "file_path", "a.go", "[]"},
		{"Edit", "nothing", "", "[]"},
	} {
		if got := fmt.Sprint(changesOf(c.tool, map[string]any{c.key: c.value}, "/p")); got != c.want {
			t.Errorf("%s: got %s want %s", c.tool, got, c.want)
		}
	}
}

func TestResultSaysIfItRan(t *testing.T) {
	for _, c := range []struct {
		failed  bool
		content string
		ran     bool
	}{
		{false, "ok", true},
		{true, `Exit code 1\nboom`, true},
		{true, "The user doesn't want to proceed", false},
	} {
		p := newParser("", agentMeta{})
		call := p.parse([]byte(`{"type":"assistant","cwd":"/p/src","message":{"id":"m","content":[{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"rm a.go"}}]}}`))
		if len(call) != 1 || fmt.Sprint(call[0].Changes) != "[{/p/src/a.go false}]" {
			t.Fatalf("call: %+v", call)
		}
		done := p.parse([]byte(fmt.Sprintf(`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t1","is_error":%v,"content":"%s"}]}}`, c.failed, c.content)))
		if len(done) != 1 || done[0].Ran != c.ran {
			t.Errorf("%s: %+v", c.content, done)
		}
	}
}

func testRepo() *Repo {
	r := buildRepo("/p", []string{"a.go", "src/b.go"})
	r.layout()
	return r
}

func TestRepoFindAndCollapse(t *testing.T) {
	r := testRepo()
	if n, _, ok := r.Find("/p/src/b.go"); !ok || r.Nodes[n].Path != "src/b.go" {
		t.Fatal("known file not found")
	}
	if n, near, ok := r.Find("/p/src/new/c.go"); !ok || n != -1 || r.Nodes[near].Path != "src" {
		t.Fatal("new file should sit beside src")
	}
	if _, _, ok := r.Find("/pother/a.go"); ok {
		t.Fatal("outside path accepted")
	}
	var many []string
	for i := 0; i < 5000; i++ {
		many = append(many, fmt.Sprintf("d%d/sub/f%d.go", i%50, i))
	}
	big := buildRepo("/p", many)
	if len(big.Nodes) != 101 { // root + 50 folders + 50 subfolders
		t.Fatalf("collapsed to %d nodes", len(big.Nodes))
	}
}

func TestNodeFor(t *testing.T) {
	w := newWorld(testRepo())
	for _, c := range []struct {
		path string
		grow bool
		want string
	}{
		{"/p/a.go", false, "a.go"},
		{"/p/src/new.go", false, ""}, // it could be any word of a command
		{"/p/src/new.go", true, "src/new.go"},
		{"/p", true, ""},
		{"/etc/hosts", true, ""},
	} {
		got := ""
		if n, ok := w.nodeFor(c.path, c.grow); ok {
			got = w.Repo.Nodes[n].Path
		}
		if got != c.want {
			t.Errorf("%s: got %q want %q", c.path, got, c.want)
		}
	}
}

func ev(k Kind, agent, call string) Event {
	return Event{Kind: k, Agent: agent, CallID: call, T: time.Unix(1, 0), AgentType: "t"}
}

func TestWorldAgentLife(t *testing.T) {
	w := newWorld(testRepo())
	w.Apply(ev(EvCall, "", "c1"), false)
	w.Apply(ev(EvSpawn, "x", "c1"), false)
	w.Apply(ev(EvCall, "x", "c2"), false)
	w.Apply(ev(EvSpawn, "y", "c2"), false) // nested
	if w.Active() != 2 || w.byID["y"].Parent != w.byID["x"] {
		t.Fatal("nesting is wrong")
	}
	w.Apply(ev(EvFinish, "x", ""), false)
	w.Apply(ev(EvFail, "", "c2"), false) // failure reported by launching call
	w.Apply(ev(EvFail, "a-background-shell", ""), false)
	if w.Active() != 0 || w.byID["y"].State != Failed || w.totals().fails != 1 {
		t.Fatal("endings are wrong")
	}
	w.Apply(ev(EvCall, "x", "c3"), false)
	if w.Active() != 1 {
		t.Fatal("resumed agent should be working again")
	}
}

func TestDrawAnySize(t *testing.T) {
	w := newWorld(testRepo())
	w.Apply(ev(EvSpawn, "x", ""), false)
	e := ev(EvCall, "x", "c")
	e.Paths, e.Explicit = []string{"/p/a.go", "/p/new.go", "/etc/hosts"}, true
	w.Apply(e, false)
	w.Apply(Event{Kind: EvTokens, Agent: "x", Tokens: 1e6}, false)
	drawAnySize(w, func(*Canvas, *UI) {})
	w.Apply(ev(EvFail, "x", ""), false)
	w.Step(0.3)
	draw(newCanvas(80, 24), w, Status{}, &UI{})
}

// drawAnySize draws a world on screens of many sizes, also with agent x open.
func drawAnySize(w *World, check func(*Canvas, *UI)) {
	for i, s := range [][2]int{{1, 1}, {3, 9}, {20, 6}, {60, 5}, {400, 120}, {80, 24}, {1, 1}, {3, 9}, {45, 8}, {60, 7}, {400, 120}, {80, 24}} {
		c := newCanvas(s[0], s[1])
		u := &UI{List: 1, follow: true}
		if i >= 6 {
			u.Picked, u.ID, u.Open = true, "x", true
		}
		for i := 0; i < 40; i++ {
			w.Step(0.05)
			draw(c, w, Status{Mode: "LIVE"}, u)
			check(c, u)
			c.flush()
		}
	}
}

func TestFlushOnlyRedrawsChanges(t *testing.T) {
	c := newCanvas(10, 2)
	c.dot(lNode, 1, 3, RGB{1, 2, 3})
	if s := c.flush(); !strings.Contains(s, "⢀") && !strings.Contains(s, "\u2880") {
		t.Fatalf("wrong braille: %q", s)
	}
	if s := c.flush(); strings.Contains(s, "\x1b[1;1H") {
		t.Fatalf("redrew unchanged cells: %q", s)
	}
}

func TestFeedReadsPartialLinesAndNewAgents(t *testing.T) {
	dir := t.TempDir()
	main := filepath.Join(dir, "s.jsonl")
	write := func(p, s string) {
		t.Helper()
		f, err := os.OpenFile(p, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if _, err := f.WriteString(s); err != nil {
			t.Fatal(err)
		}
	}
	poll := func(f *feed) string {
		t.Helper()
		evs, err := f.poll()
		if err != nil {
			t.Fatal(err)
		}
		return kinds(evs)
	}
	write(main, callLine[:50])
	f := newFeed(Session{File: main})
	if got := poll(f); got != "" {
		t.Fatal(got)
	}
	write(main, callLine[50:]+"\n")
	if got := poll(f); got != "tokens call" {
		t.Fatal(got)
	}
	sub := filepath.Join(dir, "s", "subagents")
	if err := os.MkdirAll(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(sub, "agent-x.jsonl"), callLine+"\n")
	if got := poll(f); got != "" {
		t.Fatal("agent shown before its metadata: " + got)
	}
	write(filepath.Join(sub, "agent-x.meta.json"), `{"agentType":"tester"}`)
	if got := poll(f); got != "spawn tokens call" {
		t.Fatal(got)
	}
}

func TestPlayerSkipsIdleTime(t *testing.T) {
	w := newWorld(testRepo())
	a, b := ev(EvCall, "", "1"), ev(EvCall, "", "2")
	b.T = a.T.Add(5 * time.Hour)
	p := &player{events: []Event{a, b}, speed: 1, idle: 0.5}
	p.advance(w, 0.1)
	if p.next != 1 {
		t.Fatal("first event should play at once")
	}
	p.advance(w, 0.6)
	if p.next != 2 {
		t.Fatal("idle time was not skipped")
	}
}

func TestDecodeInput(t *testing.T) {
	ins, rest := decode([]byte("j\x1b[A\x1b[<0;12;5M\x1b[<0;12;5m\x1b[<65;3;4M\r\x1b[5~\x1b[<0;1"))
	var got []string
	for _, i := range ins {
		got = append(got, fmt.Sprintf("%s:%d,%d", i.key, i.x, i.y))
	}
	if s := strings.Join(got, " "); s != "j:0,0 up:0,0 click:11,4 wheeldown:2,3 enter:0,0 pgup:0,0" {
		t.Fatal(s)
	}
	if ins, _ = decode(append(rest, "0;2M"...)); len(ins) != 1 || ins[0] != (input{"click", 9, 1}) {
		t.Fatalf("split sequence: %+v", ins)
	}
	if ins, rest = decode([]byte("\x1b")); len(ins) != 1 || ins[0].key != "esc" || rest != nil {
		t.Fatal("lone escape")
	}
}

func TestPickAndOpen(t *testing.T) {
	w := newWorld(testRepo())
	w.Apply(ev(EvSpawn, "x", ""), false)
	w.Apply(ev(EvSpawn, "y", ""), false)
	w.Apply(ev(EvFinish, "y", ""), false)
	w.Step(5)
	c, u := newCanvas(200, 50), &UI{follow: true}
	draw(c, w, Status{}, u)
	do := func(k string) { u.handle(input{key: k}, w, c.W) }
	do("up") // wraps in from the end: finished agents are last
	if u.ID != "y" {
		t.Fatalf("picked %q", u.ID)
	}
	do("up")
	do("enter")
	if u.ID != "x" || !u.Open {
		t.Fatal("open failed")
	}
	do("esc")
	do("esc")
	if u.Open || u.Picked {
		t.Fatal("escape should close, then unpick")
	}
	for _, h := range u.hubs {
		if h.id == "x" {
			u.click(h.x, h.y)
		}
	}
	if u.ID != "x" || u.Open {
		t.Fatal("clicking a cluster should pick it")
	}
	for y, id := range u.rows {
		if id == "x" {
			u.click(5, y)
		}
	}
	if !u.Open {
		t.Fatal("clicking the picked agent should open it")
	}
}

func TestLogScrollHoldsPosition(t *testing.T) {
	w := newWorld(testRepo())
	w.Apply(ev(EvSpawn, "x", ""), false)
	more := func() {
		for i := 0; i < 100; i++ {
			w.Apply(ev(EvCall, "x", fmt.Sprint(i)), false)
		}
	}
	more()
	c, u := newCanvas(200, 40), &UI{Picked: true, ID: "x", Open: true, follow: true}
	draw(c, w, Status{}, u)
	u.scroll(-10)
	at := u.top
	more()
	draw(c, w, Status{}, u)
	if u.top != at || at == 0 {
		t.Fatalf("reading position moved from %d to %d", at, u.top)
	}
	u.scroll(1 << 20)
	more()
	draw(c, w, Status{}, u)
	if u.top != u.lines-u.page {
		t.Fatal("should follow the end again")
	}
}

func TestTaskAndReportText(t *testing.T) {
	p := newParser("x", agentMeta{})
	evs := p.parse([]byte(`{"type":"user","message":{"content":"Do it\n  - a\u001b[2J"}}`))
	if kinds(evs) != "spawn prompt" || evs[1].Text != "Do it\n  - a[2J" {
		t.Fatalf("%+v", evs)
	}
	p.parse([]byte(strings.Replace(backCall, `"input":{}`, `"input":{"message":"All good"}`, 1)))
	if evs = p.parse([]byte(backResult)); evs[0].Text != "All good" {
		t.Fatalf("%+v", evs)
	}
}

func callHook(event, agent string) string {
	var out strings.Builder
	hook(strings.NewReader(fmt.Sprintf(`{"session_id":"s","agent_id":%q,"hook_event_name":%q}`, agent, event)), &out)
	return out.String()
}

func TestMailReachesOnlyItsAgentOnce(t *testing.T) {
	t.Setenv("CLAUDE_NET_HOME", t.TempDir())
	if _, err := postMail("s", "x", mail{Text: "hello", Sent: time.Now()}); err != nil {
		t.Fatal(err)
	}
	for _, other := range []string{callHook("PostToolUse", "y"), callHook("PostToolUse", ""), callHook("PreToolUse", "x")} {
		if other != "" {
			t.Fatal("wrong recipient: " + other)
		}
	}
	got := make(chan string, 8)
	for i := 0; i < 8; i++ { // parallel tool calls
		go func() { got <- callHook("PostToolUse", "x") }()
	}
	n := 0
	for i := 0; i < 8; i++ {
		if strings.Contains(<-got, "hello") {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("delivered %d times", n)
	}
	if _, err := postMail("s", "../x", mail{}); err == nil {
		t.Fatal("path in agent id accepted")
	}
}

func TestMailAtStopKeepsAgentGoing(t *testing.T) {
	t.Setenv("CLAUDE_NET_HOME", t.TempDir())
	if callHook("SubagentStop", "x") != "" {
		t.Fatal("must not block without mail")
	}
	postMail("s", "x", mail{Text: "wait", Sent: time.Now()})
	if s := callHook("SubagentStop", "x"); !strings.Contains(s, `"decision":"block"`) || !strings.Contains(s, "wait") {
		t.Fatal(s)
	}
}

func TestDeliveredMailShowsInLog(t *testing.T) {
	raw, _ := json.Marshal(map[string]any{"type": "attachment", "attachment": map[string]any{
		"type": "hook_additional_context", "content": []string{mailText([]mail{{Text: "one\ntwo"}, {Text: "three"}})}}})
	evs := newParser("x", agentMeta{}).parse(raw)
	if kinds(evs) != "mail mail" || evs[0].Text != "one\ntwo" || evs[1].Text != "three" {
		t.Fatalf("%+v", evs)
	}
}

func TestWriteMessage(t *testing.T) {
	t.Setenv("CLAUDE_NET_HOME", t.TempDir())
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	project := t.TempDir()
	w := newWorld(testRepo())
	w.Apply(ev(EvSpawn, "x", ""), false)
	u := &UI{follow: true, Picked: true, ID: "x", post: &post{session: "s", project: project}}
	typeIn := func(s string) {
		ins, _ := decode([]byte(s))
		for _, in := range ins {
			u.handle(in, w, 100)
		}
	}
	typeIn("m")
	if u.Writing {
		t.Fatal("must not open while not connected")
	}
	if _, err := connect(project, "/bin/claude-net"); err != nil {
		t.Fatal(err)
	}
	typeIn("mПривет qj\x7f\x1b[200~a\rb\x1b[201~")
	if string(u.draft) != "Привет qa\nb" {
		t.Fatalf("%q", string(u.draft))
	}
	draw(newCanvas(80, 24), w, Status{}, u)
	draw(newCanvas(4, 4), w, Status{}, u)
	typeIn("\r")
	if !u.Writing || !u.Open || len(u.draft) != 0 || u.post.waiting(w.byID["x"]) != 1 {
		t.Fatal("not sent")
	}
	if !strings.Contains(callHook("PostToolUse", "x"), `Привет qa\nb`) {
		t.Fatal("not received")
	}
	u.post.check(w, time.Now())
	if u.post.waiting(w.byID["x"]) != 0 {
		t.Fatal("delivery not noticed")
	}

	// A message an agent finished without reading goes through the main session.
	typeIn("late\r")
	w.Apply(ev(EvFinish, "x", ""), false)
	u.post.check(w, time.Now())
	u.post.check(w, time.Now().Add(6*time.Second))
	if s := callHook("PostToolUse", ""); !strings.Contains(s, "subagent x") || !strings.Contains(s, "late") {
		t.Fatal("not rerouted: " + s)
	}
}

func TestConnectKeepsOtherSettings(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	dir := t.TempDir()
	path := filepath.Join(dir, ".claude", "settings.local.json")
	os.MkdirAll(filepath.Dir(path), 0o755)
	orig := `{"big":12345678901234567,"hooks":{"Stop":[{"hooks":[{"command":"a && b","type":"command"}]}]}}`
	os.WriteFile(path, []byte(orig), 0o600)
	before, _ := readSettings(path)
	for i := 0; i < 2; i++ { // the second time changes nothing
		if _, err := connect(dir, "/bin/claude-net"); err != nil {
			t.Fatal(err)
		}
	}
	s, _ := readSettings(path)
	if n := len(s["hooks"].(map[string]any)["Stop"].([]any)); n != 2 || !connected(dir) {
		t.Fatalf("%d Stop hooks", n)
	}
	if _, err := disconnect(dir); err != nil {
		t.Fatal(err)
	}
	after, _ := readSettings(path)
	if fmt.Sprint(before) != fmt.Sprint(after) || connected(dir) {
		t.Fatalf("settings changed:\n%v\n%v", before, after)
	}
	os.WriteFile(path, []byte("{broken"), 0o600)
	if _, err := connect(dir, "/bin/claude-net"); err == nil {
		t.Fatal("overwrote broken settings")
	}
}

func TestBlockedHandbackIsNotAnEnding(t *testing.T) {
	p := newParser("x", agentMeta{})
	p.parse([]byte(backCall))
	reply, _ := json.Marshal(map[string]any{"success": false, "message": "blocked\n" + mailText([]mail{{Text: "late"}})})
	raw, _ := json.Marshal(map[string]any{"type": "user", "message": map[string]any{"content": []any{map[string]any{
		"type": "tool_result", "tool_use_id": "t2", "content": []any{map[string]any{"type": "text", "text": string(reply)}}}}}})
	if evs := p.parse(raw); kinds(evs) != "mail" || !strings.HasPrefix(evs[0].Text, "late") {
		t.Fatalf("%+v", evs)
	}
}

func TestWaiterWakesOnMail(t *testing.T) {
	t.Setenv("CLAUDE_NET_HOME", t.TempDir())
	if canWake("s") {
		t.Fatal("nothing is listening yet")
	}
	var out strings.Builder
	code := make(chan int)
	go func() { code <- hookWait(strings.NewReader(`{"session_id":"s"}`), &out) }()
	for i := 0; !canWake("s"); i++ {
		if i > 100 {
			t.Fatal("listener did not start")
		}
		time.Sleep(20 * time.Millisecond)
	}
	postMail("s", mainBox, mail{Text: "wake up", Sent: time.Now()})
	if c := <-code; c != 2 || !strings.Contains(out.String(), "wake up") || canWake("s") {
		t.Fatalf("code %d, output %q", c, out.String())
	}
}

func TestNewerWaiterReplacesOlder(t *testing.T) {
	t.Setenv("CLAUDE_NET_HOME", t.TempDir())
	code := make(chan int)
	go func() { code <- hookWait(strings.NewReader(`{"session_id":"s"}`), io.Discard) }()
	for !canWake("s") {
		time.Sleep(20 * time.Millisecond)
	}
	f, _ := waiterFile("s")
	os.WriteFile(f, []byte("1"), 0o600)
	if c := <-code; c != 0 {
		t.Fatalf("replaced listener exited with %d", c)
	}
}

func TestMainGoesIdle(t *testing.T) {
	w := newWorld(testRepo())
	evs := newParser("", agentMeta{}).parse([]byte(`{"type":"assistant","message":{"id":"m","stop_reason":"end_turn","usage":{"output_tokens":5},"content":[{"type":"text","text":"Done"}]}}`))
	if kinds(evs) != "tokens text idle" {
		t.Fatal(kinds(evs))
	}
	for _, e := range evs {
		w.Apply(e, false)
	}
	if !w.Main.Idle {
		t.Fatal("should be idle")
	}
	w.Apply(ev(EvCall, "", "c"), false)
	if w.Main.Idle {
		t.Fatal("should be working")
	}
}

func TestWakeUpShowsInLog(t *testing.T) {
	body := mailText([]mail{{Text: "hi"}})
	for text, want := range map[string]string{
		"<task-notification>\n</task-notification>\n<system-reminder>\n" + body + "\n\n</system-reminder>": "mail",
		"why did it say: " + body: "prompt",
	} {
		raw, _ := json.Marshal(map[string]any{"type": "user", "message": map[string]any{"content": text}})
		evs := newParser("", agentMeta{}).parse(raw)
		if kinds(evs) != want || want == "mail" && evs[0].Text != "hi" {
			t.Errorf("%s: %+v", want, evs)
		}
	}
}

func TestChatPanel(t *testing.T) {
	t.Setenv("CLAUDE_NET_HOME", t.TempDir())
	w := newWorld(testRepo())
	w.Apply(ev(EvSpawn, "x", ""), false)
	a := w.byID["x"]
	u := &UI{Picked: true, ID: "x", Open: true, Writing: true, follow: true, post: &post{session: "s"}}
	u.draft = []rune(strings.Repeat("long ", 200) + "THE END")
	u.cur = len(u.draft)
	u.post.pending = []outgoing{{agent: a, box: "x", m: mail{Text: "are you there"}}}
	c := newCanvas(190, 50)
	draw(c, w, Status{}, u)
	row := func(y int) string {
		var b strings.Builder
		for x := u.logX; x < c.W; x++ {
			b.WriteRune(c.at(y*c.W + x).r)
		}
		return b.String()
	}
	var all string
	for y := 0; y < c.H; y++ {
		all += row(y) + "\n"
	}
	for _, want := range []string{"THE END", "are you there", "not read yet", "enter send"} {
		if !strings.Contains(all, want) {
			t.Errorf("panel lacks %q:\n%s", want, all)
		}
	}
	for _, s := range [][2]int{{1, 1}, {4, 4}, {12, 9}, {60, 7}, {80, 24}} {
		for _, d := range []string{"", "Привет", strings.Repeat("x", 4000)} {
			u.draft = []rune(d)
			u.cur = len(u.draft)
			draw(newCanvas(s[0], s[1]), w, Status{}, u)
		}
	}
}

func TestNewLineKeys(t *testing.T) {
	for seq, want := range map[string]string{
		"\r": "enter", "\n": "newline", "\x1b\r": "newline", "\x1b[13;2u": "newline", "\x1b[27;2;13~": "newline",
		"\x1b[13u": "enter", "\x1b[27u": "esc", "\x1b[99;5u": "\x03", "\x1b[1089;5u": "\x03", "\x1b[1;2A": "up",
	} {
		if ins, rest := decode([]byte(seq)); len(ins) != 1 || ins[0].key != want || len(rest) != 0 {
			t.Errorf("%q: %+v", seq, ins)
		}
	}
}

func TestEditDraft(t *testing.T) {
	const left, right, up, down = "\x1b[D", "\x1b[C", "\x1b[A", "\x1b[B"
	for keys, want := range map[string]string{
		"ac" + left + "b":                                 "ab|c",
		"abc" + left + left + "\x7f":                      "|bc",
		"abc" + left + "\x1b[3~":                          "ab|",
		left + "\x7f" + right + "x" + right:               "x|",
		"один два" + "\x1b[1;3D" + "и ":                   "один и |два",
		"one two\x1bb\x1bb" + "x":                         "x|one two",
		"one two\x17":                                     "one |",
		"one\ntwo\x1b[Hx\x1b[Fy":                          "one\nxtwoy|",
		"one\ntwo" + up + "x":                             "onex|\ntwo",
		"a\nlonger" + up + down + "x":                     "a\nlx|onger",
		"0123456789abc" + up + "x":                        "012x|3456789abc", // wrapped at 10
		"one\ntwo\x15":                                    "one\n|",
		up + up + down + "x" + up + up + "y" + down + "z": "yxz|",
	} {
		u := &UI{Picked: true, Writing: true, room: 10}
		ins, _ := decode([]byte(keys))
		for _, in := range ins {
			u.write(in, newWorld(testRepo()))
		}
		if got := string(u.draft[:u.cur]) + "|" + string(u.draft[u.cur:]); got != want {
			t.Errorf("%q: got %q want %q", keys, got, want)
		}
	}
}

func TestShapesStayInTheirDisc(t *testing.T) {
	in := func(f form, x, y, light float64) {
		t.Helper()
		if !(math.Hypot(x, y) <= 1.1 && light >= 0 && light <= 1) {
			t.Fatalf("%+v: %v,%v light %v", f, x, y, light)
		}
	}
	for s := 0; s <= shapes; s++ {
		for _, n := range []int{0, 1, 5, 40, 150} {
			for ph := 0.0; ph < 9; ph += 1.7 {
				f := form{s, float64(n), ph, math.Mod(ph, 1)}
				seen := map[[2]float64]bool{}
				for i := 0; i < n; i++ {
					x, y, light := f.call(i)
					in(f, x, y, light)
					if at := [2]float64{math.Round(x * 1e6), math.Round(y * 1e6)}; seen[at] && s != shapeHelix { // its strands cross
						t.Fatalf("%+v: call %d hides another", f, i)
					} else {
						seen[at] = true
					}
					if ax, ay := f.along(i, 1); math.Hypot(ax-x, ay-y) > 1e-9 {
						t.Fatalf("%+v: the way to call %d ends elsewhere", f, i)
					}
				}
				f.frame(true, func(x0, y0, x1, y1, light float64) {
					in(f, x0, y0, light)
					in(f, x1, y1, light)
				})
			}
		}
	}
}

func TestEachTypeKeepsItsShape(t *testing.T) {
	w := newWorld(testRepo())
	got := map[int]string{}
	for typ, want := range map[string]int{"tester": shapeRadar, "developer": shapeCircuit, "artist": shapeJelly, "designer": shapeCrystal, "composer": shapeHelix} {
		s := w.shapeFor(typ)
		if s != want || got[s] != "" || w.shapeFor(typ) != s {
			t.Fatalf("%s got shape %d", typ, s)
		}
		got[s] = typ
	}
	if s := w.shapeFor("general-purpose"); s != shapeGlobe { // the only free one
		t.Fatalf("got shape %d", s)
	}
	if s := w.shapeFor("test-runner"); s != shapeRadar { // all taken: the one that suits it
		t.Fatalf("got shape %d", s)
	}
}

func TestThinkingIsBetweenCalls(t *testing.T) {
	w := newWorld(testRepo())
	thinks := func(want bool) {
		t.Helper()
		if _, got := w.thinking(w.byID["x"]); got != want {
			t.Fatalf("thinking: %v", got)
		}
		draw(newCanvas(160, 50), w, Status{}, &UI{})
	}
	w.Apply(ev(EvSpawn, "x", ""), false)
	w.Step(1)
	thinks(true)
	w.Apply(ev(EvCall, "x", "a"), false)
	w.Apply(ev(EvCall, "x", "b"), false)
	w.Step(1)
	thinks(false)
	w.Apply(ev(EvResult, "x", "a"), false)
	thinks(false) // b still runs
	w.Apply(ev(EvResult, "x", "b"), false)
	thinks(true)
	w.Apply(ev(EvFinish, "x", ""), false)
	thinks(false)
	ph := w.byID["x"].phase
	w.Step(1)
	if w.byID["x"].phase != ph {
		t.Fatal("a finished agent should hold still")
	}
}

func TestTint(t *testing.T) {
	c := RGB{255, 0, 0}
	if tint(c, 0) != c || tint(c, 120) != (RGB{0, 255, 0}) || tint(c, -120) != (RGB{0, 0, 255}) {
		t.Fatal(tint(c, 0), tint(c, 120), tint(c, -120))
	}
}

func TestCameraFliesSmoothly(t *testing.T) {
	w := newWorld(testRepo())
	w.Apply(ev(EvSpawn, "x", ""), false)
	w.Apply(ev(EvSpawn, "y", ""), false)
	w.Step(5)
	u, c := &UI{follow: true}, newCanvas(190, 50)
	u.advance(w, 0.05)
	fly := func() camera {
		for i := 0; i < 30; i++ {
			was := u.last
			u.advance(w, 0.05)
			draw(c, w, Status{}, u)
			if r := u.last.z / was.z; r > 1.35 || r < 0.7 || math.Hypot(u.last.x-was.x, u.last.y-was.y) > 0.25 {
				t.Fatalf("jump from %+v to %+v", was, u.last)
			}
		}
		return u.last
	}
	u.pick("x")
	u.Open = true
	x, y := w.hub(w.byID["x"])
	if at := fly(); at.x != x || at.y != y || at.z < 2 {
		t.Fatalf("did not reach x: %+v", at)
	}
	u.pick("y")
	fly()
	u.Open, u.Picked = false, false
	if at := fly(); at != (camera{0, 0, 1}) || u.logX != -1 {
		t.Fatalf("did not come back: %+v", at)
	}
}
