package main

import (
	"fmt"
	"slices"
	"sort"
	"time"
)

// project is the open sessions of one folder, together on one map.
type project struct {
	w     *World
	u     *UI
	on    []*feed           // the sessions that are followed
	feeds map[string]*feed  // also of those that ended, as they may go on
	seen  map[string]string // see feed.share
	fresh chan []reading    // those about to join, while their logs are read
}

// reading is what is new in a session's logs.
type reading struct {
	f   *feed
	evs []Event
	err error
}

// news is how old something may be that a session did before it was found here.
const news = 10 * time.Second

// openProject loads what the sessions of a folder did so far. cwd is that
// folder if the logs don't tell.
func openProject(o options, cwd string, list []Session, now time.Time) (*project, error) {
	p := &project{u: &UI{follow: true}, feeds: map[string]*feed{}, seen: map[string]string{}}
	var evs []Event
	err := p.add(p.read(list), func(r reading) { evs = append(evs, r.evs...) })
	if err != nil {
		return nil, err
	}
	for _, f := range p.on {
		if f.cwd() != "" {
			cwd = f.cwd()
			break
		}
	}
	p.w = newWorld(repoFor(o, cwd))
	p.u.post = &post{project: cwd}
	sortEvents(evs)
	for _, e := range evs {
		p.w.Apply(e, true)
	}
	p.w.RetireStale(now, staleAfter)
	for _, f := range p.on {
		p.forget(f.session.ID, now)
	}
	p.w.Settle()
	return p, nil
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
func (p *project) add(list []reading, then func(reading)) error {
	var failed error
	for _, r := range list {
		if r.err != nil {
			failed = r.err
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
	p.w.dropDeleted(was)
}

// follow brings the map in line with the sessions that are open now. New ones
// join, once their logs have been read in the background. Those that have ended
// leave, unless their history is on screen.
func (p *project) follow(open []Session) {
	if p.fresh != nil {
		return // one thing after the other
	}
	var join []Session
	stay := map[string]bool{}
	for _, f := range p.on {
		stay[f.session.ID] = false
	}
	for _, s := range open {
		if _, here := stay[s.ID]; !here {
			join = append(join, s)
		}
		stay[s.ID] = true
	}
	if len(join) > 0 {
		done := make(chan []reading, 1)
		p.fresh = done
		go func() { done <- p.read(join) }()
	}
	if a := p.u.selected(p.w); p.u.Open && a != nil {
		stay[a.main().Session] = true
	}
	for _, f := range slices.Clone(p.on) {
		if !stay[f.session.ID] {
			p.leave(f)
		}
	}
}

// join puts the sessions on the map that have been read by now.
func (p *project) join(now time.Time) error {
	select {
	case list := <-p.fresh:
		p.fresh = nil
		return p.add(list, func(r reading) {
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
	if p.w.sessions[id] != nil && !p.w.ended(id) {
		return false
	}
	p.on = slices.DeleteFunc(p.on, func(o *feed) bool { return o == f })
	return true
}

// poll reads what is new in the logs. One that can't be read any more is only a
// reason to stop if nothing else is there to show.
func (p *project) poll(now time.Time) error {
	if err := p.join(now); err != nil || p.fresh != nil { // that one shares p.seen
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
	p.u.post.check(p.w, now)
	return nil
}

func (p *project) status(now time.Time) Status {
	if len(p.on) == 0 {
		return Status{Mode: "WAITING", Extra: "start claude in this folder"}
	}
	st := Status{Mode: "LIVE"}
	if n := len(p.w.mains()); n > 1 {
		st.Extra = fmt.Sprintf("%d sessions", n)
	} else {
		id := p.w.Main.Session
		if id == "" { // it hasn't done anything yet
			id = p.on[0].session.ID
		}
		st.Extra = id[:min(8, len(id))]
	}
	if !p.w.First.IsZero() {
		st.Elapsed = now.Sub(p.w.First)
	}
	return st
}
