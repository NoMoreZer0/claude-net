package main

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"sort"
	"time"
)

// project is the open sessions of one folder, together on one map.
type project struct {
	o     options
	cwd   string // the folder
	w     *World
	u     *UI
	on    []*feed           // the sessions that are followed
	feeds map[string]*feed  // also of those that ended, as they may go on
	seen  map[string]string // see feed.share
	fresh chan []reading    // those about to join, while their logs are read
	next  chan loaded       // the map that comes after this one, while it is loaded
	stuck time.Time         // when there was a log that can't be read
}

// loaded is a project that was opened in the background.
type loaded struct {
	p   *project
	err error
}

// reading is what is new in a session's logs.
type reading struct {
	f   *feed
	evs []Event
	err error
}

var errUnasked = errors.New("waiting for its first prompt")

// news is how old something may be that a session did before it was found here.
const news = 10 * time.Second

// patience is how long to wait before trying logs again that can't be read.
const patience = 10 * time.Second

// openProject loads what the sessions of a folder did so far. cwd is that
// folder if the logs don't tell; without both there is nothing to load yet.
func openProject(o options, cwd string, list []Session, now time.Time) (*project, error) {
	p := &project{o: o, cwd: cwd, u: &UI{follow: true}, feeds: map[string]*feed{}, seen: map[string]string{}}
	var evs []Event
	err := p.add(p.read(list), now, func(r reading) { evs = append(evs, r.evs...) })
	if err != nil {
		return nil, err
	}
	for _, f := range p.on {
		if f.cwd() != "" {
			p.cwd = f.cwd()
			break
		}
	}
	if p.cwd == "" {
		return nil, errUnasked
	}
	p.w = newWorld(repoFor(o, p.cwd))
	sortEvents(evs)
	for _, e := range evs {
		p.w.Apply(e, true)
	}
	p.w.RetireStale(now, staleAfter)
	for _, f := range p.on {
		p.w.mainOf(f.session.ID, longAgo) // it may not have done anything yet
		p.forget(f.session.ID, now)
	}
	if len(p.on) > 0 { // otherwise there is nobody to write to
		p.u.post = &post{project: p.cwd}
	}
	p.w.Settle()
	return p, nil
}

// load opens a project in the background.
func load(o options, cwd string, list []Session, now time.Time) chan loaded {
	done := make(chan loaded, 1)
	go func() {
		p, err := openProject(o, cwd, list, now)
		done <- loaded{p, err}
	}()
	return done
}

func sortEvents(evs []Event) {
	sort.SliceStable(evs, func(i, j int) bool { return evs[i].T.Before(evs[j].T) })
}

// read reads the logs of some sessions, from where it left off if they were here
// before. A big one takes a second or more.
func (p *project) read(list []Session) []reading {
	var out []reading
	for _, s := range list {
		f := p.feeds[s.ID]
		if f == nil {
			f = newFeed(s)
			f.share(p.seen)
		}
		evs, err := f.poll()
		out = append(out, reading{f, evs, err})
	}
	return out
}

// add starts to follow the sessions that could be read. The others are only a
// reason to stop if there is nothing to show then.
func (p *project) add(list []reading, now time.Time, then func(reading)) error {
	var failed error
	for _, r := range list {
		if r.err != nil {
			failed, p.stuck = r.err, now
			continue
		}
		p.on, p.feeds[r.f.session.ID] = append(p.on, r.f), r.f
		then(r)
	}
	if len(p.on) > 0 {
		return nil
	}
	return failed
}

// forget leaves out the agents that were deleted when the session was last here.
func (p *project) forget(session string, now time.Time) {
	was, err := loadDeleted(session)
	if err != nil {
		p.w.say(now, p.w.Main, "can't tell which agents you deleted: "+err.Error(), true)
	}
	p.w.dropDeleted(session, was)
}

// onScreen is the session whose history is open.
func (p *project) onScreen() string {
	if a := p.u.selected(p.w); p.u.Open && a != nil {
		return a.Session
	}
	return ""
}

// follow brings the map in line with the sessions that are open now. New ones
// join, once their logs have been read in the background. Those that have ended
// leave, unless their history is on screen. If none would be left, the new ones
// get a map of their own, as if claude-net was started again.
func (p *project) follow(open []Session, now time.Time) {
	if p.fresh != nil || p.next != nil {
		return // one thing after the other
	}
	stay, here := map[string]bool{p.onScreen(): true}, map[string]bool{}
	for _, s := range open {
		stay[s.ID] = true
	}
	var ended []*feed
	for _, f := range p.on {
		here[f.session.ID] = true
		if !stay[f.session.ID] {
			ended = append(ended, f)
		}
	}
	hasty := now.Sub(p.stuck) < patience
	if len(open) > 0 && len(ended) == len(p.on) {
		if !hasty {
			p.next = load(p.o, p.cwd, open, now)
		}
		return
	}
	for _, f := range ended { // first, as one that joins may have a past in common
		p.leave(f)
	}
	var join []Session
	for _, s := range open {
		if !here[s.ID] {
			join = append(join, s)
		}
	}
	if len(join) > 0 && !hasty {
		done := make(chan []reading, 1)
		p.fresh = done
		go func() { done <- p.read(join) }()
	}
}

// join takes in what has been read by now: the next map, or sessions for this one.
func (p *project) join(now time.Time) error {
	select {
	case got := <-p.next:
		p.next = nil
		switch {
		case got.err == nil && p.onScreen() == "": // or else they join this one
			u := p.u
			u.Picked, u.Open, u.Writing, u.post = false, false, false, got.p.u.post
			u.cache.key, u.cache.lines = "", nil // it goes by addresses, which can be used again
			*p = *got.p
			p.u = u
		case len(p.on) == 0:
			return got.err
		case got.err != nil:
			p.stuck = now
		}
		return nil
	case list := <-p.fresh:
		p.fresh = nil
		return p.add(list, now, func(r reading) {
			old, id := 0, r.f.session.ID
			for old < len(r.evs) && now.Sub(r.evs[old].T) > news {
				old++
			}
			p.w.arrive(id, r.evs[:old])
			p.forget(id, now)
			for _, e := range r.evs[old:] {
				p.w.Apply(e, false)
			}
		})
	default:
		return nil
	}
}

// leave takes a session off the map. It reports false for the last one, which
// stays.
func (p *project) leave(f *feed) bool {
	id := f.session.ID
	if !p.w.ended(id) {
		return false
	}
	p.on = slices.DeleteFunc(p.on, func(o *feed) bool { return o == f })
	maps.DeleteFunc(p.seen, func(_, s string) bool { return s == id })
	if p.u.selected(p.w) == nil { // it was one of those that left
		p.u.Picked, p.u.Open, p.u.Writing = false, false, false
	}
	return true
}

// poll reads what is new in the logs. One that can't be read any more is only a
// reason to stop if nothing else is there to show.
func (p *project) poll(now time.Time) error {
	if err := p.join(now); err != nil || p.fresh != nil || p.next != nil { // p.read uses p.seen; and here it's all over
		return err
	}
	var evs []Event
	for _, f := range slices.Clone(p.on) {
		got, err := f.poll()
		if err != nil && !p.leave(f) {
			return err
		}
		evs = append(evs, got...)
	}
	sortEvents(evs)
	for _, e := range evs {
		p.w.Apply(e, false)
	}
	p.w.RetireStale(now, staleAfter)
	if p.u.post != nil {
		p.u.post.check(p.w, now)
	}
	return nil
}

func (p *project) status(now time.Time) Status {
	if len(p.on) == 0 {
		return Status{Mode: "WAITING", Extra: "start claude in this folder"}
	}
	st := Status{Mode: "LIVE", Elapsed: p.w.age(now)}
	if n := len(p.w.mains()); n > 1 {
		st.Extra = fmt.Sprintf("%d sessions", n)
	} else {
		id := p.w.Main.Session
		st.Extra = id[:min(8, len(id))]
	}
	return st
}
