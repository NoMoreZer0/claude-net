package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

type Session struct {
	File   string // <id>.jsonl
	ID     string
	Mod    time.Time
	Agents int
}

func projectsDir() string {
	base := os.Getenv("CLAUDE_CONFIG_DIR")
	if base == "" {
		home, _ := os.UserHomeDir()
		base = filepath.Join(home, ".claude")
	}
	return filepath.Join(base, "projects")
}

var reNonAlnum = regexp.MustCompile(`[^A-Za-z0-9]`)

func projectDirFor(cwd string) string {
	return filepath.Join(projectsDir(), reNonAlnum.ReplaceAllString(cwd, "-"))
}

func agentFiles(sessionFile string) []string {
	dir := filepath.Join(strings.TrimSuffix(sessionFile, ".jsonl"), "subagents")
	out := filesIn(dir, "agent-*.jsonl")
	for _, run := range filesIn(filepath.Join(dir, "workflows"), "*") {
		out = append(out, filesIn(run, "agent-*.jsonl")...)
	}
	return out
}

// filesIn lists the entries of dir whose name matches. Unlike filepath.Glob it
// allows [ and * in the path of dir itself.
func filesIn(dir, pattern string) []string {
	entries, _ := os.ReadDir(dir)
	var out []string
	for _, e := range entries {
		if ok, _ := filepath.Match(pattern, e.Name()); ok {
			out = append(out, filepath.Join(dir, e.Name()))
		}
	}
	return out
}

func allSessions() []Session { return sessionsIn(filesIn(projectsDir(), "*")...) }

// sessionsIn lists the sessions in some project folders, newest first.
func sessionsIn(dirs ...string) []Session {
	var files []string
	for _, dir := range dirs {
		files = append(files, filesIn(dir, "*.jsonl")...)
	}
	var out []Session
	for _, f := range files {
		if st, err := os.Stat(f); err == nil && st.Size() > 0 {
			out = append(out, Session{File: f, ID: strings.TrimSuffix(filepath.Base(f), ".jsonl"), Mod: st.ModTime()})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Mod.After(out[j].Mod) })
	return out
}

// findSession resolves a path, an id or an id prefix.
func findSession(q string) (Session, error) {
	if strings.HasSuffix(q, ".jsonl") {
		if _, err := os.Stat(q); err != nil {
			return Session{}, err
		}
		return Session{File: q, ID: strings.TrimSuffix(filepath.Base(q), ".jsonl")}, nil
	}
	var hits []Session
	for _, s := range allSessions() {
		if strings.HasPrefix(s.ID, q) {
			hits = append(hits, s)
		}
	}
	switch len(hits) {
	case 0:
		return Session{}, fmt.Errorf("no session matches %q (try: claude-net list)", q)
	case 1:
		return hits[0], nil
	}
	return Session{}, fmt.Errorf("%q matches %d sessions, use more of the id", q, len(hits))
}

const maxLine = 64 << 20 // bytes of an unfinished line to hold on to

// tail reads the complete lines appended to a file since the last read.
type tail struct {
	path string
	off  int64
	rest []byte
	p    *parser
}

func (t *tail) read() ([]Event, error) {
	f, err := os.Open(t.path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if st, err := f.Stat(); err != nil || st.Size() <= t.off {
		return nil, err
	}
	if _, err := f.Seek(t.off, io.SeekStart); err != nil {
		return nil, err
	}
	data, err := io.ReadAll(f)
	if err != nil {
		return nil, err
	}
	t.off += int64(len(data))
	buf := append(t.rest, data...)
	var out []Event
	for {
		i := bytes.IndexByte(buf, '\n')
		if i < 0 {
			break
		}
		out = append(out, t.p.parse(buf[:i])...)
		buf = buf[i+1:]
	}
	if len(buf) > maxLine { // give up on it; what follows it won't parse either
		buf = nil
	}
	t.rest = append([]byte(nil), buf...)
	return out, nil
}

// feed follows one session: its main log plus one log per subagent.
type feed struct {
	session Session
	main    *tail
	agents  map[string]*tail
	waiting map[string]time.Time // agent logs whose metadata isn't written yet
}

func newFeed(s Session) *feed {
	return &feed{
		session: s,
		main:    &tail{path: s.File, p: newParser("", agentMeta{})},
		agents:  map[string]*tail{},
		waiting: map[string]time.Time{},
	}
}

// cwd is the folder the session was started in.
func (f *feed) cwd() string { return f.main.p.home }

// poll returns everything new, in time order.
func (f *feed) poll() ([]Event, error) {
	out, err := f.main.read()
	if err != nil {
		return nil, err
	}
	for _, path := range agentFiles(f.session.File) {
		t := f.agents[path]
		if t == nil {
			var m agentMeta
			raw, err := os.ReadFile(strings.TrimSuffix(path, ".jsonl") + ".meta.json")
			if err != nil || json.Unmarshal(raw, &m) != nil {
				first, seen := f.waiting[path]
				if !seen {
					f.waiting[path] = time.Now()
					first = time.Now()
				}
				st, err := os.Stat(path)
				old := err == nil && time.Since(st.ModTime()) > 5*time.Second
				if !old && time.Since(first) < 2*time.Second {
					continue
				}
			}
			if m.AgentType == "" {
				m.AgentType = "agent"
			}
			id := strings.TrimSuffix(strings.TrimPrefix(filepath.Base(path), "agent-"), ".jsonl")
			t = &tail{path: path, p: newParser(id, m)}
			f.agents[path] = t
		}
		evs, err := t.read()
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		out = append(out, evs...)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].T.Before(out[j].T) })
	return out, nil
}
