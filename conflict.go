package main

import (
	"fmt"
	"path/filepath"
	"slices"
	"time"
)

// Two agents that change the same file can undo each other's work. It is worth a
// warning when each change was made while the other agent was working: one that
// starts later, or takes over when the other has finished, works on the file as
// it finds it. Only the times in the logs count, so a replay warns of the same
// conflicts as live mode did.

const (
	maxConflicts = 500 // a strange log could make very many
	maxPathShown = 48
)

// lastChange is an agent's latest change to a file.
type lastChange struct {
	agent *Agent
	at    time.Time
	sure  bool
}

// conflict is a file that two agents changed while both were working.
type conflict struct {
	path        string
	node        int // its dot, which can stand for a whole folder
	first, last lastChange
	entry       map[*Agent]int // where it is in the log of each
}

// workedAt tells whether a was working at some time, going by its log. For its
// own agents, and only for them, a main session always is.
func (a *Agent) workedAt(t time.Time, other *Agent) bool {
	return a == other.main() || !a.ended && !a.Active.After(t) && t.Sub(a.LastEvent) <= staleAfter
}

// changed notes that a changed a file, and looks for others who are at it too.
func (w *World) changed(a *Agent, c change, t time.Time) {
	n, _, inside := w.Repo.Find(c.path)
	if !inside || n >= 0 && w.Repo.Nodes[n].Dir {
		return
	}
	mine := lastChange{a, t, c.sure}
	var all []lastChange
	for _, other := range w.changes[c.path] {
		if other.agent == a {
			continue
		}
		all = append(all, other)
		if !w.arriving && other.agent.workedAt(t, a) && a.workedAt(other.at, other.agent) {
			w.clash(c.path, other, mine)
		}
	}
	w.changes[c.path] = append(all, mine)
}

// clash notes a conflict. When the same two agents go on changing the file, it
// only gets the new times.
func (w *World) clash(path string, first, last lastChange) {
	if last.at.Before(first.at) { // each agent has its own log, read in turn
		first, last = last, first
	}
	known := slices.IndexFunc(w.conflicts, func(c *conflict) bool {
		_, one := c.entry[first.agent]
		_, two := c.entry[last.agent]
		return one && two && c.path == path
	})
	if known >= 0 {
		c := w.conflicts[known]
		c.first, c.last = first, last
		for a, i := range c.entry {
			a.Log[i].Text = w.clashEntry(c, a)
			a.rev++
		}
		return
	}
	if len(w.conflicts) >= maxConflicts {
		return
	}
	node, _ := w.nodeFor(path, true)
	c := &conflict{path, node, first, last, map[*Agent]int{}}
	w.conflicts = append(w.conflicts, c)
	for _, a := range []*Agent{first.agent, last.agent} {
		c.entry[a] = len(a.Log)
		a.Log = append(a.Log, logEntry{last.at, EvConflict, w.clashEntry(c, a)})
	}
	w.say(last.at, last.agent, fmt.Sprintf("! %s %s, %s", w.short(path), last.verb(), first.by(last.agent, w)), false)
	w.Ticker[len(w.Ticker)-1].Warn = true
}

// clashEntry is what the history of one of the two agents says.
func (w *World) clashEntry(c *conflict, a *Agent) string {
	own, other := c.first, c.last
	if a == c.last.agent {
		own, other = other, own
	}
	return fmt.Sprintf("! %s %s %s, %s", w.short(c.path), own.verb(), own.clock(), other.by(a, w))
}

func (l lastChange) verb() string {
	if l.sure {
		return "edited"
	}
	return "probably edited"
}

func (l lastChange) clock() string { return l.at.Local().Format("15:04:05") }

// by says who made a change, for the history of another agent. If there are
// several of its type in the picture, its task tells which one it was.
func (l lastChange) by(reader *Agent, w *World) string {
	who, about, alike := l.agent.Type, w.about(l.agent), 0
	for _, a := range w.byID {
		if a.Type == who && (a == l.agent || !a.leaving && !a.gone) {
			alike++
		}
	}
	switch {
	case alike == 1:
	case about != "":
		who += ` "` + trunc(about, 40) + `"`
	case l.agent == reader.main():
		who = "the main session"
	case who == reader.Type:
		who = "another " + who
	}
	return who + " " + l.verb() + " it " + l.clock()
}

// clashes lists the conflicts between agents that are in the picture, those with
// the latest change first.
func (w *World) clashes() []*conflict {
	var out []*conflict
	for _, c := range slices.Backward(w.conflicts) {
		if a, b := c.first.agent, c.last.agent; !a.leaving && !a.gone && !b.leaving && !b.gone {
			out = append(out, c)
		}
	}
	slices.SortStableFunc(out, func(a, b *conflict) int { return b.last.at.Compare(a.last.at) })
	return out
}

// short is a file's path in the project, safe to print. A long one keeps its
// end, which has the name.
func (w *World) short(path string) string {
	rel, err := filepath.Rel(w.Repo.Root, path)
	if err != nil {
		rel = path
	}
	r := []rune(cleanLine(rel, len(rel)))
	if n := len(r); n > maxPathShown {
		return "…" + string(r[n-maxPathShown+1:])
	}
	return string(r)
}
