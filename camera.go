package main

import "math"

const (
	flyTime   = 0.9 // seconds
	slideTime = 0.4
)

// camera is the point the graph is centred on, and the magnification.
type camera struct{ x, y, z float64 }

// motion animates opening an agent: the camera flies in while the panel
// slides over. It runs on its own clock, so it also works while paused. Until
// advance is first called, everything is drawn in its final place.
type motion struct {
	on    bool
	key   string // what the camera is aimed at
	from  camera
	t     float64
	panel float64 // 0 closed, 1 open
	shown string  // the agent in the panel, also while it slides out
}

func (u *UI) aim(w *World) camera {
	a := u.selected(w)
	if !u.Open || a == nil {
		return camera{0, 0, 1}
	}
	if a == w.Main {
		return camera{0, 0, 1.8}
	}
	x, y := w.hub(a)
	return camera{x, y, math.Max(2, math.Min(0.5/w.radius(a), 3.6))}
}

func (u *UI) camera(w *World) camera {
	to := u.aim(w)
	if !u.anim.on || u.anim.t >= flyTime {
		return to
	}
	from := u.anim.from
	t := u.anim.t / flyTime
	s := t * t * (3 - 2*t)
	z := math.Exp(math.Log(from.z)*(1-s) + math.Log(to.z)*s)
	if from.z > 1.01 && to.z > 1.01 { // between two agents: rise, cross, dive
		far := math.Min(1, math.Hypot(to.x-from.x, to.y-from.y))
		z = math.Max(1, z*(1-0.5*far*math.Sin(math.Pi*t)))
	}
	return camera{from.x + (to.x-from.x)*s, from.y + (to.y-from.y)*s, z}
}

func (u *UI) advance(w *World, dt float64) {
	w.fade(dt)
	m := &u.anim
	if !m.on {
		m.on, m.t = true, flyTime
	}
	open := u.Open && u.selected(w) != nil
	key := ""
	if open {
		key = "agent:" + u.ID
		m.shown = u.ID
	}
	if key != m.key {
		// Where the camera is now, found with the old aim still in effect.
		m.from, m.t = u.last, 0
		if m.from.z == 0 {
			m.from = camera{0, 0, 1}
		}
		m.key = key
	}
	m.t += dt
	if open {
		m.panel = math.Min(1, m.panel+dt/slideTime)
	} else {
		m.panel = math.Max(0, m.panel-dt/slideTime)
	}
	u.last = u.camera(w)
}

// panel returns how far the panel is out, and whose it is.
func (u *UI) panel(w *World) (float64, *Agent) {
	if !u.anim.on {
		if u.Open && u.selected(w) != nil {
			return 1, u.selected(w)
		}
		return 0, nil
	}
	return easeOut(u.anim.panel), w.byID[u.anim.shown]
}
