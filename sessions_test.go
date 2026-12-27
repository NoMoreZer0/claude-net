package main

import (
	"fmt"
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
}
