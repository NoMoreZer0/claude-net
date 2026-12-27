package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// outgoing is a message no hook has picked up yet.
type outgoing struct {
	agent *Agent
	box   string
	path  string
	m     mail
	ended time.Time // when we noticed that the agent finished first
}

// post is the sending half of live mode: it queues messages for the session on
// screen and watches for their delivery.
type post struct {
	session string
	project string
	pending []outgoing
}

// of is the session an agent belongs to.
func (p *post) of(a *Agent) string {
	if a.Session != "" {
		return a.Session
	}
	return p.session
}

func (p *post) send(w *World, a *Agent, text string) error {
	if !connected(p.project) {
		return errors.New("not connected: run claude-net connect in " + p.project)
	}
	o := outgoing{agent: a, box: a.ID, m: mail{Text: text, Sent: time.Now()}}
	switch {
	case a.Parent == nil:
		o.box = mainBox
	case a.State != Working:
		o.box, o.m.For = mainBox, a.ID
	}
	var err error
	if o.path, err = postMail(p.of(a), o.box, o.m); err == nil {
		p.pending = append(p.pending, o)
	}
	return err
}

func (p *post) waiting(a *Agent) int {
	n := 0
	for _, o := range p.pending {
		if o.agent == a {
			n++
		}
	}
	return n
}

// check looks for messages that were picked up, and sends those an agent
// finished without reading through the main session instead.
func (p *post) check(w *World, now time.Time) {
	var left []outgoing
	for _, o := range p.pending {
		if _, err := os.Lstat(o.path); errors.Is(err, os.ErrNotExist) {
			w.delivered(o.agent, o.m.For != "", now)
			continue
		}
		if o.box != mainBox && o.agent.State != Working {
			if o.ended.IsZero() {
				o.ended = now
			} else if now.Sub(o.ended) > 5*time.Second && os.Rename(o.path, o.path+".moved") == nil {
				os.Remove(o.path + ".moved")
				o.m.For, o.box = o.agent.ID, mainBox
				path, err := postMail(p.of(o.agent), o.box, o.m)
				if err != nil {
					w.say(now, o.agent, "message lost: "+err.Error(), true)
					continue
				}
				o.path = path
			}
		}
		left = append(left, o)
	}
	p.pending = left
}

func (w *World) delivered(a *Agent, viaMain bool, now time.Time) {
	if viaMain {
		a.main().Flash = w.Now
		w.say(now, a, "your message reached claude, who will pass it on", false)
		return
	}
	w.say(now, a, "your message was delivered", false)
	a.Flash = w.Now
	if a.Parent != nil && !a.leaving && !a.gone {
		for i := 0; i < 5; i++ {
			w.pulses = append(w.pulses, pulse{agent: a, file: -1, start: w.Now + float64(i)*0.05, dur: 0.5, inbound: true})
		}
		a.Flash += 0.5
	}
}

// ---- connecting a project: installing the hook in its settings ----

var hookEvents = []string{"PostToolUse", "PostToolUseFailure", "SubagentStop", "Stop"}

// isOurs reports whether a single hook command is one that addOurs wrote.
func isOurs(cmd any) bool {
	m, _ := cmd.(map[string]any)
	s, _ := m["command"].(string)
	return strings.HasSuffix(s, "/claude-net' hook") || strings.HasSuffix(s, "/claude-net' hook wait")
}

func hasOurs(s map[string]any) bool {
	hooks, _ := s["hooks"].(map[string]any)
	for _, v := range hooks {
		list, _ := v.([]any)
		for _, entry := range list {
			m, _ := entry.(map[string]any)
			cmds, _ := m["hooks"].([]any)
			if slices.ContainsFunc(cmds, isOurs) {
				return true
			}
		}
	}
	return false
}

func settingsFiles(project string) []string {
	return []string{
		filepath.Join(project, ".claude", "settings.local.json"),
		filepath.Join(project, ".claude", "settings.json"),
		filepath.Join(filepath.Dir(projectsDir()), "settings.json"),
	}
}

func readSettings(path string) (map[string]any, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	s := map[string]any{}
	if err := d.Decode(&s); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if s == nil { // the file says null
		s = map[string]any{}
	}
	return s, nil
}

func connected(project string) bool {
	for _, f := range settingsFiles(project) {
		if s, err := readSettings(f); err == nil && hasOurs(s) {
			return true
		}
	}
	return false
}

// writeSettings replaces a settings file in one step. A project may come from a
// stranger, so nothing in it may send the write to a place outside of it.
func writeSettings(root, path string, s map[string]any) error {
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	e.SetIndent("", "  ")
	if err := e.Encode(s); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	dir, err := filepath.EvalSymlinks(filepath.Dir(path))
	if err != nil {
		return err
	}
	real := filepath.Join(dir, filepath.Base(path))
	mode := os.FileMode(0o644)
	if st, err := os.Lstat(real); err == nil {
		if st.Mode()&os.ModeSymlink != 0 {
			if real, err = filepath.EvalSymlinks(real); err != nil {
				return err
			}
			if st, err = os.Stat(real); err != nil {
				return err
			}
		}
		mode = st.Mode().Perm()
	}
	if root, err = filepath.EvalSymlinks(root); err != nil {
		return err
	}
	if rel, err := filepath.Rel(root, real); err != nil || rel == ".." || strings.HasPrefix(rel, "../") {
		return fmt.Errorf("%s is a link to %s, outside this folder; not changing it", path, real)
	}
	tmp, err := os.CreateTemp(filepath.Dir(real), ".claude-net-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // does nothing once it has been renamed
	_, err = tmp.Write(b.Bytes())
	err = errors.Join(err, tmp.Chmod(mode), tmp.Close())
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), real)
}

// addOurs puts our entries next to whatever hooks are there.
func addOurs(s map[string]any, exe string) error {
	hooks, ok := s["hooks"].(map[string]any)
	if !ok {
		if s["hooks"] != nil {
			return errors.New("hooks has an unexpected form")
		}
		hooks = map[string]any{}
	}
	for _, e := range hookEvents {
		list, ok := hooks[e].([]any)
		if !ok && hooks[e] != nil {
			return fmt.Errorf("hooks.%s has an unexpected form", e)
		}
		cmds := []any{map[string]any{"type": "command", "command": "'" + exe + "' hook", "timeout": 5}}
		if e == "Stop" {
			cmds = append(cmds, map[string]any{"type": "command", "command": "'" + exe + "' hook wait",
				"asyncRewake": true, "timeout": 7 * 24 * 3600})
		}
		hooks[e] = append(list, map[string]any{"hooks": cmds})
	}
	s["hooks"] = hooks
	return nil
}

// dropOurs removes only commands that addOurs added.
func dropOurs(s map[string]any) {
	hooks, _ := s["hooks"].(map[string]any)
	for e, v := range hooks {
		list, _ := v.([]any)
		var keep []any
		found := false
		for _, entry := range list {
			m, _ := entry.(map[string]any)
			cmds, _ := m["hooks"].([]any)
			if !slices.ContainsFunc(cmds, isOurs) {
				keep = append(keep, entry)
				continue
			}
			found = true
			if rest := slices.DeleteFunc(slices.Clone(cmds), isOurs); len(rest) > 0 {
				m["hooks"] = rest
				keep = append(keep, m)
			}
		}
		if !found {
			continue
		}
		if len(keep) == 0 {
			delete(hooks, e)
		} else {
			hooks[e] = keep
		}
	}
	if hooks != nil && len(hooks) == 0 {
		delete(s, "hooks")
	}
}

// connect adds the hook to the project's personal settings. The hook names a
// path on this computer, so it is moved out of settings shared with others.
func connect(project, exe string) (string, error) {
	if filepath.Base(exe) != "claude-net" || strings.Contains(exe, "'") {
		return "", fmt.Errorf("can't use %s as a hook; build it with: go build -o claude-net", exe)
	}
	files := settingsFiles(project)
	if s, err := readSettings(files[2]); err == nil && hasOurs(s) {
		return "already connected for all projects in " + files[2], nil
	}
	s, err := readSettings(files[0])
	if errors.Is(err, os.ErrNotExist) {
		s = map[string]any{}
	} else if err != nil {
		return "", err
	}
	before, _ := json.Marshal(s)
	dropOurs(s)
	if err := addOurs(s, exe); err != nil {
		return "", fmt.Errorf("%s: %w", files[0], err)
	}
	msg := "already connected in " + files[0]
	if after, _ := json.Marshal(s); !bytes.Equal(before, after) {
		if err := writeSettings(project, files[0], s); err != nil {
			return "", err
		}
		msg = "connected: hook set in " + files[0]
	}
	if shared, err := readSettings(files[1]); err == nil && hasOurs(shared) {
		dropOurs(shared)
		if err := writeSettings(project, files[1], shared); err != nil {
			return "", err
		}
		msg += ", and removed from " + files[1]
	}
	return msg, nil
}

func disconnect(project string) (string, error) {
	var done []string
	for _, path := range settingsFiles(project)[:2] {
		s, err := readSettings(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		} else if err != nil {
			return "", err
		}
		if !hasOurs(s) {
			continue
		}
		dropOurs(s)
		if err := writeSettings(project, path, s); err != nil {
			return "", err
		}
		done = append(done, path)
	}
	if done == nil {
		return "was not connected", nil
	}
	return "disconnected: removed the hook from " + strings.Join(done, ", "), nil
}
