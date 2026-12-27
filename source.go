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
	"slices"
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

// roster tells which sessions are open. It goes by the list that Claude Code
// keeps of those that run: a small file for each, which is gone when it ends.
type roster struct {
	files map[string]entry     // what they said the last time
	on    map[string]bool      // sessions on the list whose process is there
	ended map[string]time.Time // when one was found to be off it
}

type entry struct {
	PID int    `json:"pid"`
	ID  string `json:"sessionId"`
}

// read brings the list up to date. It reports false if there is none, as with an
// older Claude Code.
func (r *roster) read(now time.Time) bool {
	dir := filepath.Join(filepath.Dir(projectsDir()), "sessions")
	_, missing := os.Stat(dir)
	files, on := map[string]entry{}, map[string]bool{}
	for _, f := range filesIn(dir, "*.json") {
		e := r.files[f] // as it was, if it is only half written right now
		var fresh entry
		if raw, err := os.ReadFile(f); err == nil && json.Unmarshal(raw, &fresh) == nil {
			e = fresh
		}
		if files[f] = e; e.PID > 1 && alive(e.PID) {
			on[e.ID] = true
		}
	}
	if r.ended == nil {
		r.ended = map[string]time.Time{}
	}
	for id := range r.on {
		if !on[id] {
			r.ended[id] = now
		}
	}
	r.files, r.on = files, on
	return missing == nil
}

// open lists the sessions in some project folders that are in use, newest first.
// One that isn't on the list is, as long as it writes. If it was on it before, it
// has ended, and makes room for others in its folder at once.
func (r *roster) open(now time.Time, dirs ...string) []Session {
	quiet := 2 * time.Minute
	if !r.read(now) {
		quiet = time.Hour
	}
	var out []Session
	over, busy := map[string]bool{}, map[string]bool{} // logs, and folders where one goes on
	for _, s := range sessionsIn(dirs...) {
		last, ended := s.Mod, r.ended[s.ID]
		silent := now.Sub(last) >= quiet || !last.After(ended)
		if !r.on[s.ID] && silent && now.Sub(last) < 24*time.Hour { // its agents may still be at work
			for _, f := range agentFiles(s.File) {
				if st, err := os.Stat(f); err == nil && st.ModTime().After(last) {
					last = st.ModTime()
				}
			}
		}
		switch {
		case r.on[s.ID] || now.Sub(last) < quiet && last.After(ended):
			busy[filepath.Dir(s.File)] = true
		case now.Sub(last) < quiet:
			over[s.File] = true
		default:
			continue
		}
		out = append(out, s)
	}
	return slices.DeleteFunc(out, func(s Session) bool { return over[s.File] && busy[filepath.Dir(s.File)] })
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
	seen    map[string]string
}

func newFeed(s Session) *feed {
	p := newParser("", agentMeta{})
	p.session = s.ID
	return &feed{
		session: s,
		main:    &tail{path: s.File, p: p},
		agents:  map[string]*tail{},
		waiting: map[string]time.Time{},
	}
}

// share makes the feeds that are given the same map skip what one of them has
// read before: a session that is split off starts with a copy of the other's log.
func (f *feed) share(seen map[string]string) {
	f.seen = seen
	f.main.p.seen = seen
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
			t.p.session, t.p.seen = f.session.ID, f.seen
			f.agents[path] = t
		}
		evs, err := t.read()
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		out = append(out, evs...)
	}
	for i := range out {
		out[i].Session = f.session.ID
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].T.Before(out[j].T) })
	return out, nil
}
