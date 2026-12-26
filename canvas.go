package main

import (
	"fmt"
	"math"
	"strings"
)

type RGB struct{ R, G, B uint8 }

var (
	background = RGB{6, 8, 12}
	mainColor  = RGB{235, 240, 250}
	crimson    = RGB{255, 38, 72}  // reserved for failures
	orange     = RGB{255, 145, 35} // what an agent is doing
	yellow     = RGB{255, 214, 60} // two agents at one file
	textDim    = RGB{105, 116, 135}
	textBright = RGB{200, 210, 225}
	palette    = []RGB{
		{172, 92, 255}, {0, 214, 200}, {182, 235, 40}, {64, 132, 255},
		{255, 92, 200}, {255, 214, 60}, {90, 220, 255}, {255, 150, 130},
	}
)

// mix blends a towards b.
func mix(a, b RGB, t float64) RGB {
	t = clamp01(t)
	f := func(x, y uint8) uint8 { return uint8(math.Round(float64(x) + (float64(y)-float64(x))*t)) }
	return RGB{f(a.R, b.R), f(a.G, b.G), f(a.B, b.B)}
}

// glow is a colour at some brightness against the background.
func glow(c RGB, v float64) RGB { return mix(background, c, v) }

// strength ranks colours that compete for a cell. It treats all hues alike;
// perceived brightness would let green win nearly everywhere.
func (c RGB) strength() uint8 { return max(c.R, c.G, c.B) }

// Layers, lowest to highest priority. A terminal cell has one colour for its
// 2x4 braille dots, so the top layer present in a cell owns it.
const (
	lSkeleton = iota
	lFan
	lFile
	lDust
	lNode
	lHot
	layers
)

type cell struct {
	r      rune
	fg     RGB
	isText bool
	inv    bool // swapped colours, for the text cursor
}

type Canvas struct {
	W, H int // cells
	bits [layers][]uint8
	cols [layers][]RGB
	text []cell
	prev []cell
	clip [4]int // cells that dots may touch: left, top, right, bottom
}

func newCanvas(w, h int) *Canvas {
	c := &Canvas{W: w, H: h, text: make([]cell, w*h), clip: [4]int{0, 0, w, h}}
	for i := range c.bits {
		c.bits[i] = make([]uint8, w*h)
		c.cols[i] = make([]RGB, w*h)
	}
	return c
}

func (c *Canvas) clear() {
	for i := range c.bits {
		clear(c.bits[i])
		clear(c.cols[i])
	}
	clear(c.text)
	c.clip = [4]int{0, 0, c.W, c.H}
}

var brailleBit = [4][2]uint8{{0x01, 0x08}, {0x02, 0x10}, {0x04, 0x20}, {0x40, 0x80}}

func (c *Canvas) dot(layer, x, y int, col RGB) {
	if x < c.clip[0]*2 || y < c.clip[1]*4 || x >= c.clip[2]*2 || y >= c.clip[3]*4 {
		return
	}
	i := y/4*c.W + x/2
	c.bits[layer][i] |= brailleBit[y%4][x%2]
	if col.strength() > c.cols[layer][i].strength() {
		c.cols[layer][i] = col
	}
}

// line draws every gap-th dot between two points. The first dot is offset by
// where the line ends, so that dotted lines in a fan don't align into bars.
func (c *Canvas) line(layer int, x0, y0, x1, y1 float64, gap int, col RGB) {
	n := int(math.Max(math.Abs(x1-x0), math.Abs(y1-y0)))
	if n > 20000 {
		return
	}
	phase := int(uint32(int(x1)*73+int(y1)*151+int(x0)*37) % uint32(gap))
	for i := phase; i <= n; i += gap {
		t := 0.0
		if n > 0 {
			t = float64(i) / float64(n)
		}
		c.dot(layer, int(math.Round(x0+(x1-x0)*t)), int(math.Round(y0+(y1-y0)*t)), col)
	}
}

func (c *Canvas) disc(layer int, x, y, r float64, col RGB) {
	for dy := -math.Ceil(r); dy <= math.Ceil(r); dy++ {
		for dx := -math.Ceil(r); dx <= math.Ceil(r); dx++ {
			if dx*dx+dy*dy <= r*r {
				c.dot(layer, int(math.Round(x+dx)), int(math.Round(y+dy)), col)
			}
		}
	}
}

func (c *Canvas) ring(layer int, x, y, r float64, col RGB) {
	n := int(r*4) + 6
	for i := 0; i < n; i++ {
		a := float64(i) / float64(n) * 2 * math.Pi
		c.dot(layer, int(math.Round(x+math.Cos(a)*r)), int(math.Round(y+math.Sin(a)*r)), col)
	}
}

// oneCell reports whether a character takes exactly one cell and can't control
// the terminal. Log text is cleaned earlier; this is the last line of defence.
func oneCell(r rune) bool {
	switch {
	case r < 0x20 || (r >= 0x7f && r < 0xa0) || r == 0xad:
		return false
	case (r >= 0x300 && r < 0x370) || (r >= 0x483 && r <= 0x489):
		return false
	case r < 0x530:
		return true
	}
	return r >= 0x2010 && r <= 0x2027 || r == '›' || r >= 0x2190 && r <= 0x21ff || r >= 0x2500 && r <= 0x28ff
}

func (c *Canvas) print(x, y int, s string, col RGB) int {
	for _, r := range s {
		if !oneCell(r) {
			r = '·'
		}
		if x >= 0 && x < c.W && y >= 0 && y < c.H {
			c.text[y*c.W+x] = cell{r: r, fg: col, isText: true}
		}
		x++
	}
	return x
}

// paste puts a smaller canvas on this one, over what is there.
func (c *Canvas) paste(o *Canvas, x, y int) {
	for row := 0; row < o.H; row++ {
		from, to := row*o.W, (y+row)*c.W+x
		for l := range c.bits {
			copy(c.bits[l][to:to+o.W], o.bits[l][from:])
			copy(c.cols[l][to:to+o.W], o.cols[l][from:])
		}
		copy(c.text[to:to+o.W], o.text[from:])
	}
}

func (c *Canvas) at(i int) cell {
	if c.text[i].isText {
		return c.text[i]
	}
	for l := layers - 1; l >= 0; l-- {
		if b := c.bits[l][i]; b != 0 {
			return cell{r: 0x2800 + rune(b), fg: c.cols[l][i]}
		}
	}
	return cell{r: ' '}
}

// flush returns the escape codes that update the terminal, redrawing only the
// cells that changed since the last flush.
func (c *Canvas) flush() string {
	var b strings.Builder
	full := c.prev == nil
	if full {
		c.prev = make([]cell, c.W*c.H)
	}
	fmt.Fprintf(&b, "\x1b[?2026h\x1b[48;2;%d;%d;%dm", background.R, background.G, background.B)
	cx, cy := -1, -1
	var fg RGB
	hasFg := false
	for y := 0; y < c.H; y++ {
		for x := 0; x < c.W; x++ {
			i := y*c.W + x
			n := c.at(i)
			if !full && n == c.prev[i] {
				continue
			}
			c.prev[i] = n
			if cx != x || cy != y {
				fmt.Fprintf(&b, "\x1b[%d;%dH", y+1, x+1)
			}
			if (n.r != ' ' || n.inv) && (!hasFg || fg != n.fg) {
				fmt.Fprintf(&b, "\x1b[38;2;%d;%d;%dm", n.fg.R, n.fg.G, n.fg.B)
				fg, hasFg = n.fg, true
			}
			if n.inv {
				b.WriteString("\x1b[7m" + string(n.r) + "\x1b[27m")
			} else {
				b.WriteRune(n.r)
			}
			cx, cy = x+1, y
		}
	}
	b.WriteString("\x1b[0m\x1b[?2026l")
	return b.String()
}
