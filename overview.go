package main

import (
	"errors"
	"io/fs"
	"math"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// The overview shows every project that has an open session as a tile with its
// map. One of them can grow to fill the screen, and works as if it was alone then.

const (
	minTileW, minTileH = 30, 9
	growTime           = 0.6 // seconds a tile takes to fill the screen
)

type overview struct {
	tiles []*tile
	pick  *tile
	cols  int // of the grid, from the last draw

	in   *tile   // the one that fills the screen, or is on its way there
	out  bool    // it is on its way back
	zoom float64 // how far it is: 0 at its place in the grid, 1 on the whole screen

	roster  roster
	found   chan []Session // from the search that is going on
	last    time.Time      // when the last one came back
	looked  bool           // one has come back
	pasting bool
}

// tile is a project in the overview.
type tile struct {
	dir    string      // of its logs
	open   int         // sessions
	p      *project    // nil until it is loaded
	load   chan loaded // while that goes on
	err    error       // why there is nothing, or nothing new
	polled time.Time

	c          *Canvas
	x, y, w, h int // where it was drawn last, 0 wide if it wasn't
}

func all(o options) error {
	if o.session != "" || o.repo != "" {
		return errors.New("claude-net all shows every project, so it takes no session and no -repo")
	}
	return loop(&overview{})
}

// tick moves everything on. While paused no project comes or goes.
func (v *overview) tick(_ string, dt, real float64) error {
	now := time.Now()
	if dt > 0 || !v.looked {
		v.look(now)
	}
	v.advance(now, dt, real)
	return nil
}

// look keeps an eye on which sessions are open.
func (v *overview) look(now time.Time) {
	select {
	case list := <-v.found:
		v.found, v.looked, v.last = nil, true, now
		v.update(list, now)
	default:
	}
	if v.found == nil && now.Sub(v.last) > time.Second {
		found := make(chan []Session, 1)
		v.found = found
		go func() { found <- v.roster.open(now, filesIn(projectsDir(), "*")...) }()
	}
}

// update brings the tiles in line with the sessions that are open now. They keep
// their order, and new ones go to the end.
func (v *overview) update(list []Session, now time.Time) {
	open := map[string][]Session{}
	for _, s := range list {
		dir := filepath.Dir(s.File)
		if !slices.ContainsFunc(v.tiles, func(t *tile) bool { return t.dir == dir }) {
			v.tiles = append(v.tiles, &tile{dir: dir})
		}
		open[dir] = append(open[dir], s)
	}
	at := max(0, slices.Index(v.tiles, v.pick))
	v.tiles = slices.DeleteFunc(v.tiles, func(t *tile) bool { return open[t.dir] == nil && t != v.in })
	if !slices.Contains(v.tiles, v.pick) {
		v.pick = nil
		if n := len(v.tiles); n > 0 {
			v.pick = v.tiles[min(at, n-1)]
		}
	}
	for _, t := range v.tiles {
		t.follow(open[t.dir], now)
	}
}

func (t *tile) follow(open []Session, now time.Time) {
	t.open = len(open)
	if t.p != nil {
		t.p.follow(open, now)
	} else if t.load == nil && (t.err == errUnasked || now.Sub(t.polled) >= patience) {
		t.load = load(options{}, "", open, now)
	}
}

// advance moves everything on. dt is 0 while paused.
func (v *overview) advance(now time.Time, dt, real float64) {
	for _, t := range v.tiles {
		t.advance(now, dt, real)
	}
	if v.out {
		if v.zoom -= real / growTime; v.zoom <= 0 {
			v.in, v.out = nil, false
		}
	} else if v.in != nil {
		v.zoom = math.Min(1, v.zoom+real/growTime)
	}
}

func (t *tile) advance(now time.Time, dt, real float64) {
	select {
	case got := <-t.load:
		t.load, t.p, t.err, t.polled = nil, got.p, got.err, now
	default:
	}
	if t.p == nil {
		return
	}
	if dt > 0 && now.Sub(t.polled) > 200*time.Millisecond {
		t.polled, t.err = now, t.p.poll(now)
	}
	t.p.w.Step(dt)
	t.p.u.advance(t.p.w, real)
}

// typing tells whether keys are text now.
func (v *overview) typing() bool {
	return v.pasting || v.in != nil && v.in.p.u.Writing
}

func (v *overview) handle(in input, width int) bool {
	if in.key == "paste" || in.key == "pasted" {
		v.pasting = in.key == "paste"
	}
	if in.key == "click" && v.in != nil && v.zoom < 1 {
		return true // nothing is where it will be
	}
	if v.in != nil && !v.out {
		w, u := v.in.p.w, v.in.p.u
		if in.key == "esc" && !v.typing() && u.selected(w) == nil {
			v.out = true // nothing is open or picked in there
			return true
		}
		return u.handle(in, w, width)
	}
	if v.pasting {
		return true
	}
	switch in.key {
	case "left", "h", "backtab", "wheelup":
		v.move(-1)
	case "right", "l", "tab", "wheeldown":
		v.move(1)
	case "up", "k":
		v.move(-v.cols)
	case "down", "j":
		v.move(v.cols)
	case "enter", "newline":
		v.enter(v.pick)
	case "click":
		for _, t := range v.tiles {
			if in.x >= t.x && in.x < t.x+t.w && in.y >= t.y && in.y < t.y+t.h {
				v.enter(t)
			}
		}
	default:
		return false
	}
	return true
}

func (v *overview) move(d int) {
	n, at := len(v.tiles), slices.Index(v.tiles, v.pick)
	to := at + d
	if d > 1 && to >= n && at/d < (n-1)/d { // down, and the last row is shorter
		to = n - 1
	}
	if to >= 0 && to < n {
		v.pick = v.tiles[to]
	}
}

func (v *overview) enter(t *tile) {
	if t == nil || t.p == nil {
		return
	}
	if t != v.in {
		v.zoom = 0
	}
	v.pick, v.in, v.out = t, t, false
}

// grid finds the columns and rows that make n tiles as large as possible. If
// there isn't room for all, the others go to further pages.
func grid(n, w, h int) (cols, rows int) {
	mostCols, mostRows := max(1, w/minTileW), max(1, h/minTileH)
	cols, rows = mostCols, mostRows
	best := 0
	for c := 1; c <= mostCols; c++ {
		r := max(1, (n+c-1)/c)
		size := min(w/c/2, h/r) // a cell is twice as tall as it is wide
		// Names need width, so more columns have to be worth it.
		if r <= mostRows && size*10 > best*11 {
			cols, rows, best = c, r, size
		}
	}
	return cols, rows
}

func (v *overview) draw(c *Canvas, paused bool) {
	if v.in != nil && v.zoom >= 1 {
		p := v.in.p
		st := p.status(time.Now())
		st.Extra = trunc(v.name(v.in), 24) + "  " + st.Extra
		if paused {
			st.Extra += "  PAUSED"
		}
		if v.in.err != nil {
			st.Extra += "  " + why(v.in.err)
		}
		draw(c, p.w, st, p.u)
		return
	}
	c.clear()
	top, bottom := 1, c.H-1
	if bottom-top < 4 {
		top, bottom = 0, c.H
	}
	cols, rows := grid(len(v.tiles), c.W, bottom-top)
	v.cols = cols
	from, shown := max(0, slices.Index(v.tiles, v.pick))/(cols*rows)*(cols*rows), 0
	for i, t := range v.tiles {
		if t.w = 0; i < from || i >= from+cols*rows {
			continue
		}
		shown++
		v.place(c, t, (i-from)%cols, (i-from)/cols, cols, rows, top, bottom)
		if t != v.in {
			v.paint(t, t.w, t.h, 0, c)
			c.paste(t.c, t.x, t.y)
		}
	}
	if top > 0 {
		v.head(c, paused)
		x := 1
		if more := len(v.tiles) - shown; more > 0 {
			x = c.print(x, bottom, count(more, "more project"), textBright) + 3
		}
		c.print(x, bottom, "←↑↓→ pick   enter fly in   esc back out   q quit", glow(textDim, 0.8))
	}
	if len(v.tiles) == 0 && v.looked {
		middle(c, "no open session: start claude in any folder")
	}
	if t := v.in; t != nil {
		if t.w == 0 { // its place is on another page
			t.x, t.y, t.h = c.W/2, c.H/2, 0
		}
		s := v.zoom * v.zoom * (3 - 2*v.zoom)
		on := func(from, to int) int { return int(math.Round(float64(from) + float64(to-from)*s)) }
		x, y := on(t.x, 0), on(t.y, 0)
		w, h := max(1, on(t.x+t.w, c.W)-x), max(1, on(t.y+t.h, c.H)-y)
		v.paint(t, w, h, s, c)
		c.paste(t.c, x, y)
		line := glow(palette[1], 0.5)
		for i := y; i < y+h; i++ {
			c.print(x-1, i, "│", line)
			c.print(x+w, i, "│", line)
		}
		c.print(x-1, y+h, "└"+strings.Repeat("─", w)+"┘", line)
	}
}

// place finds where a tile goes, and draws the lines to its neighbours.
func (v *overview) place(c *Canvas, t *tile, col, row, cols, rows, top, bottom int) {
	h := bottom - top
	t.x, t.y = col*c.W/cols, top+row*h/rows
	x1, y1 := (col+1)*c.W/cols, top+(row+1)*h/rows
	line := glow(textDim, 0.4)
	if row < rows-1 {
		y1--
		c.print(t.x, y1, strings.Repeat("─", x1-t.x), line)
	}
	if col < cols-1 {
		x1--
		for y := t.y; y < y1; y++ {
			c.print(x1, y, "│", line)
		}
		if row < rows-1 {
			c.print(x1, y1, "┼", line)
		}
	}
	t.w, t.h = x1-t.x, y1-t.y
}

// paint draws a tile on a canvas of its own, so that nothing lands outside. s is
// how far it has grown to the whole screen: the map glides to its place there.
func (v *overview) paint(t *tile, w, h int, s float64, screen *Canvas) {
	if t.c == nil || t.c.W != w || t.c.H != h {
		t.c = newCanvas(w, h)
	}
	c := t.c
	c.clear()
	if t.p != nil {
		x0, y1 := 0, h-int(math.Round(s*tickerRows))
		if t.p.u.listFits(screen.W, screen.H) {
			x0 = int(math.Round(s * listWidth))
		}
		m := look(c, t.p.w, t.p.u, min(x0, w-1), min(1, h-1), w, max(1, y1))
		m.small = true
		m.graph()
	} else if t.err == nil {
		middle(c, "loading…")
	} else if t.err == errUnasked {
		middle(c, t.err.Error())
	}
	v.title(c, t)
}

func middle(c *Canvas, text string) {
	c.print((c.W-utf8.RuneCountInString(text))/2, c.H/2, text, textDim)
}

// name is what to call a project: its folder, with the one above it if another
// one is called the same.
func (v *overview) name(t *tile) string {
	base := filepath.Base(t.folder())
	for _, o := range v.tiles {
		if o != t && filepath.Base(o.folder()) == base {
			base = filepath.Join(filepath.Base(filepath.Dir(t.folder())), base)
			break
		}
	}
	return clean(base)
}

func (t *tile) folder() string {
	if t.p == nil {
		return t.dir
	}
	return t.p.cwd
}

// why is an error without the path, which would take all the room.
func why(err error) string {
	var at *fs.PathError
	if errors.As(err, &at) {
		err = at.Err
	}
	return "can't read a log: " + clean(err.Error())
}

type note struct {
	text string
	col  RGB
}

// title says which project this is, and as much of what goes on there as fits.
func (v *overview) title(c *Canvas, t *tile) {
	x := c.print(0, 0, " "+trunc(v.name(t), max(12, c.W/2))+" ", textBright)
	for i := 0; i < min(x, c.W) && t == v.pick; i++ {
		c.text[i].inv, c.text[i].fg = true, palette[1]
	}
	x++
	if t.err != nil && t.err != errUnasked {
		c.print(x, 0, trunc(why(t.err), c.W-x), crimson)
		return
	}
	if t.p == nil {
		return
	}
	w := t.p.w
	notes := []note{{count(t.open, "session"), textDim}, {}, {"idle", textDim}, {}}
	if n := len(w.clashes()); n > 0 {
		notes[1] = note{count(n, "conflict"), yellow}
	}
	if n := w.Active(); n > 0 {
		notes[2] = note{human(n) + " working", textBright}
	} else if slices.ContainsFunc(w.mains(), func(a *Agent) bool { return !a.Idle && t.polled.Sub(a.LastEvent) <= staleAfter }) {
		notes[2] = note{"working", textBright}
	}
	if n := w.totals().fails; n > 0 {
		notes[3] = note{count(n, "failure"), crimson}
	}
	for _, drop := range []int{3, 0, 2, 1} { // what matters least first
		n := -3
		for _, a := range notes {
			if a.text != "" {
				n += utf8.RuneCountInString(a.text) + 3
			}
		}
		if x+n <= c.W {
			break
		}
		notes[drop].text = ""
	}
	first := true
	for _, a := range notes {
		if a.text == "" {
			continue
		}
		if !first {
			x = c.print(x, 0, " · ", textDim)
		}
		x, first = c.print(x, 0, a.text, a.col), false
	}
}

// head sums up all projects in the top line.
func (v *overview) head(c *Canvas, paused bool) {
	sessions, working, conflicts := 0, 0, 0
	for _, t := range v.tiles {
		sessions += t.open
		if t.p != nil {
			working += t.p.w.Active()
			conflicts += len(t.p.w.clashes())
		}
	}
	x := c.print(1, 0, "ALL", palette[1]) + 2
	if paused {
		x = c.print(x, 0, "PAUSED", textDim) + 2
	}
	for _, s := range []string{count(len(v.tiles), "project"), count(sessions, "session"), count(working, "agent") + " working"} {
		n, what, _ := strings.Cut(s, " ")
		x = c.print(c.print(x, 0, n, textBright), 0, " "+what, textDim) + 3
	}
	if conflicts > 0 {
		c.print(x, 0, count(conflicts, "conflict"), yellow)
	}
}
