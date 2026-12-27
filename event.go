package main

import (
	"encoding/json"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// The Claude Code log format is internal and may change between versions.
// Everything that knows about it lives in this file and source.go; the rest of
// the program only sees Events.

type Kind int

const (
	EvSpawn Kind = iota
	EvCall
	EvResult
	EvTokens
	EvFinish
	EvFail
	EvPrompt
	EvText  // the agent writing prose
	EvMail  // a message sent from claude-net arriving
	EvIdle  // the main session ended its turn
	EvTitle // Claude Code found a title for the session

	EvConflict // two agents changed the same file; no log says so, the world finds out
)

type Event struct {
	T       time.Time
	Kind    Kind
	Session string // whose logs it comes from
	Agent   string // "" is the main session
	CallID  string // tool call; for EvSpawn/EvFail the call that launched the agent

	Tool, Label string
	Paths       []string // absolute paths the call names
	Explicit    bool     // Paths come from a file argument, not from scanning a command
	Changes     []change // files the call writes to
	Lines       int
	Err         bool
	Ran         bool // for EvResult: the call was carried out, even if it failed
	Recap       bool // for EvPrompt: only a summary of what came before
	Tokens      int
	Text        string // full multi-line text: a task, prose, a report, an error

	AgentType, Desc string
}

// change is a file that a call writes to, moves or deletes.
type change struct {
	path string // absolute
	sure bool   // an edit tool names it; from a shell command it is a guess
}

type agentMeta struct {
	AgentType   string `json:"agentType"`
	Description string `json:"description"`
	ToolUseID   string `json:"toolUseId"`
}

type record struct {
	Type      string    `json:"type"`
	UUID      string    `json:"uuid"`
	Timestamp time.Time `json:"timestamp"`
	Cwd       string    `json:"cwd"`
	IsMeta    bool      `json:"isMeta"`
	IsSummary bool      `json:"isCompactSummary"`
	Operation string    `json:"operation"`
	Content   any       `json:"content"`
	Title     string    `json:"aiTitle"`
	// Attachment content is a list of strings for the hook output we look for.
	Attachment *struct {
		Type    string `json:"type"`
		Content any    `json:"content"`
	} `json:"attachment"`
	Message *struct {
		ID         string          `json:"id"`
		StopReason string          `json:"stop_reason"`
		Content    json.RawMessage `json:"content"`
		Usage      struct {
			OutputTokens int `json:"output_tokens"`
		} `json:"usage"`
	} `json:"message"`
}

type block struct {
	Type      string          `json:"type"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     map[string]any  `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	IsError   bool            `json:"is_error"`
	Text      string          `json:"text"`
	Content   json.RawMessage `json:"content"`
}

// parser turns the lines of one log file into events.
type parser struct {
	agent   string
	meta    agentMeta
	started bool
	cwd     string
	home    string            // first cwd
	tools   map[string]string // call id -> tool name
	tokens  map[string]int    // message id -> output tokens already reported
	report  string            // final report, until its delivery is confirmed
	title   string
	at      time.Time // of the latest record that has a time

	session string
	seen    map[string]string // see feed.share
}

func newParser(agent string, meta agentMeta) *parser {
	return &parser{agent: agent, meta: meta, tools: map[string]string{}, tokens: map[string]int{}}
}

func (p *parser) parse(line []byte) []Event {
	var r record
	if json.Unmarshal(line, &r) != nil {
		return nil
	}
	out := p.events(r)
	if p.seen != nil && r.UUID != "" {
		if first, ok := p.seen[r.UUID]; !ok {
			p.seen[r.UUID] = p.session
		} else if first != p.session {
			return nil
		}
	}
	return out
}

func (p *parser) events(r record) []Event {
	if !r.Timestamp.IsZero() {
		p.at = r.Timestamp
	}
	if r.Type == "ai-title" { // logged again and again, without a time
		if p.agent != "" || p.at.IsZero() || r.Title == p.title {
			return nil
		}
		p.title = r.Title
		return []Event{{T: p.at, Kind: EvTitle, Text: clean(r.Title)}}
	}
	if r.Cwd != "" {
		p.cwd = r.Cwd
		if p.home == "" {
			p.home = r.Cwd
		}
	}
	if r.Type == "queue-operation" {
		return p.notification(&r)
	}
	if r.Type == "attachment" && r.Attachment != nil && r.Attachment.Type == "hook_additional_context" {
		var out []Event
		list, _ := r.Attachment.Content.([]any)
		for _, c := range list {
			s, _ := c.(string)
			out = append(out, p.delivered(&r, s)...)
		}
		return out
	}
	if (r.Type != "user" && r.Type != "assistant") || r.Message == nil {
		return nil
	}

	var out []Event
	add := func(e Event) {
		e.T, e.Agent = r.Timestamp, p.agent
		out = append(out, e)
	}
	if !p.started {
		p.started = true
		if p.agent != "" {
			add(Event{Kind: EvSpawn, AgentType: clean(p.meta.AgentType), Desc: clean(p.meta.Description), CallID: p.meta.ToolUseID})
		}
	}

	idle := func() { // a session waits for the user again, while an agent reports back
		if p.agent == "" {
			add(Event{Kind: EvIdle})
		}
	}
	prompt := func(text string) {
		add(Event{Kind: EvPrompt, Label: clean(text), Text: cleanText(text), Recap: r.IsSummary})
		if strings.HasPrefix(text, "[Request interrupted by user") {
			idle()
		}
	}

	var blocks []block
	if json.Unmarshal(r.Message.Content, &blocks) != nil {
		var text string
		err := json.Unmarshal(r.Message.Content, &text)
		// Waking an idle session is logged as a notification, not as meta.
		if err == nil && r.Type == "user" && (r.IsMeta || strings.HasPrefix(text, "<task-notification>")) {
			out = append(out, p.delivered(&r, text)...)
		}
		if err == nil && r.Type == "user" &&
			!r.IsMeta && text != "" && !strings.HasPrefix(text, "<") {
			prompt(text)
		}
	}

	if r.Type == "assistant" {
		// One message is logged as several records that repeat its usage.
		if n := r.Message.Usage.OutputTokens; n > p.tokens[r.Message.ID] {
			add(Event{Kind: EvTokens, Tokens: n - p.tokens[r.Message.ID]})
			p.tokens[r.Message.ID] = n
		}
	}
	for _, b := range blocks {
		switch b.Type {
		case "text":
			if r.Type == "user" && r.IsMeta {
				out = append(out, p.delivered(&r, b.Text)...)
			}
			if strings.TrimSpace(b.Text) == "" || r.IsMeta {
				continue
			}
			if r.Type == "assistant" {
				add(Event{Kind: EvText, Text: cleanText(b.Text)})
			} else if !strings.HasPrefix(b.Text, "<") {
				prompt(b.Text)
			}
		case "tool_use":
			p.tools[b.ID] = b.Name
			if b.Name == "SubagentHandback" {
				p.report, _ = b.Input["message"].(string)
				continue
			}
			label, paths, explicit := describe(b.Name, b.Input, p.cwd)
			add(Event{Kind: EvCall, CallID: b.ID, Tool: toolName(b.Name), Label: label, Paths: paths, Explicit: explicit,
				Changes: changesOf(b.Name, b.Input, p.cwd)})
		case "tool_result":
			name := p.tools[b.ToolUseID]
			switch {
			case name == "SubagentHandback":
				var reply struct {
					Success *bool  `json:"success"`
					Message string `json:"message"`
				}
				json.Unmarshal([]byte(resultText(b.Content)), &reply)
				if reply.Success != nil && !*reply.Success {
					// A hook kept the agent going, usually to deliver a message.
					out = append(out, p.delivered(&r, reply.Message)...)
				} else if !b.IsError {
					add(Event{Kind: EvFinish, Text: cleanText(p.report)})
				}
				continue
			case b.IsError && (name == "Agent" || name == "Task"):
				e := Event{Kind: EvFail, CallID: b.ToolUseID, T: r.Timestamp}
				out = append(out, e)
			}
			e := Event{Kind: EvResult, CallID: b.ToolUseID, Err: b.IsError, Lines: countLines(b.Content)}
			if b.IsError {
				e.Text = trunc(cleanText(resultText(b.Content)), 600)
			}
			// A command that ran and then failed may have changed files before that.
			e.Ran = !b.IsError || strings.HasPrefix(e.Text, "Exit code")
			add(e)
		}
	}
	if r.Type == "assistant" {
		switch r.Message.StopReason {
		case "end_turn":
			if p.agent != "" {
				add(Event{Kind: EvFinish})
			}
			idle()
		case "stop_sequence": // Claude Code's own words, when a request failed
			idle()
		}
	}
	return out
}

// delivered finds claude-net messages in text a hook gave the agent.
func (p *parser) delivered(r *record, s string) []Event {
	var out []Event
	for _, part := range strings.Split(s, mailMarker)[1:] {
		if _, text, ok := strings.Cut(part, "Their message:\n"); ok {
			// Claude Code may add its own words after the hook's.
			text, _, _ = strings.Cut(text, "\n</system-reminder>")
			text, _, _ = strings.Cut(text, "\n\nAddress the hook's output")
			out = append(out, Event{T: r.Timestamp, Kind: EvMail, Agent: p.agent, Text: cleanText(text)})
		}
	}
	return out
}

var (
	reTaskID = regexp.MustCompile(`<task-id>([^<]+)</task-id>`)
	reStatus = regexp.MustCompile(`<status>([^<]+)</status>`)
)

// notification reads background-task endings, which land in the parent's log.
// Ids of background shells also appear here; the world ignores unknown ids.
func (p *parser) notification(r *record) []Event {
	s, _ := r.Content.(string)
	if r.Operation != "enqueue" || !strings.HasPrefix(strings.TrimSpace(s), "<task-notification>") {
		return nil
	}
	id, st := reTaskID.FindStringSubmatch(s), reStatus.FindStringSubmatch(s)
	if id == nil || st == nil {
		return nil
	}
	k := EvFail
	if st[1] == "completed" {
		k = EvFinish
	}
	return []Event{{T: r.Timestamp, Kind: k, Agent: id[1]}}
}

func countLines(raw json.RawMessage) int {
	s := resultText(raw)
	if s == "" {
		return 0
	}
	return strings.Count(s, "\n") + 1
}

func resultText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var parts []struct {
		Text string `json:"text"`
	}
	var texts []string
	if json.Unmarshal(raw, &parts) == nil {
		for _, p := range parts {
			if p.Text != "" {
				texts = append(texts, p.Text)
			}
		}
	}
	return strings.Join(texts, "\n")
}

func toolName(n string) string {
	if rest, ok := strings.CutPrefix(n, "mcp__"); ok {
		n = strings.Replace(rest, "__", ":", 1)
	}
	return clean(n)
}

// describe gives a call a short label and the files it names.
func describe(tool string, in map[string]any, cwd string) (label string, paths []string, explicit bool) {
	str := func(k string) string { s, _ := in[k].(string); return s }
	for _, k := range []string{"file_path", "notebook_path", "path"} {
		if f := str(k); f != "" {
			paths, explicit = []string{absPath(f, cwd)}, true
			label = filepath.Base(f)
			break
		}
	}
	switch tool {
	case "Bash":
		label = str("description")
		if label == "" {
			label = str("command")
		}
		paths = commandPaths(str("command"), cwd)
	case "Grep", "Glob":
		label = str("pattern")
	case "WebFetch":
		label = str("url")
		if u, err := url.Parse(label); err == nil && u.Host != "" {
			label = u.Host
		}
	case "WebSearch", "ToolSearch":
		label = str("query")
	case "Agent", "Task":
		label = str("description")
	}
	return clean(label), paths, explicit
}

// changesOf lists the files a call will change if it succeeds.
func changesOf(tool string, in map[string]any, cwd string) []change {
	key := "file_path"
	switch tool {
	case "Bash":
		cmd, _ := in["command"].(string)
		var out []change
		for _, p := range shellChanges(cmd, cwd) {
			out = append(out, change{path: p})
		}
		return out
	case "NotebookEdit":
		key = "notebook_path"
	case "Edit", "MultiEdit", "Write":
	default:
		return nil
	}
	if f, _ := in[key].(string); f != "" {
		return []change{{absPath(f, cwd), true}}
	}
	return nil
}

func absPath(p, cwd string) string {
	if !filepath.IsAbs(p) {
		p = filepath.Join(cwd, p)
	}
	return filepath.Clean(p)
}

var rePathToken = regexp.MustCompile(`[\p{L}\p{N}_./@+\-]+`)

// commandPaths lists things in a shell command that could be files. They are
// only used when they match a file that really is in the project.
func commandPaths(cmd, cwd string) []string {
	var out []string
	seen := map[string]bool{}
	for _, t := range rePathToken.FindAllString(cmd, 2000) {
		if !strings.ContainsAny(t, "./") || strings.Trim(t, "./") == "" {
			continue
		}
		if p := absPath(t, cwd); !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	return out
}

// clean makes log text safe to print in one-column cells: no control or escape
// characters, no wide or combining runes.
func clean(s string) string { return cleanLine(s, 120) }

// cleanText is clean for long text: it keeps line breaks and indentation.
func cleanText(s string) string {
	const maxLines = 1000
	lines := strings.Split(strings.TrimSpace(s), "\n")
	cut := len(lines) > maxLines
	if cut {
		lines = lines[:maxLines]
	}
	for i, l := range lines {
		l = strings.ReplaceAll(l, "\t", "  ")
		pad := min(len(l)-len(strings.TrimLeft(l, " ")), 16)
		lines[i] = strings.TrimRight(strings.Repeat(" ", pad)+cleanLine(l, 4000), " ")
	}
	if cut {
		lines = append(lines, "… (cut)")
	}
	return strings.Join(lines, "\n")
}

func cleanLine(s string, limit int) string {
	var b strings.Builder
	n, space := 0, false
	for _, r := range s {
		if n >= limit {
			break
		}
		switch {
		case r == ' ' || r == '\n' || r == '\t' || r == '\r':
			space = n > 0
			continue
		case r < 0x20 || (r >= 0x7f && r < 0xa0) || r == 0xad:
			continue
		case (r >= 0x300 && r < 0x370) || (r >= 0x483 && r <= 0x489):
			continue
		case r >= 0x530 && !(r >= 0x2010 && r <= 0x2027) && !(r >= 0x2190 && r <= 0x21ff):
			r = '·'
		}
		if space {
			b.WriteByte(' ')
			n++
			space = false
		}
		b.WriteRune(r)
		n++
	}
	return b.String()
}
