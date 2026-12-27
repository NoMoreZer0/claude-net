// claude-net draws a running Claude Code session as a live network.
package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode"

	"golang.org/x/term"
)

const usage = `claude-net: watch Claude Code sessions as a network

  claude-net                     follow the open sessions of the current folder live
  claude-net all                 show every project that has an open session
  claude-net replay [session]    play a past session back
  claude-net list                list recent sessions
  claude-net frame [session]     print one still frame
  claude-net connect             let claude-net message agents in this folder
  claude-net disconnect          undo that
  claude-net send SESSION AGENT-ID|main MESSAGE
                                 message an agent without opening the view

Options (before the session id):
  -session ID    live: follow only this session
  -repo DIR      project to draw as the core (default: the session's folder)
  -speed N       replay speed (default 20)
  -idle N        replay: longest pause between events, seconds (default 0.8)
  -at F          frame: position in the session, 0 to 1 (default 1)
  -size WxH      frame: size in cells (default 160x50)

Keys and mouse
  up/down or j/k   pick an agent       click   pick (again to open)
  enter            open its history    wheel   scroll the history
  u/d, g/G         scroll it           esc     go back
  m                message the agent (live)
  x                delete the agent from the network, once it has finished
  X                delete all unused agents
  l                show or hide the agent list
  space            pause               q       quit
  + and -          replay speed        r       restart the replay

With claude-net all: arrows pick a project, enter or a click flies in, esc flies
back out.
`

const (
	fps        = 20
	staleAfter = 10 * time.Minute // an agent silent for this long was cut off
)

type options struct {
	session, repo, size string
	speed, idle, at     float64
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "claude-net:", printable(err.Error()))
		os.Exit(1)
	}
}

func run(args []string) error {
	cmd := "live"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		cmd, args = args[0], args[1:]
	}
	switch cmd {
	case "hook":
		if len(args) > 0 && args[0] == "wait" {
			os.Exit(hookWait(os.Stdin, os.Stderr))
		}
		hook(os.Stdin, os.Stdout)
		return nil
	case "send":
		return send(args)
	case "connect", "disconnect":
		dir, err := os.Getwd()
		if err != nil {
			return err
		}
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		// Started through a link, the hook should still name the real file.
		if real, err := filepath.EvalSymlinks(exe); err == nil {
			exe = real
		}
		var msg string
		if cmd == "connect" {
			msg, err = connect(dir, exe)
		} else {
			msg, err = disconnect(dir)
		}
		if err == nil {
			fmt.Println(printable(msg))
		}
		return err
	}
	var o options
	fl := flag.NewFlagSet("claude-net", flag.ContinueOnError)
	fl.Usage = func() { fmt.Print(usage) }
	fl.StringVar(&o.session, "session", "", "")
	fl.StringVar(&o.repo, "repo", "", "")
	fl.StringVar(&o.size, "size", "160x50", "")
	fl.Float64Var(&o.speed, "speed", 20, "")
	fl.Float64Var(&o.idle, "idle", 0.8, "")
	fl.Float64Var(&o.at, "at", 1, "")
	if err := fl.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fl.NArg() > 1 {
		return fmt.Errorf("unexpected argument %q (options go before the session id)", fl.Arg(1))
	}
	if fl.NArg() == 1 {
		o.session = fl.Arg(0)
	}
	if o.speed <= 0 || o.idle < 0 || !(o.at >= 0 && o.at <= 1) {
		return errors.New("-speed must be above 0, -idle at least 0, -at between 0 and 1")
	}
	switch cmd {
	case "live":
		return live(o)
	case "all":
		return all(o)
	case "replay":
		return replay(o)
	case "frame":
		return frame(o)
	case "list":
		return list()
	case "help":
		fmt.Print(usage)
		return nil
	}
	return fmt.Errorf("unknown command %q (try: claude-net help)", cmd)
}

// printable makes text safe to write to a terminal: file and folder names can
// hold escape codes and invisible characters.
func printable(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsPrint(r) {
			return r
		}
		return '?'
	}, s)
}

func list() error {
	ss := allSessions()
	if len(ss) == 0 {
		return fmt.Errorf("no sessions in %s", projectsDir())
	}
	fmt.Printf("%-10s %-17s %6s  %s\n", "SESSION", "LAST ACTIVE", "AGENTS", "PROJECT")
	for _, s := range ss[:min(20, len(ss))] {
		fmt.Printf("%-10s %-17s %6d  %s\n", printable(s.ID[:min(8, len(s.ID))]), s.Mod.Format("2006-01-02 15:04"),
			len(agentFiles(s.File)), printable(filepath.Base(filepath.Dir(s.File))))
	}
	return nil
}

// pick chooses the session to show when none was named.
func pick(o options) (Session, bool, error) {
	if o.session != "" {
		s, err := findSession(o.session)
		return s, err == nil, err
	}
	cwd, err := os.Getwd()
	if err != nil {
		return Session{}, false, err
	}
	if ss := sessionsIn(projectDirFor(cwd)); len(ss) > 0 {
		return ss[0], true, nil
	}
	return Session{}, false, nil
}

// repoFor loads the files to draw as the core for a session of some folder.
func repoFor(o options, cwd string) *Repo {
	root := o.repo
	if root == "" {
		root = cwd
	}
	if root == "" {
		root, _ = os.Getwd()
	}
	if abs, err := filepath.Abs(root); err == nil {
		root = abs
	}
	return loadRepo(root)
}

// player releases recorded events on a sped-up clock that skips idle time.
type player struct {
	events      []Event
	next        int
	wait        float64
	speed, idle float64
}

func (p *player) advance(w *World, dt float64) {
	p.wait += dt
	for p.next < len(p.events) {
		gap := 0.0
		if p.next > 0 {
			gap = p.events[p.next].T.Sub(p.events[p.next-1].T).Seconds() / p.speed
			gap = max(0, min(gap, p.idle))
		}
		if p.wait < gap {
			return
		}
		p.wait -= gap
		w.Apply(p.events[p.next], false)
		p.next++
	}
	p.wait = 0
}

func loadReplay(o options) (*feed, []Event, error) {
	s, ok, err := pick(o)
	if err != nil {
		return nil, nil, err
	}
	if !ok {
		return nil, nil, errors.New("no session for this folder; name one from: claude-net list")
	}
	f := newFeed(s)
	evs, err := f.poll()
	evs = slices.DeleteFunc(evs, func(e Event) bool { return e.Kind == EvTitle }) // for one session its id is enough
	if err == nil && len(evs) == 0 {
		err = errors.New("that session has no activity to show")
	}
	return f, evs, err
}

func replay(o options) error {
	fmt.Fprintln(os.Stderr, "loading session…")
	f, evs, err := loadReplay(o)
	if err != nil {
		return err
	}
	p := &player{events: evs, speed: o.speed, idle: o.idle}
	w := newWorld(repoFor(o, f.cwd()))
	return loop(&solo{u: &UI{follow: true}, next: func(key string, dt float64) (*World, Status, error) {
		switch key {
		case "+", "=":
			p.speed = min(p.speed*1.5, 5000)
		case "-", "_":
			p.speed = max(p.speed/1.5, 0.5)
		case "r":
			p.next, p.wait = 0, 0
			w = newWorld(repoFor(o, f.cwd()))
		}
		if dt > 0 {
			p.advance(w, dt)
		}
		extra := fmt.Sprintf("%.3gx  %d%%", p.speed, p.next*100/len(evs))
		if p.next == len(evs) {
			extra = "end · r to replay"
		}
		return w, Status{"REPLAY", w.age(w.Last), extra}, nil
	}})
}

func live(o options) error {
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}
	dir, now := projectDirFor(cwd), time.Now()
	var r roster
	list := r.open(now, dir)
	if o.session != "" || len(list) == 0 {
		s, ok, err := pick(o)
		if err != nil {
			return err
		}
		if ok {
			list = []Session{s}
		}
	}
	p, err := openProject(o, cwd, list, now)
	if err != nil {
		return err
	}
	return loop(&solo{u: p.u, next: watch(p, &r, dir)})
}

// watch keeps the map of a folder up to date, except while paused.
func watch(p *project, r *roster, dir string) func(key string, dt float64) (*World, Status, error) {
	var lastPoll, lastScan time.Time
	return func(_ string, dt float64) (*World, Status, error) {
		now := time.Now()
		if dt > 0 && p.o.session == "" && now.Sub(lastScan) > time.Second {
			lastScan = now
			p.follow(r.open(now, dir), now)
		}
		if dt > 0 && now.Sub(lastPoll) > 200*time.Millisecond {
			lastPoll = now
			if err := p.poll(now); err != nil {
				return p.w, Status{}, err
			}
		}
		return p.w, p.status(now), nil
	}
}

func frame(o options) error {
	var cw, ch int
	if n, err := fmt.Sscanf(o.size, "%dx%d", &cw, &ch); n != 2 || err != nil || cw < 10 || ch < 5 || cw > 1000 || ch > 500 {
		return fmt.Errorf("bad -size %q, want something like 160x50", o.size)
	}
	f, evs, err := loadReplay(o)
	if err != nil {
		return err
	}
	w := newWorld(repoFor(o, f.cwd()))
	c := newCanvas(cw, ch)
	end := max(1, int(o.at*float64(len(evs))))
	st := func() Status {
		return Status{"REPLAY", w.age(w.Last), fmt.Sprintf("%d%%", end*100/len(evs))}
	}
	u := &UI{List: -1}
	draw(c, w, st(), u) // sets the aspect ratio used for placement
	warm := max(0, end-60)
	for _, e := range evs[:warm] {
		w.Apply(e, true)
	}
	w.Settle()
	p := &player{events: evs[warm:end], speed: o.speed, idle: o.idle}
	for p.next < len(p.events) {
		p.advance(w, 1.0/fps)
		w.Step(1.0 / fps)
	}
	draw(c, w, st(), u)
	fmt.Print(c.flush(), "\n")
	return nil
}

// scene is what the terminal shows: one project, or all of them.
type scene interface {
	handle(in input, width int) bool // reports whether it was used
	typing() bool                    // keys are text now, and no commands
	tick(key string, dt, real float64) error
	draw(c *Canvas, paused bool)
}

// solo shows one world. next brings it up to date.
type solo struct {
	u    *UI
	w    *World
	st   Status
	next func(key string, dt float64) (*World, Status, error)
}

func (s *solo) handle(in input, width int) bool { return s.u.handle(in, s.w, width) }

func (s *solo) typing() bool { return s.u.Writing || s.u.pasting }

func (s *solo) tick(key string, dt, real float64) (err error) {
	if s.w, s.st, err = s.next(key, dt); err == nil {
		s.w.Step(dt)
		s.u.advance(s.w, real)
	}
	return err
}

func (s *solo) draw(c *Canvas, paused bool) {
	st := s.st
	if paused {
		st.Extra += "  PAUSED"
	}
	draw(c, s.w, st, s.u)
}

// loop owns the terminal: it lets a scene move on every frame and draws it. dt is
// 0 while paused.
func loop(s scene) error {
	in, out := int(os.Stdin.Fd()), int(os.Stdout.Fd())
	if !term.IsTerminal(in) || !term.IsTerminal(out) {
		return errors.New("needs an interactive terminal (for a still image use: claude-net frame)")
	}
	old, err := term.MakeRaw(in)
	if err != nil {
		return err
	}
	defer term.Restore(in, old)
	os.Stdout.WriteString("\x1b[?1049h\x1b[?25l\x1b[?1000h\x1b[?1006h\x1b[?2004h\x1b[>1u")
	defer os.Stdout.WriteString("\x1b[<u\x1b[?2004l\x1b[?1006l\x1b[?1000l\x1b[0m\x1b[?25h\x1b[?1049l")

	keys := make(chan input, 64)
	go func() {
		b := make([]byte, 1024)
		var rest []byte
		for {
			n, err := os.Stdin.Read(b)
			if err != nil || n == 0 {
				close(keys)
				return
			}
			var ins []input
			ins, rest = decode(append(rest, b[:n]...))
			for _, in := range ins {
				keys <- in
			}
		}
	}()
	quit := make(chan os.Signal, 1)
	signal.Notify(quit, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)

	var c *Canvas
	paused := false
	last := time.Now()
	t := time.NewTicker(time.Second / fps)
	defer t.Stop()
	for {
		key := ""
		select {
		case <-quit:
			return nil
		case k, ok := <-keys:
			if !ok || k.key == "\x03" || k.key == "q" && !s.typing() {
				return nil
			}
			if c == nil {
				continue
			}
			if k.key == " " && !s.typing() {
				paused = !paused
			} else if !s.handle(k, c.W) {
				key = k.key
			}
		case <-t.C:
		}
		cw, ch, err := term.GetSize(out)
		if err != nil {
			return err
		}
		if cw < 1 || ch < 1 {
			continue
		}
		if c == nil || c.W != cw || c.H != ch {
			c = newCanvas(cw, ch)
		}
		now := time.Now()
		dt := min(now.Sub(last).Seconds(), 0.2)
		last = now
		real := dt
		if paused {
			dt = 0
		}
		if err := s.tick(key, dt, real); err != nil {
			return err
		}
		s.draw(c, paused)
		if _, err := os.Stdout.WriteString(c.flush()); err != nil {
			return err
		}
	}
}

// send queues a message from the command line.
func send(args []string) error {
	if len(args) < 3 {
		return errors.New("usage: claude-net send SESSION AGENT-ID|main MESSAGE")
	}
	s, err := findSession(args[0])
	if err != nil {
		return err
	}
	if _, err := postMail(s.ID, args[1], mail{Text: strings.Join(args[2:], " "), Sent: time.Now()}); err != nil {
		return err
	}
	fmt.Println("queued: delivered after the agent's current step")
	return nil
}
