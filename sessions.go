package main

import (
	"math"
	"slices"
	"time"
)

// A project can have several sessions, each with a main hub. The first one is
// World.Main. The others are in World.Agents next to the agents, but nothing
// launched them, so they have no parent.

// pale are the colours of the main hubs after the first. What a session touches
// takes on its colour, so they have to differ. The first one's comes last, for
// when that has left.
var pale = []RGB{
	{150, 222, 245}, {250, 178, 216}, {168, 236, 178}, {200, 178, 255}, {150, 190, 255}, {240, 214, 190}, mainColor,
}

func newMain(id string, col RGB) *Agent {
	return &Agent{ID: id, Type: "claude", Color: col, Born: longAgo, Flash: longAgo, LabelAt: longAgo, wroteAt: longAgo, shape: shapeBall, fans: map[int]*fan{}}
}

// main is the main session that an agent works for.
func (a *Agent) main() *Agent {
	for a.Parent != nil {
		a = a.Parent
	}
	return a
}

// mainOf finds the hub of a session. One the world doesn't know yet gets a hub.
func (w *World) mainOf(session string, now float64) *Agent {
	if a := w.sessions[session]; a != nil {
		return a
	}
	a := w.Main
	if len(w.sessions) > 0 {
		a = newMain(session, pale[0])
		a.Born, a.Flash = now, now+travel
		w.byID[session] = a
		w.enter(a)
	}
	a.Session = session
	w.sessions[session] = a
	return a
}

// enter puts another main hub on the map. If its colour is taken, it gets one
// that isn't, or that few have.
func (w *World) enter(a *Agent) {
	taken := map[RGB]int{w.Main.Color: 1}
	for _, o := range w.Agents {
		taken[o.Color]++
	}
	for _, c := range pale {
		if taken[c] < taken[a.Color] {
			a.Color = c
		}
	}
	if !w.several() { // Main gives up the middle
		w.Main.NX, w.Main.NY = w.place(w.Main, w.Agents)
	}
	a.NX, a.NY = w.place(a, append([]*Agent{w.Main}, w.Agents...))
	w.Agents = append(w.Agents, a)
}

// rim lists the hubs that have a spot there.
func (w *World) rim() []*Agent {
	if w.several() {
		return append([]*Agent{w.Main}, w.Agents...)
	}
	return w.Agents
}

// mains lists the main hubs, Main first.
func (w *World) mains() []*Agent {
	out := []*Agent{w.Main}
	for _, a := range w.Agents {
		if a.Parent == nil && !a.leaving {
			out = append(out, a)
		}
	}
	return out
}

func (w *World) several() bool { return len(w.mains()) > 1 }

// middle tells whether a sits in the middle of the project.
func (w *World) middle(a *Agent) bool { return a == w.Main && w.apart < 0.5 }

// about tells an agent from others of its type: its task or, when there are
// several sessions, the title of one.
func (w *World) about(a *Agent) string {
	switch {
	case a.Parent != nil:
		return a.Desc
	case w.several():
		return a.name()
	}
	return ""
}

// name is the title of a main hub's session, or else what it was asked first.
func (a *Agent) name() string {
	if a.title != "" {
		return a.title
	}
	for _, e := range a.Log {
		if e.Kind == EvPrompt {
			return trunc(clean(e.Text), 40)
		}
	}
	return ""
}

// ended takes a session that is over out of the picture, with its agents. The
// last one stays.
func (w *World) ended(session string) bool {
	m := w.sessions[session]
	if m == nil || m.leaving || m.gone {
		return false
	}
	if m == w.Main {
		next := slices.IndexFunc(w.Agents, func(a *Agent) bool { return a.Parent == nil && !a.leaving })
		if next < 0 {
			return false
		}
		w.Main, w.Agents[next] = w.Agents[next], m
	}
	w.say(time.Now(), m, "session ended", false)
	last := 0.0
	for _, a := range w.Agents {
		if a == m || a.main() != m {
			continue
		}
		if a.State == Working {
			a.State, a.EndedAt = Done, w.Now
		}
		if w.Remove(a, math.Min(maxWave, 0.12*float64(len(m.crew)))) {
			m.crew = append(m.crew, a)
		}
		last = math.Max(last, -a.left) // some may have been deleted just before
	}
	m.State, m.EndedAt = Done, w.Now
	w.Remove(m, last+0.4) // it reels in the others
	return true
}

// resume brings a session back that goes on after it had ended, with the agents
// that left with it.
func (w *World) resume(m *Agent) {
	if !m.leaving && !m.gone {
		return
	}
	m.State = Working
	w.restore(m) // first, as they get a spot near it
	for _, a := range m.crew {
		w.restore(a)
	}
	m.crew = nil
}

// arrive brings in a session, with what it did before it was on the map. That is
// no news. Nor does it warn of conflicts: they are found in the order of time,
// and the others are ahead by now.
func (w *World) arrive(session string, past []Event) {
	m := w.mainOf(session, w.Now)
	w.resume(m)
	w.arriving = true
	for _, e := range past {
		w.Apply(e, true)
	}
	w.arriving = false
	for _, a := range w.Agents {
		if a.main() == m {
			a.Born, a.Flash = w.Now, w.Now+travel
		}
	}
}
