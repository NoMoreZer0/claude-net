package main

import (
	"fmt"
	"math"
	"sort"
	"time"
	"unicode/utf8"
)

const (
	coreX, coreY = 0.52, 0.60
	tickerRows   = 3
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
	x0, x1   int // columns the graph may use
	sel      *Agent
	occupied [][4]int
}

func draw(c *Canvas, w *World, st Status, u *UI) {
	c.clear()
	top, bottom := 1, c.H-tickerRows
	if bottom-top < 6 {
		top, bottom = 0, c.H
	}
	v := &view{c: c, w: w, x1: c.W, sel: u.selected(w)}
	u.rows, u.hubs, u.logX, u.listEdge = map[int]string{}, nil, -1, 0
	list := top > 0 && c.W > listWidth+20 && u.listShown(c.W)
	if list {
		v.x0, u.listEdge = listWidth, listWidth
	}
	graph := true
	out, panelOf := u.panel(w)
	panelW := 0
	if out > 0 && panelOf != nil {
		panelW = c.W - v.x0
		if c.W >= minSplit {
			panelW = panelW * 45 / 100
		} else if out >= 1 {
			graph = false
		}
		u.logX = c.W - int(math.Round(float64(panelW)*out))
		if c.W >= minSplit {
			v.x1 = u.logX
		}
	}
	v.cam = u.camera(w)
	c.clip = [4]int{v.x0, top, v.x1, bottom}
	v.cx, v.cy = float64(v.x0+v.x1), float64(top+bottom)*2
	v.hw, v.hh = math.Max(1, float64(v.x1-v.x0)-1), float64(bottom-top)*2-1
	v.unit = math.Max(1, math.Min(v.hw, v.hh))
	w.Aspect = v.hw / math.Max(1, v.hh)

	if graph {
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
		if u.Open {
			v.callNames(v.sel)
		}
		for _, a := range append([]*Agent{w.Main}, w.Agents...) {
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
	for i, n := range r.Nodes {
		x, y := v.file(i)
		fs := v.w.files[i]
		if fs == nil || v.w.Now < fs.last {
			b := 0.62
			if n.Dir {
				b = 0.85
			}
			v.c.disc(lFile, x, y, 0, glow(grey, b))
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
		v.c.disc(lNode, x, y, size+heat*1.2, mix(glow(col, bright), RGB{255, 255, 255}, heat*0.8))
	}
}

// tether ties an agent to whoever launched it.
func (v *view) tether(a *Agent) {
	if a.State == Failed {
		return
	}
	x0, y0 := v.hub(a.Parent)
	x1, y1 := v.hub(a)
	b, gap := 0.5+0.5*v.decay(a.Born, 1), 1
	if a.State == Done {
		b, gap = 0.55+0.4*v.decay(a.EndedAt, 1.2), 2
	}
	v.c.line(lFan, x0, y0, x1, y1, gap, glow(a.Color, b*v.focus(a)))
}

func (v *view) cluster(a *Agent) {
	w := v.w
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
			v.c.line(lFan, hx, hy, x, y, gap, glow(col, b*focus))
		}
	}

	for i := range a.calls {
		cn := &a.calls[i]
		if w.Now < cn.born {
			continue
		}
		ox, oy := w.callPos(a, i)
		x, y := v.at(nx, ny, ox, oy)
		heat := v.decay(cn.born, 1.5)
		if a != w.Main {
			for _, l := range linksOf(a.shape, i) {
				lx, ly := hx, hy
				if l >= 0 && l < i {
					lox, loy := w.callPos(a, l)
					lx, ly = v.at(nx, ny, lox, loy)
				}
				v.c.line(lDust, lx, ly, x, y, 1, glow(col, (0.5+0.4*heat)*dim))
			}
		}
		c := glow(mix(col, RGB{255, 255, 255}, heat*0.7), dim*(0.75+0.25*heat))
		size := 0.0
		if cn.err {
			eh := v.decay(cn.errAt, 2)
			c = glow(crimson, dim*(0.65+0.35*eh))
			size = 1 + 2*eh
		} else if heat > 0.3 {
			size = 1
		}
		if v.cam.z > 1.6 && a != w.Main {
			size = math.Max(size, 1)
		}
		v.c.disc(lNode, x, y, size, c)
	}
	for i := range a.dust {
		d := &a.dust[i]
		if w.Now < d.born {
			continue
		}
		ox, oy := w.dustPos(a, d)
		x, y := v.at(nx, ny, ox, oy)
		v.c.dot(lDust, int(math.Round(x)), int(math.Round(y)), glow(col, dim*(0.5+0.4*v.decay(d.born, 1.5))))
	}

	flash := v.decay(a.Flash, 0.5)
	r := math.Min(1.2+math.Sqrt(float64(a.Tokens))/110, 3.6)*math.Sqrt(v.cam.z) + 1.5*flash
	v.c.disc(lHot, hx, hy, r, glow(mix(col, RGB{255, 255, 255}, 0.35+0.6*flash), math.Max(dim, flash)))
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
		x1, y1 = v.hub(p.agent.Parent)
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
	// Newest first: they win when space runs out. The main hub always gets one.
	var list []*Agent
	if v.sel != nil && v.sel != w.Main {
		list = append(list, v.sel)
	}
	list = append(list, w.Main)
	for i := len(w.Agents) - 1; i >= 0; i-- {
		if w.Agents[i] != v.sel {
			list = append(list, w.Agents[i])
		}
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
		if a.State != Working && w.Now-a.EndedAt > 4 && a != v.sel || w.Now < a.Born+travel*0.6 {
			continue
		}
		head, sub := a.Type, a.Tool+" "+a.Label
		if a != w.Main {
			head += " · " + a.Desc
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
		head, sub = trunc(head, 30), trunc(sub, 30)
		if age < 0.4 {
			sub = scramble(sub, age/0.4, int(w.Now*20))
		}
		wd := max(utf8.RuneCountInString(head), utf8.RuneCountInString(sub))
		x, y := v.hub(a)
		hx, hy := int(x)/2, int(y)/4
		rad := w.radius(a) * v.unit
		if a == w.Main {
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
	if b[0] < v.x0 || b[2] > v.x1 || b[1] < 1 || b[3] > v.c.H-tickerRows {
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
	item(fmt.Sprintf("%d/%d", w.Active(), len(w.Agents)), "agents working", textBright)
	item(fmt.Sprint(w.Calls), "calls", textBright)
	item(human(w.Tokens), "tokens written", textBright)
	fc := textBright
	if w.FailCnt > 0 {
		fc = crimson
	}
	item(fmt.Sprint(w.FailCnt), "failures", fc)

	n := len(w.Ticker)
	for i := 0; i < tickerRows && i < n; i++ {
		t := w.Ticker[n-1-i]
		y, f := v.c.H-1-i, 1-float64(i)*0.3
		x := v.c.print(1, y, t.T.Local().Format("15:04:05"), glow(textDim, f))
		c, tc := t.Color, textBright
		if t.Err {
			c, tc = crimson, crimson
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
