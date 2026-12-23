package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"syscall"
	"time"
)

// Messages to agents travel through a folder: claude-net writes one file per
// message, and `claude-net hook`, which Claude Code runs around tool calls,
// hands it to the agent it is addressed to.

// mailMarker starts every delivered message; the log parser looks for it.
const mailMarker = "The user typed this message to you in claude-net"

const mainBox = "main" // mailbox of the main session

type mail struct {
	Text string    `json:"text"`
	Sent time.Time `json:"sent"`
	// For names a finished agent the main session is asked to pass this on to.
	For string `json:"for,omitempty"`
}

var reID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

func mailDir(session, box string) (string, error) {
	if !reID.MatchString(session) || !reID.MatchString(box) {
		return "", errors.New("bad session or agent id")
	}
	base := os.Getenv("CLAUDE_NET_HOME")
	if base == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		base = filepath.Join(home, ".claude-net")
	}
	return filepath.Join(base, "mail", session, box), nil
}

// ownFolders fails if someone else could put files in a mailbox: agents take
// what they find there as the user's words.
func ownFolders(box string) error {
	for i, dir := 0, box; i < 4; i, dir = i+1, filepath.Dir(dir) { // box, session, mail, .claude-net
		st, err := os.Stat(dir)
		if errors.Is(err, os.ErrNotExist) {
			continue
		} else if err != nil {
			return err
		}
		if sys, ok := st.Sys().(*syscall.Stat_t); ok && int(sys.Uid) != os.Getuid() || st.Mode().Perm()&0o022 != 0 {
			return fmt.Errorf("other users can write to %s; fix it with: chmod 700", dir)
		}
	}
	return nil
}

// postMail queues a message and returns its path; the file disappears from
// there once a hook has picked it up.
func postMail(session, box string, m mail) (string, error) {
	dir, err := mailDir(session, box)
	if err != nil {
		return "", err
	}
	if m.For != "" && !reID.MatchString(m.For) {
		return "", errors.New("bad agent id")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	if err := ownFolders(dir); err != nil {
		return "", err
	}
	raw, err := json.Marshal(m)
	if err != nil {
		return "", err
	}
	path := filepath.Join(dir, fmt.Sprintf("%020d.json", m.Sent.UnixNano()))
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return "", err
	}
	return path, os.Rename(tmp, path)
}

// takeMail removes and returns waiting messages. Renaming first means that
// hooks of parallel tool calls can't both deliver the same one.
func takeMail(session, box string) []mail {
	dir, err := mailDir(session, box)
	if err != nil {
		return nil
	}
	if ownFolders(dir) != nil {
		return nil
	}
	files := filesIn(dir, "*.json")
	sort.Strings(files)
	var out []mail
	for _, f := range files {
		mine := fmt.Sprintf("%s.%d.taken", f, os.Getpid())
		if os.Rename(f, mine) != nil {
			continue
		}
		raw, err := os.ReadFile(mine)
		os.Remove(mine)
		var m mail
		if err == nil && json.Unmarshal(raw, &m) == nil {
			out = append(out, m)
		}
	}
	return out
}

func mailText(ms []mail) string {
	var b strings.Builder
	for i, m := range ms {
		if i > 0 {
			b.WriteString("\n\n")
		}
		if m.For != "" {
			fmt.Fprintf(&b, "The user typed this in claude-net for your subagent %s, which has finished. Pass it on to that agent with SendMessage:\n%s", m.For, m.Text)
		} else {
			fmt.Fprintf(&b, "%s, their agent monitor. Reply in a sentence or two of plain text before your next step; they will see it there. Their message:\n%s", mailMarker, m.Text)
		}
	}
	return b.String()
}

// hook answers a Claude Code hook call. It must never get in the way of the
// session, so anything unexpected is a silent success.
func hook(in io.Reader, out io.Writer) {
	var h struct {
		Session string `json:"session_id"`
		Agent   string `json:"agent_id"`
		Event   string `json:"hook_event_name"`
		Tool    string `json:"tool_name"`
	}
	if json.NewDecoder(in).Decode(&h) != nil {
		return
	}
	box := h.Agent
	switch h.Event {
	case "PostToolUse", "PostToolUseFailure":
		if h.Tool == "SubagentHandback" {
			return // it is about to stop: SubagentStop delivers this and keeps it going
		}
		if box == "" {
			box = mainBox
		}
	case "Stop":
		box = mainBox
	case "SubagentStop":
		if box == "" {
			return
		}
	default:
		return
	}
	ms := takeMail(h.Session, box)
	if len(ms) == 0 {
		return
	}
	var reply any
	if strings.HasSuffix(h.Event, "Stop") {
		reply = map[string]any{"decision": "block", "reason": mailText(ms)}
	} else {
		reply = map[string]any{"hookSpecificOutput": map[string]any{
			"hookEventName": h.Event, "additionalContext": mailText(ms)}}
	}
	json.NewEncoder(out).Encode(reply)
}
