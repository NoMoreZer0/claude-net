package main

import (
	"fmt"
	"os"
	"path/filepath"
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
		list       string        // in the list of running sessions; "-" if there is no list
		open       bool
	}{
		{"running, and silent for long", 24 * time.Hour, 0, fmt.Sprintf(`{"pid":%d,"sessionId":"s"}`, os.Getpid()), true},
		{"its process is gone", 3 * m, 0, fmt.Sprintf(`{"pid":%d,"sessionId":"s"}`, noProcess), false},
		{"its process is gone, but only just", 1 * m, 0, fmt.Sprintf(`{"pid":%d,"sessionId":"s"}`, noProcess), true},
		{"another one is running", 3 * m, 0, fmt.Sprintf(`{"pid":%d,"sessionId":"other"}`, os.Getpid()), false},
		{"not listed, but at work", 1 * m, 0, fmt.Sprintf(`{"pid":%d,"sessionId":"other"}`, os.Getpid()), true},
		{"not listed, but an agent is at work", 30 * m, 1 * m, fmt.Sprintf(`{"pid":%d,"sessionId":"other"}`, os.Getpid()), true},
		{"a process id that means every process", 3 * m, 0, `{"pid":-1,"sessionId":"s"}`, false},
		{"the list can't be read", 50 * m, 0, `{"pid":`, true},
		{"the list is of something else", 50 * m, 0, `{"version":1}`, true},
		{"no list, not long ago", 50 * m, 0, "-", true},
		{"no list, long ago", 70 * m, 0, "-", false},
	} {
		home := logHome(t)
		dir := filepath.Join(home, "projects", "-p")
		writeFile(t, filepath.Join(dir, "s.jsonl"), "{}\n", c.log)
		if c.agent > 0 {
			writeFile(t, filepath.Join(dir, "s", "subagents", "agent-a.jsonl"), "{}\n", c.agent)
		}
		if c.list != "-" {
			writeFile(t, filepath.Join(home, "sessions", "1.json"), c.list, 0)
			writeFile(t, filepath.Join(home, "sessions", "1.abc.key"), `{"pid":1,"sessionId":"s"}`, 0)
		}
		got := openSessions(time.Now(), dir)
		if (len(got) == 1) != c.open {
			t.Errorf("%s: got %v, want open: %v", c.name, got, c.open)
		}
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
