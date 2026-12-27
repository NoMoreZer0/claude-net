package main

import "testing"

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
