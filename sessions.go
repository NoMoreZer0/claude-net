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
// takes on its colour, so they have to differ.
var pale = []RGB{
	{150, 222, 245}, {250, 178, 216}, {168, 236, 178}, {200, 178, 255}, {150, 190, 255}, {240, 214, 190},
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
		a = newMain(session, pale[(len(w.sessions)-1)%len(pale)])
		a.Born, a.Flash = now, now+travel
		w.byID[session] = a
		w.enter(a)
	}
	a.Session = session
	w.sessions[session] = a
	return a
}

// enter puts another main hub on the map.
func (w *World) enter(a *Agent) {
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
	if a.Parent != nil {
		return a.Desc
	}
	if !w.several() {
		return ""
	}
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
	n := 0
	for _, a := range w.Agents {
		if a.main() != m {
			continue
		}
		if a.State == Working {
			a.State, a.EndedAt = Done, w.Now
		}
		if w.Remove(a, math.Min(maxWave, 0.12*float64(n))) {
			n++
		}
	}
	return true
}

// resume brings a session back that goes on after it had ended.
func (w *World) resume(m *Agent) {
	if m.leaving || m.gone {
		m.State = Working
		w.restore(m)
	}
}
