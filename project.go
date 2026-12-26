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
}

// news is how old something may be that a session did before it was found here.
const news = 10 * time.Second

// openProject loads what the sessions of a folder did so far. cwd is that
// folder if the logs don't tell.
func openProject(o options, cwd string, list []Session, now time.Time) (*project, error) {
	p := &project{u: &UI{follow: true}, feeds: map[string]*feed{}, seen: map[string]string{}}
	var evs []Event
	var failed error
	for _, s := range list {
		got, err := p.read(s)
		if err != nil {
			failed = err
		}
		evs = append(evs, got...)
	}
	if failed != nil && len(p.on) == 0 {
		return nil, failed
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

// read starts to follow a session, or goes on where it left off.
func (p *project) read(s Session) ([]Event, error) {
	f := p.feeds[s.ID]
	if f == nil {
		f = newFeed(s)
		f.share(p.seen)
	}
	evs, err := f.poll()
	if err == nil {
		p.on, p.feeds[s.ID] = append(p.on, f), f
	}
	return evs, err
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
// join. Those that have ended leave, unless their history is on screen.
func (p *project) follow(open []Session, now time.Time) error {
	stay := map[string]bool{}
	for _, f := range p.on {
		stay[f.session.ID] = false
	}
	for _, s := range open {
		if _, here := stay[s.ID]; !here {
			if err := p.join(s, now); err != nil && len(p.on) == 0 {
				return err
			}
		}
		stay[s.ID] = true
	}
	if a := p.u.selected(p.w); p.u.Open && a != nil {
		stay[a.main().Session] = true
	}
	for _, f := range slices.Clone(p.on) {
		if !stay[f.session.ID] {
			p.leave(f)
		}
	}
	return nil
}

func (p *project) join(s Session, now time.Time) error {
	evs, err := p.read(s)
	if err != nil {
		return err
	}
	old := 0
	for old < len(evs) && now.Sub(evs[old].T) > news {
		old++
	}
	p.w.arrive(s.ID, evs[:old])
	p.forget(s.ID, now)
	for _, e := range evs[old:] {
		p.w.Apply(e, false)
	}
	return nil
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
