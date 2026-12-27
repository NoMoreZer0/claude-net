package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Deleting an agent takes it out of the picture. Claude Code's own logs are
// left alone, and an agent that is given new work comes back.

const (
	breakTime = 1.3 // seconds a deleted cluster takes to fall apart
	maxWave   = 1.8 // seconds between the first and the last of many
)

// you is who the ticker names for deletions.
var you = &Agent{Type: "you", Color: textBright}

// Remove starts taking a finished agent out of the picture after delay seconds.
func (w *World) Remove(a *Agent, delay float64) bool {
	if a == w.Main || a.State == Working || a.leaving || a.gone {
		return false
	}
	a.leaving, a.left = true, -delay
	return true
}

// unused lists the agents that can be deleted, in spawn order.
func (w *World) unused() []*Agent {
	var out []*Agent
	for _, a := range w.Agents {
		if a.Parent != nil && a.State != Working && !a.leaving {
			out = append(out, a)
		}
	}
	return out
}

// fade moves deletions on. Like the camera they run while paused.
func (w *World) fade(dt float64) {
	stay := make([]*Agent, 0, len(w.Agents))
	for _, a := range w.Agents {
		if a.leaving {
			if a.left += dt; a.left >= breakTime {
				w.drop(a)
				continue
			}
		}
		stay = append(stay, a)
	}
	w.Agents = stay
}

// drop forgets an agent's marks on the project. It stays in byID, so that its
// events are still followed.
func (w *World) drop(a *Agent) {
	a.leaving, a.gone = false, true
	for f := range a.fans {
		fs := w.files[f]
		if fs == nil {
			continue
		}
		delete(fs.agents, a)
		var next *fan
		for o := range fs.agents {
			if fn := o.fans[f]; fn != nil && (next == nil || fn.last > next.last) {
				next, fs.color = fn, o.Color
			}
		}
		if next == nil {
			delete(w.files, f)
		}
	}
	pulses := w.pulses[:0]
	for _, p := range w.pulses {
		if p.agent != a {
			pulses = append(pulses, p)
		}
	}
	w.pulses = pulses
}

// restore brings a deleted agent back.
func (w *World) restore(a *Agent) {
	a.leaving = false
	if !a.gone {
		return
	}
	a.gone = false
	a.Born, a.Flash = w.Now, w.Now+travel
	if a.Parent == nil {
		w.enter(a)
	} else {
		a.NX, a.NY = w.place(a, w.rim()) // its old spot may be taken
		w.Agents = append(w.Agents, a)
	}
	for f, fn := range a.fans {
		fs := w.files[f]
		if fs == nil {
			fs = &fileState{last: fn.last, color: a.Color, agents: map[*Agent]bool{}}
			w.files[f] = fs
		}
		fs.agents[a] = true
	}
}

// launcher is the nearest agent above a that is still in the picture.
func (w *World) launcher(a *Agent) *Agent {
	p := a.Parent
	for p != nil && p.gone {
		p = p.Parent
	}
	return p
}

// broken is how far an agent has fallen apart, from 0 to 1.
func (a *Agent) broken() float64 {
	if !a.leaving {
		return 0
	}
	return clamp01(a.left / breakTime)
}

// scatter throws the i-th piece of a cluster outwards.
func scatter(i int, x, y, t float64) (float64, float64) {
	if t <= 0 {
		return x, y
	}
	n := noise(float64(i))
	sin, cos := math.Sincos(n * 2 * math.Pi)
	far := t * t * (0.05 + 0.16*n)
	grow := 1 + 1.1*t*t
	return x*grow + cos*far, y*grow + sin*far
}

// remove deletes agents once the camera is back out, one after the other.
func (u *UI) remove(w *World, list []*Agent) {
	delay := 0.0
	if u.Open {
		delay = flyTime * 0.8
	}
	u.Open, u.Writing = false, false
	step := math.Min(0.12, maxWave/float64(max(1, len(list))))
	var done []*Agent
	for _, a := range list {
		if w.Remove(a, delay+step*float64(len(done))) {
			done = append(done, a)
		}
		if u.Picked && u.ID == a.ID {
			u.pick("")
			u.Picked = false
		}
	}
	if u.post == nil || len(done) == 0 { // a replay always starts complete
		return
	}
	by := map[string][]*Agent{}
	for _, a := range done {
		by[u.post.of(a)] = append(by[u.post.of(a)], a)
	}
	for session, list := range by {
		if err := saveDeleted(session, list); err != nil {
			w.say(time.Now(), w.Main, "deleted for now, but not saved: "+err.Error(), true)
		}
	}
}

// removeOne answers the button in an agent's panel.
func (u *UI) removeOne(w *World) {
	a := u.selected(w)
	switch {
	case a == nil:
		w.say(time.Now(), w.Main, "pick the agent to delete first", true)
	case a.Parent == nil:
		w.say(time.Now(), a, "the main session can't be deleted", true)
	case a.State == Working:
		w.say(time.Now(), a, "still working, so it can't be deleted yet", true)
	default:
		w.say(time.Now(), you, "deleted from the network: "+strings.TrimSpace(a.Type+" "+a.Desc), false)
		u.remove(w, []*Agent{a})
	}
}

// removeUnused answers the button under the list.
func (u *UI) removeUnused(w *World) {
	list := w.unused()
	if len(list) == 0 {
		w.say(time.Now(), w.Main, "no unused agents to delete", false)
		return
	}
	w.say(time.Now(), you, fmt.Sprintf("deleted %s from the network", unusedAgents(len(list))), false)
	u.remove(w, list)
}

func unusedAgents(n int) string {
	if n == 1 {
		return "1 unused agent"
	}
	return fmt.Sprintf("%d unused agents", n)
}

// Deleted agents are remembered per session with the number of calls they had
// made: one that has made more since was given new work and is shown.

func deletedFile(session string) (string, error) {
	box, err := mailDir(session, mainBox) // checks the id
	if err != nil {
		return "", err
	}
	base := filepath.Dir(filepath.Dir(filepath.Dir(box)))
	return filepath.Join(base, "deleted", session+".json"), nil
}

// loadDeleted takes a missing or damaged file as an empty one.
func loadDeleted(session string) (map[string]int, error) {
	path, err := deletedFile(session)
	if err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	out := map[string]int{}
	if json.Unmarshal(raw, &out) != nil || out == nil {
		out = map[string]int{}
	}
	return out, nil
}

func saveDeleted(session string, list []*Agent) error {
	path, err := deletedFile(session)
	if err != nil {
		return err
	}
	all, err := loadDeleted(session) // again, as another window may have added some
	if err != nil {
		return err
	}
	for _, a := range list {
		all[a.ID] = len(a.calls)
	}
	raw, err := json.Marshal(all)
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "tmp-*") // private to the user
	if err != nil {
		return err
	}
	_, err = tmp.Write(raw)
	if err = errors.Join(err, tmp.Close()); err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		os.Remove(tmp.Name())
	}
	return err
}

// dropDeleted leaves out what was deleted when the session was last open.
func (w *World) dropDeleted(session string, was map[string]int) {
	stay := w.Agents[:0]
	for _, a := range w.Agents {
		if n, ok := was[a.ID]; ok && a.Parent != nil && a.Session == session && len(a.calls) <= n {
			if a.State == Working { // a late result; only a new call counts
				a.State, a.EndedAt = Done, longAgo
			}
			w.drop(a)
			continue
		}
		stay = append(stay, a)
	}
	w.Agents = stay
}
