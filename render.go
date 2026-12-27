package main

import (
	"fmt"
	"math"
	"path/filepath"
	"slices"
	"sort"
	"time"
	"unicode/utf8"
)

const (
	coreX, coreY = 0.52, 0.60
	tickerRows   = 3
	ringSize     = 3 // around a file in conflict, in dots
	maxNamed     = 5 // files in conflict with their name on the map
)

type Status struct {
	Mode    string // LIVE, REPLAY, ...
	Elapsed time.Duration
	Extra   string
}

type view struct {
	c        *Canvas
	w        *World
	cx, cy   float64
	hw, hh   float64
	unit     float64
	cam      camera
	x0, x1   int  // columns the graph may use
	y0, y1   int  // rows that names may use
	small    bool // in a tile there is only room for the names of main hubs
	sel      *Agent
	occupied [][4]int
}

// look aims at a world through columns x0 to x1 and rows y0 to y1.
func look(c *Canvas, w *World, u *UI, x0, y0, x1, y1 int) *view {
	v := &view{c: c, w: w, x0: x0, x1: x1, y0: y0, y1: y1, sel: u.selected(w), cam: u.camera(w)}
	c.clip = [4]int{x0, y0, x1, y1}
	v.cx, v.cy = float64(x0+x1), float64(y0+y1)*2
	v.hw, v.hh = math.Max(1, float64(x1-x0)-1), float64(y1-y0)*2-1
	v.unit = math.Max(1, math.Min(v.hw, v.hh))
	w.Aspect = v.hw / math.Max(1, v.hh)
	return v
}

func draw(c *Canvas, w *World, st Status, u *UI) {
	c.clear()
	top, bottom := 1, c.H-tickerRows
	if bottom-top < 6 {
		top, bottom = 0, c.H
	}
	x0, x1 := 0, c.W
	u.rows, u.hubs, u.logX, u.listEdge = map[int]string{}, nil, -1, 0
	u.buttons = nil
	list := u.listFits(c.W, c.H)
	if list {
		x0, u.listEdge = listWidth, listWidth
	}
	graph := true
	out, panelOf := u.panel(w)
	panelW := 0
	if out > 0 && panelOf != nil {
		panelW = c.W - x0
		if c.W >= minSplit {
			panelW = panelW * 45 / 100
		} else if out >= 1 {
			graph = false
		}
		u.logX = c.W - int(math.Round(float64(panelW)*out))
		if c.W >= minSplit {
			x1 = u.logX
		}
	}
	v := look(c, w, u, x0, top, x1, bottom)
	v.y0, v.y1 = 1, c.H-tickerRows

	if graph {
		v.graph()
		if u.Open {
			v.callNames(v.sel)
		}
		for _, a := range append([]*Agent{w.Main}, w.Agents...) {
			if a.leaving {
				continue
			}
			x, y := v.hub(a)
			u.hubs = append(u.hubs, hubHit{a.ID, int(x) / 2, int(y) / 4, math.Max(3, math.Min(w.radius(a), 0.25)*v.unit*v.cam.z/2)})
		}
	}
	if list {
		drawList(c, w, u, top, bottom)
	}
	if u.logX >= 0 {
		drawLog(c, w, u, panelOf, u.logX, u.logX+panelW, top, bottom)
	}
	v.hud(st, top > 0)
	if u.Writing && v.sel != nil && (u.logX < 0 || c.W-u.logX < 13 || bottom-top < 6) {
		// No room for the panel: the box takes the bottom of the screen.
		drawInput(c, w, u, v.sel, 1, max(1, c.W-2), c.H, 1)
	}
}

// graph draws the project and everyone at work on it.
func (v *view) graph() {
	w := v.w
	v.core()
	for _, a := range w.Agents {
		v.tether(a)
	}
	v.cluster(w.Main)
	for _, a := range w.Agents {
		v.cluster(a)
	}
	for _, p := range w.pulses {
		v.pulse(p)
	}
	v.labels()
	v.conflictNames()
}

func (v *view) at(nx, ny, ox, oy float64) (float64, float64) {
	z := v.cam.z
	return v.cx + ((nx-v.cam.x)*v.hw+ox*v.unit)*z, v.cy + ((ny-v.cam.y)*v.hh+oy*v.unit)*z
}

func (v *view) file(i int) (float64, float64) {
	n := v.w.Repo.Nodes[i]
	return v.at(n.X*coreX, n.Y*coreY, 0, 0)
}

func (v *view) hub(a *Agent) (float64, float64) {
	x, y := v.w.hub(a)
	return v.at(x, y, 0, 0)
}

// decay is 1 at time t, falling with the given time constant. 0 before t.
func (v *view) decay(t, tau float64) float64 {
	if d := v.w.Now - t; d >= 0 {
		return math.Exp(-d / tau)
	}
	return 0
}

// focus dims everything but the selected agent.
func (v *view) focus(a *Agent) float64 {
	if v.sel == nil || v.sel == a {
		return 1
	}
	return 0.7
}

func (v *view) core() {
	r := v.w.Repo
	grey := RGB{120, 134, 160}
	for _, e := range r.Refs {
		x0, y0 := v.file(e[0])
		x1, y1 := v.file(e[1])
		v.c.line(lSkeleton, x0, y0, x1, y1, 3, glow(grey, 0.32))
	}
	for _, e := range r.Edges {
		x0, y0 := v.file(e[0])
		x1, y1 := v.file(e[1])
		v.c.line(lSkeleton, x0, y0, x1, y1, 1, glow(grey, 0.42))
	}
	ringed := map[int]bool{}
	for _, c := range v.w.clashes() {
		x, y := v.file(c.node)
		v.c.ring(lHot, x, y, ringSize, yellow)
		ringed[c.node] = true
	}
	for i, n := range r.Nodes {
		x, y := v.file(i)
		fs := v.w.files[i]
		still, busy := lFile, lNode
		if ringed[i] { // a cell shows one layer only, so the ring would hide the dot
			still, busy = lHot, lHot
		}
		if fs == nil || v.w.Now < fs.last {
			b := 0.62
			if n.Dir {
				b = 0.85
			}
			v.c.disc(still, x, y, 0, glow(grey, b))
			continue
		}
		heat := v.decay(fs.last, 2.5)
		col, bright := fs.color, 0.8
		if v.sel != nil {
			if fs.agents[v.sel] {
				col, bright = v.sel.Color, 1
			} else {
				bright, heat = 0.55, heat*0.4
			}
		}
		size := 0.0
		if len(fs.agents) > 1 { // several agents met in this file
			size = 1
		}
		v.c.disc(busy, x, y, size+heat*1.2, mix(glow(col, bright), RGB{255, 255, 255}, heat*0.8))
	}
}

// tether ties an agent to whoever launched it.
func (v *view) tether(a *Agent) {
	if a.State == Failed || a.Parent == nil {
		return
	}
	x0, y0 := v.hub(v.w.launcher(a))
	x1, y1 := v.hub(a)
	if t := easeOut(a.broken() * 1.6); t > 0 { // reeled in by the parent
		x1, y1 = x1+(x0-x1)*t, y1+(y0-y1)*t
	} else {
		x1, y1 = v.edge(a, x0, y0)
	}
	b, gap := 0.5+0.5*v.decay(a.Born, 1), 1
	if a.State == Done {
		b, gap = 0.55+0.4*v.decay(a.EndedAt, 1.2), 2
	}
	v.c.line(lFan, x0, y0, x1, y1, gap, glow(a.Color, b*v.focus(a)))
}

func (v *view) cluster(a *Agent) {
	w, mid := v.w, v.w.middle(a)
	nx, ny := w.hub(a)
	hx, hy := v.hub(a)
	live := a.State == Working
	col, dim := a.Color, 1.0
	switch a.State {
	case Done:
		t := easeOut((w.Now - a.EndedAt - reportFor) / 2)
		col = mix(a.Color, RGB{150, 160, 180}, 0.25*t)
		dim = 1 - 0.15*t
	case Failed:
		t := easeOut((w.Now - a.EndedAt) / failFor)
		col = crimson
		dim = 1 - 0.6*t
	}
	picked := v.sel == a
	if picked && a.State != Failed {
		col, dim = a.Color, 1
	}
	focus := v.focus(a)
	dim *= focus
	broken := a.broken()
	shock := 0.0 // a white flash that starts the end
	if broken > 0 {
		shock = math.Exp(-broken * 9)
		col = mix(mix(col, crimson, math.Min(1, broken*1.5)), RGB{255, 255, 255}, shock)
		dim = math.Max(dim, shock) * (1 - broken*broken*broken)
	}

	if a.State != Failed {
		// Only the latest files get a line; all of them would fill the screen.
		fans := make([]*fan, 0, len(a.fans))
		for _, fn := range a.fans {
			fans = append(fans, fn)
		}
		sort.Slice(fans, func(i, j int) bool { return fans[i].seq > fans[j].seq })
		show := 18
		if !live {
			show = 6
		}
		if picked {
			show = len(fans)
		}
		for _, fn := range fans[:min(show, len(fans))] {
			heat := v.decay(fn.last, 3)
			b, gap := 0.3+0.6*heat, 2
			if !live {
				b, gap = 0.45+0.4*heat, 3
			}
			if picked {
				b, gap = 0.45+0.5*heat, 2
			}
			x, y := v.file(fn.file)
			if broken > 0 { // lets go of its files
				t := easeOut(broken * 2.2)
				x, y = x+(hx-x)*t, y+(hy-y)*t
			}
			ex, ey := v.edge(a, x, y)
			v.c.line(lFan, ex, ey, x, y, gap, glow(col, b*focus))
		}
	}

	f := w.form(a)
	glitch := 0.0
	if n := len(a.calls); n > 0 && live {
		for i := max(0, n-20); i < n; i++ {
			if a.calls[i].err {
				glitch = math.Max(glitch, 1-(w.Now-a.calls[i].errAt)/0.45)
			}
		}
	}
	put := func(ox, oy float64) (float64, float64) {
		x, y := v.at(nx, ny, ox, oy)
		if glitch > 0 { // rows slip sideways
			x += (noise(math.Floor(y/3)+math.Floor(w.Now*20)*31) - 0.5) * 9 * glitch
		}
		return x, y
	}
	if broken < 0.3 {
		f.frame(live, func(x0, y0, x1, y1, light float64) {
			x0, y0 = put(w.turned(a, x0, y0))
			x1, y1 = put(w.turned(a, x1, y1))
			v.c.line(lDust, x0, y0, x1, y1, 1, glow(col, (0.22+0.6*light)*dim))
		})
	}
	for i := range a.calls {
		cn := &a.calls[i]
		land := cn.born + strike // where the bolt from the hub lands
		if w.Now < land {
			continue
		}
		cx, cy, light := f.call(i)
		ox, oy := w.turned(a, cx, cy)
		ox, oy = scatter(i, ox, oy, broken)
		x, y := put(ox, oy)
		heat := v.decay(land, 1.5)
		c := glow(mix(col, RGB{255, 255, 255}, math.Max(heat*0.7, 0.25*light)), dim*math.Max(0.55+0.45*light, heat))
		size := 0.0
		if cn.err {
			eh := v.decay(cn.errAt, 2)
			c = glow(crimson, dim*(0.65+0.35*eh))
			size = 1 + 2*eh
		} else if heat > 0.3 {
			size = 1
		}
		if v.cam.z > 1.6 && !mid {
			size = math.Max(size, 1)
		}
		v.c.disc(lNode, x, y, size, c)
	}
	if broken == 0 {
		v.activity(a, f, col, focus, put)
	}
	for i := range a.dust {
		d := &a.dust[i]
		if w.Now < d.born || !mid && v.cam.z < 1.6 && i%3 > 0 { // small clusters stay crisp
			continue
		}
		ox, oy := w.dustPos(a, d)
		ox, oy = scatter(i+len(a.calls), ox, oy, broken)
		x, y := v.at(nx, ny, ox, oy)
		v.c.dot(lDust, int(math.Round(x)), int(math.Round(y)), glow(col, dim*(0.5+0.4*v.decay(d.born, 1.5))))
	}

	flash := v.decay(a.Flash, 0.5)
	if broken > 0 {
		flash = shock
		if t := broken * 1.8; t < 1 {
			v.c.ring(lHot, hx, hy, 2+easeOut(t)*v.unit*0.13, glow(crimson, 1-t))
		}
		if broken > 0.45 { // the hub itself is gone, only pieces are left
			return
		}
	}
	r := math.Min(1.2+math.Sqrt(float64(a.Tokens))/110, 3.6)*math.Sqrt(v.cam.z) + 1.5*flash
	if !mid {
		r = math.Max(r, 2)
	}
	if t, ok := w.thinking(a); ok && broken == 0 { // breathing
		r *= 1 + 0.22*math.Min(1, t)*math.Sin(t*5)
	}
	v.hubMark(a.shape, hx, hy, r, glow(mix(col, RGB{255, 255, 255}, 0.35+0.6*flash), math.Max(dim, flash)))
	if t := (w.Now - a.Flash) / 0.7; t > 0 && t < 1 {
		v.c.ring(lHot, hx, hy, r+t*v.unit*0.16, glow(col, 1-t))
	}
	if picked {
		v.c.ring(lHot, hx, hy, r+3+0.6*math.Sin(w.Now*4), glow(a.Color, 0.9))
	}
	if a.State == Failed {
		if t := (w.Now - a.EndedAt) / failFor; t < 1 {
			v.c.ring(lHot, hx, hy, r+easeOut(t)*v.unit*0.35, glow(crimson, 1-t))
		}
	}
}

func (v *view) hubMark(shape int, x, y, r float64, col RGB) {
	n := math.Ceil(r * 1.6)
	for dy := -n; dy <= n; dy++ {
		for dx := -n; dx <= n; dx++ {
			if inHub(shape, dx, dy, r) {
				v.c.dot(lHot, int(math.Round(x+dx)), int(math.Round(y+dy)), col)
			}
		}
	}
}

// edge is where a line from a point to an agent meets its cluster. Lines stop
// there, so that they don't hide the shape.
func (v *view) edge(a *Agent, x, y float64) (float64, float64) {
	hx, hy := v.hub(a)
	if v.w.middle(a) {
		return hx, hy
	}
	d := math.Hypot(x-hx, y-hy)
	r := v.w.radius(a) * easeOut((v.w.Now-a.Born)/travel) * v.unit * v.cam.z * 1.05
	if d <= r {
		return x, y
	}
	return hx + (x-hx)*r/d, hy + (y-hy)*r/d
}

const strike = 0.22 // seconds a new call takes to jump out of the hub

// jagged draws a bolt between two points; seed picks its corners.
func (v *view) jagged(x0, y0, x1, y1, seed, wild float64, col RGB) {
	const parts = 5
	px, py := x0, y0
	d := math.Hypot(x1-x0, y1-y0)
	for i := 1.0; i <= parts; i++ {
		x, y := x0+(x1-x0)*i/parts, y0+(y1-y0)*i/parts
		if i < parts && d > 0 {
			off := (noise(seed+i*7) - 0.5) * wild * d
			x, y = x-(y1-y0)/d*off, y+(x1-x0)/d*off
		}
		v.c.line(lHot, px, py, x, y, 1, col)
		px, py = x, y
	}
}

// activity shows what an agent is doing right now: thinking, starting a call,
// waiting for one, writing, or failing.
func (v *view) activity(a *Agent, f form, col RGB, focus float64, put func(x, y float64) (float64, float64)) {
	w := v.w
	white := RGB{255, 255, 255}
	hx, hy := v.hub(a)
	reach := w.radius(a) * v.unit * v.cam.z
	for i := max(0, len(a.calls)-24); i < len(a.calls); i++ {
		cn := &a.calls[i]
		x, y := put(w.callPos(a, i))
		if t := w.Now - cn.born; t >= 0 && t < 2*strike { // a bolt grows, then fades
			u := math.Min(1, t/strike)
			c := glow(mix(white, col, 0.3), focus*(1-0.8*math.Max(0, t/strike-1)))
			v.jagged(hx, hy, hx+(x-hx)*u, hy+(y-hy)*u, float64(i)+math.Floor(t*20)*13, 0.35, c)
		}
		if t := w.Now - cn.errAt; cn.err && t >= 0 && t < 1.1 { // a crack runs back to the hub
			u := 1 - math.Min(1, t/0.3)
			v.jagged(x, y, hx+(x-hx)*u, hy+(y-hy)*u, float64(i), 0.5, glow(crimson, focus*(1.1-t)))
		}
	}
	if a.State != Working || a.Idle {
		return
	}
	if t := w.Now - a.wroteAt; t >= 0 && t < 1.6 { // ripples of writing
		for k := 0.0; k < 3; k++ {
			if u := (t - k*0.28) / 1; u > 0 && u < 1 {
				v.c.ring(lDust, hx, hy, 3+u*reach, glow(mix(col, white, 0.5), focus*(1-u)))
			}
		}
	}
	for _, i := range a.open[max(0, len(a.open)-8):] {
		cn := &a.calls[i]
		t := w.Now - cn.born - strike
		if t < 0.3 {
			continue
		}
		x, y := put(w.callPos(a, i))
		if math.Mod(t, 0.8) < 0.5 {
			v.c.disc(lHot, x, y, 1, glow(white, focus))
		}
		r := 3 + math.Min(2, v.cam.z-1)
		for k := 0.0; k < 5; k++ { // a small spinner
			sx, sy := polar(r, t*7-k*0.4)
			v.c.dot(lHot, int(math.Round(x+sx)), int(math.Round(y+sy)), glow(mix(white, col, k/5), focus*(1-k*0.15)))
		}
	}
	t, ok := w.thinking(a)
	if !ok {
		return
	}
	// Sparks run in from the calls; the longer the thought, the more of them.
	count := math.Min(3+math.Floor(t*0.8), 12)
	if len(a.calls) > 0 && w.Now < a.calls[len(a.calls)-1].born+strike {
		return
	}
	for k := 0.0; k < count; k++ {
		at := t/1.3 - k/count
		if at < 0 {
			continue
		}
		round := math.Floor(at)
		seed := round*17 + k*5 + f.vary*100
		for tail := 0.0; tail < 4; tail++ {
			u := at - round - tail*0.045
			if u < 0 {
				break
			}
			u = 1 - u*u*(3-2*u)
			var x, y float64
			if n := len(a.calls); n > 0 {
				x, y = f.along(int(noise(seed)*float64(n)), u)
			} else {
				x, y = polar(u, noise(seed)*2*math.Pi)
			}
			x, y = put(w.turned(a, x, y))
			size := 0.0
			if tail == 0 {
				size = 1
			}
			v.c.disc(lHot, x, y, size, glow(mix(white, col, tail/4), focus*(1-tail*0.2)))
		}
	}
}

func (v *view) pulse(p pulse) {
	t := (v.w.Now - p.start) / p.dur
	if t < 0 || t > 1 {
		return
	}
	x0, y0 := v.hub(p.agent)
	var x1, y1 float64
	if p.file >= 0 {
		x1, y1 = v.file(p.file)
	} else {
		x1, y1 = v.hub(v.w.launcher(p.agent))
	}
	if p.inbound {
		x0, y0, x1, y1 = x1, y1, x0, y0
	}
	for i := 0; i < 5; i++ { // comet tail
		u := t - float64(i)*0.035
		if u < 0 {
			break
		}
		r := 1.0
		if i > 1 {
			r = 0
		}
		c := mix(RGB{255, 255, 255}, p.agent.Color, float64(i)/4)
		v.c.disc(lHot, x0+(x1-x0)*u, y0+(y1-y0)*u, r, glow(c, 1-float64(i)*0.15))
	}
}

func (v *view) labels() {
	w := v.w
	// Newest first: they win when space runs out. A main hub always gets one.
	var list []*Agent
	if v.sel != nil {
		list = append(list, v.sel)
	}
	for _, a := range w.mains() {
		if a != v.sel {
			list = append(list, a)
		}
	}
	for i := len(w.Agents) - 1; i >= 0 && !v.small; i-- {
		if a := w.Agents[i]; a != v.sel && a.Parent != nil {
			list = append(list, a)
		}
	}
	wide := 30
	if v.small { // beside a hub in the middle
		wide = max(0, min(wide, (v.x1-v.x0)/2-4))
	}
	// Labels must not sit on other working hubs either.
	for _, a := range list {
		if a.State == Working {
			x, y := v.hub(a)
			v.occupied = append(v.occupied, [4]int{int(x)/2 - 1, int(y) / 4, int(x)/2 + 2, int(y)/4 + 1})
		}
	}
	for _, a := range list {
		age := w.Now - a.LabelAt
		if a.leaving || a.State != Working && w.Now-a.EndedAt > 4 && a != v.sel || w.Now < a.Born+travel*0.6 {
			continue
		}
		head, sub := a.Type, a.Tool+" "+a.Label
		if about := w.about(a); v.small && a.Parent == nil && a.name() != "" {
			head = a.name()
		} else if about != "" || a.Parent != nil {
			head += " · " + about
		}
		col := a.Color
		if a.Idle {
			sub = "idle"
		}
		switch a.State {
		case Done:
			sub = "done · " + human(a.Tokens) + " tokens"
		case Failed:
			sub, col = "failed", crimson
		}
		sc := mix(glow(orange, 0.75), orange, v.decay(a.LabelAt, 2))
		if a.State == Failed {
			sc = crimson
		}
		head, sub = trunc(head, wide), trunc(sub, wide)
		if age < 0.4 {
			sub = scramble(sub, age/0.4, int(w.Now*20))
		}
		wd := max(utf8.RuneCountInString(head), utf8.RuneCountInString(sub))
		x, y := v.hub(a)
		hx, hy := int(x)/2, int(y)/4
		rad := w.radius(a) * v.unit
		if w.middle(a) {
			rad = 4
		} else {
			rad *= v.cam.z
		}
		rx, ry := int(rad/2)+2, int(rad/4)+1
		for _, p := range [][2]int{{hx + rx, hy}, {hx - rx - wd, hy}, {hx - wd/2, hy + ry}, {hx - wd/2, hy - ry - 2}, {hx + rx, hy + ry}, {hx - rx - wd, hy - ry}} {
			box := [4]int{p[0], p[1], p[0] + wd, p[1] + 2}
			if !v.free(box) {
				continue
			}
			v.occupied = append(v.occupied, box)
			v.c.print(p[0], p[1], head, col)
			v.c.print(p[0], p[1]+1, sub, sc)
			break
		}
	}
}

// conflictNames names the files that agents changed at the same time, the latest
// few of them.
func (v *view) conflictNames() {
	list := v.w.clashes()
	ring := func(c *conflict) [4]int {
		x, y := v.file(c.node)
		dot := func(f float64) int { return int(math.Round(f)) }
		return [4]int{dot(x-ringSize) / 2, dot(y-ringSize) / 4, dot(x+ringSize)/2 + 1, dot(y+ringSize)/4 + 1}
	}
	for _, c := range list {
		v.occupied = append(v.occupied, ring(c))
	}
	var seen []string
	for _, c := range list {
		if slices.Contains(seen, c.path) { // more than two agents
			continue
		}
		if seen = append(seen, c.path); len(seen) > maxNamed {
			return
		}
		name := "! " + trunc(clean(filepath.Base(c.path)), 24)
		r, wd := ring(c), utf8.RuneCountInString(name)
		_, y := v.file(c.node)
		mx, my := (r[0]+r[2]-wd)/2, int(y)/4
		for _, p := range [][2]int{{r[2] + 1, my}, {r[0] - 1 - wd, my}, {mx, r[3]}, {mx, r[1] - 1}} {
			box := [4]int{p[0], p[1], p[0] + wd, p[1] + 1}
			if v.free(box) {
				v.occupied = append(v.occupied, box)
				v.c.print(p[0], p[1], name, yellow)
				break
			}
		}
	}
}

// callNames names the latest calls of the agent the camera has flown to.
func (v *view) callNames(a *Agent) {
	if a == nil || v.cam.z < 1.7 || a.State == Failed {
		return
	}
	nx, ny := v.w.hub(a)
	shown := 0
	for i := len(a.calls) - 1; i >= 0 && shown < 9; i-- {
		ox, oy := v.w.callPos(a, i)
		x, y := v.at(nx, ny, ox, oy)
		name := trunc(a.calls[i].name, 24)
		cx, cy, wd := int(x)/2+2, int(y)/4, utf8.RuneCountInString(name)
		if ox < 0 {
			cx -= wd + 3
		}
		box := [4]int{cx, cy, cx + wd, cy + 1}
		if !v.free(box) {
			continue
		}
		v.occupied = append(v.occupied, box)
		c := glow(textBright, 0.75*clamp01((v.cam.z-1.6)/0.4))
		if a.calls[i].err {
			c = crimson
		}
		v.c.print(cx, cy, name, c)
		shown++
	}
}

func (v *view) free(b [4]int) bool {
	if b[0] < v.x0 || b[2] > v.x1 || b[1] < v.y0 || b[3] > v.y1 {
		return false
	}
	for _, o := range v.occupied {
		if b[0] < o[2]+1 && o[0] < b[2]+1 && b[1] < o[3] && o[1] < b[3] {
			return false
		}
	}
	return true
}

func (v *view) hud(st Status, full bool) {
	if !full {
		return
	}
	w := v.w
	x := v.c.print(1, 0, st.Mode, palette[1])
	x = v.c.print(x+2, 0, clock(st.Elapsed), textBright)
	x = v.c.print(x+2, 0, st.Extra, textDim)
	item := func(n, label string, c RGB) {
		x = v.c.print(x+3, 0, n, c)
		x = v.c.print(x+1, 0, label, textDim)
	}
	item(fmt.Sprintf("%d/%d", w.Active(), w.subagents()), "agents working", textBright)
	sum := w.totals()
	item(fmt.Sprint(sum.calls), "calls", textBright)
	item(human(sum.tokens), "tokens written", textBright)
	fc := textBright
	if sum.fails > 0 {
		fc = crimson
	}
	item(fmt.Sprint(sum.fails), "failures", fc)
	if n := len(w.clashes()); n > 0 {
		v.c.print(x+3, 0, count(n, "conflict"), yellow)
	}

	n := len(w.Ticker)
	for i := 0; i < tickerRows && i < n; i++ {
		t := w.Ticker[n-1-i]
		y, f := v.c.H-1-i, 1-float64(i)*0.3
		x := v.c.print(1, y, t.T.Local().Format("15:04:05"), glow(textDim, f))
		c, tc := t.Color, textBright
		if t.Err {
			c, tc = crimson, crimson
		} else if t.Warn {
			tc = yellow
		}
		x = v.c.print(x+1, y, trunc(t.Who, 18), glow(c, f))
		v.c.print(x+1, y, trunc(t.Text, max(0, v.c.W-x-2)), glow(tc, f))
	}
}

func trunc(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	if n < 1 {
		return ""
	}
	return string(r[:n-1]) + "…"
}

// scramble resolves text left to right out of noise.
func scramble(s string, t float64, seed int) string {
	const noise = "01<>/\\#%&*+=$x"
	r := []rune(s)
	for i := int(clamp01(t) * float64(len(r))); i < len(r); i++ {
		if r[i] != ' ' {
			r[i] = rune(noise[(i*7+seed*13)%len(noise)])
		}
	}
	return string(r)
}

// count is a number of things: 1 session, 2 sessions.
func count(n int, what string) string {
	if n != 1 {
		what += "s"
	}
	return fmt.Sprint(n, " ", what)
}

func human(n int) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(n)/1e6)
	case n >= 1000:
		return fmt.Sprintf("%.1fk", float64(n)/1e3)
	}
	return fmt.Sprint(n)
}

func clock(d time.Duration) string {
	s := int(math.Max(0, d.Seconds()))
	return fmt.Sprintf("%02d:%02d:%02d", s/3600, s/60%60, s%60)
}
