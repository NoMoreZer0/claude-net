package main

import (
	"hash/fnv"
	"math"
	"strings"
)

// Every agent type has a shape, so that a tester can be told from a developer
// at a glance. A shape is a frame that moves, with the agent's calls on it.
// Its coordinates lie in a unit disc around the hub, y pointing down.
const (
	shapeRadar   = iota // arcs swept by a beam
	shapeCircuit        // a chip with right-angled traces
	shapeJelly          // a dome trailing threads
	shapeCrystal        // hexagons turning against each other
	shapeHelix          // two twisted strands
	shapeGlobe          // a wireframe sphere
	shapes
	shapeBall = shapes // the main session: a plain ball of dots
)

// shapeWords says which types get which shape; the first match wins.
var shapeWords = []struct {
	shape int
	words string
}{
	{shapeRadar, "test qa review audit security verif check"},
	{shapeJelly, "artist art front ui animat"},
	{shapeCrystal, "design plan architect"},
	{shapeHelix, "writ doc compos music audio sound"},
	{shapeGlobe, "explor research search fetch guide"},
	{shapeCircuit, "dev engineer cod build backend data ops"},
}

// wantedShape is the shape that suits a type by its name.
func wantedShape(typ string) int {
	parts := strings.FieldsFunc(strings.ToLower(typ), func(r rune) bool { return r < 'a' || r > 'z' })
	for _, s := range shapeWords {
		for _, word := range strings.Fields(s.words) {
			for _, p := range parts {
				if p == word || len(word) > 2 && strings.HasPrefix(p, word) {
					return s.shape
				}
			}
		}
	}
	h := fnv.New32a()
	h.Write([]byte(typ))
	return int(h.Sum32() % shapes)
}

// shapeFor gives a type its shape, or a free one if another type has that.
func (w *World) shapeFor(typ string) int {
	if s, ok := w.shapes[typ]; ok {
		return s
	}
	taken := map[int]bool{}
	for _, s := range w.shapes {
		taken[s] = true
	}
	want := wantedShape(typ)
	s := want
	for i := 0; i < shapes; i++ {
		if k := (want + i) % shapes; !taken[k] {
			s = k
			break
		}
	}
	w.shapes[typ] = s
	return s
}

// form is what a shape is drawn from.
type form struct {
	shape int
	n     float64 // calls, growing smoothly
	ph    float64 // how far it has moved
	vary  float64 // 0 to 1, different for each agent
}

const (
	lanes   = 12
	threads = 7
	perHex  = 9 // calls in the innermost hexagon
)

func polar(r, th float64) (float64, float64) { return math.Cos(th) * r, math.Sin(th) * r }

// noise is a fixed random number from 0 to 1 for each x.
func noise(x float64) float64 {
	n := math.Sin(x*12.9898) * 43758.5453
	return n - math.Floor(n)
}

// steps rounds up, but glides from one number to the next.
func steps(x float64) float64 {
	f := math.Floor(x)
	return math.Max(1, f+math.Min(1, (x-f)*4))
}

// call places call i, and says how brightly it is lit, from 0 to 1.
func (f form) call(i int) (x, y, light float64) {
	const golden = 2.399963
	k := float64(i)
	f.n = math.Max(f.n, k+1)
	switch f.shape {
	case shapeRadar:
		r, th := 0.2+0.76*math.Sqrt((k+0.6)/f.n), k*golden
		x, y = polar(r, th)
		behind := math.Mod(math.Mod(f.ph*1.6-th, 2*math.Pi)+2*math.Pi, 2*math.Pi)
		return x, y, 0.25 + 0.75*math.Exp(-behind/1.3)
	case shapeCircuit, shapeJelly:
		x, y = f.along(i, 1)
		return x, y, 0.8
	case shapeCrystal:
		ring := math.Floor((math.Sqrt(1+8*k/perHex) - 1) / 2)
		in := k - perHex*ring*(ring+1)/2
		x, y = f.hexagon(ring, in/(perHex*(ring+1))*6)
		return x, y, 0.8
	case shapeHelix:
		pair := math.Floor(k / 2)
		return f.strand((pair+0.5)/math.Max(3, f.n/2)*2-1, i%2)
	case shapeGlobe:
		lat := 1 - 2*(k+0.5)/f.n
		return f.sphere(lat, k*golden)
	}
	x, y = polar(math.Sqrt((k+0.6)/f.n), k*golden)
	return x, y, 0.8
}

// along is a point on the way from the hub (0) to call i (1).
func (f form) along(i int, u float64) (x, y float64) {
	f.n = math.Max(f.n, float64(i)+1)
	switch f.shape {
	case shapeCircuit:
		return f.lane(i%lanes, u*(float64(i/lanes)+1)/steps(math.Ceil(f.n)/lanes))
	case shapeJelly:
		x, y = f.thread(i%threads, u*(float64(i/threads)+1)/steps(math.Ceil(f.n)/threads))
		in := math.Min(1, u/0.3)
		return x * in, y * in
	}
	x, y, _ = f.call(i)
	return x * u, y * u
}

// lane is a point on a trace of the chip, s of the way to its end.
func (f form) lane(j int, s float64) (x, y float64) {
	b1, b2 := 0.32+0.08*f.vary, 0.6+0.12*noise(float64(j)+f.vary*9)
	var p [][2]float64
	switch j / 4 {
	case 0:
		p = [][2]float64{{0.12, 0}, {b2 - 0.05, 0}, {b2 - 0.05, 0.16}, {0.97, 0.16}}
	default:
		p = [][2]float64{{0.12, 0.1}, {b1, 0.1}, {b1, 0.3}, {b2, 0.3}, {b2, 0.54}, {0.82, 0.54}}
		if j/4 == 2 {
			for i := range p {
				p[i][1] = -p[i][1]
			}
		}
	}
	total := 0.0
	for i := 1; i < len(p); i++ {
		total += math.Abs(p[i][0]-p[i-1][0]) + math.Abs(p[i][1]-p[i-1][1])
	}
	left := clamp01(s) * total
	x, y = p[len(p)-1][0], p[len(p)-1][1]
	for i := 1; i < len(p); i++ {
		d := math.Abs(p[i][0]-p[i-1][0]) + math.Abs(p[i][1]-p[i-1][1])
		if left <= d {
			t := left / d
			x, y = p[i-1][0]+(p[i][0]-p[i-1][0])*t, p[i-1][1]+(p[i][1]-p[i-1][1])*t
			break
		}
		left -= d
	}
	for ; j%4 > 0; j-- { // a quarter turn for each side
		x, y = -y, x
	}
	return x, y
}

// thread is a point on a thread of the jellyfish, d of the way down.
func (f form) thread(j int, d float64) (x, y float64) {
	at := float64([threads]int{3, 1, 5, 0, 6, 2, 4}[j%threads]) // spread from the middle
	x = (at/3 - 1) * 0.56
	long := (math.Sqrt(1-x*x) - 0.14) * (0.72 + 0.28*noise(at+f.vary*5))
	return x + 0.13*d*math.Sin(f.ph*2.2-d*4+at*0.9), 0.14 + d*long
}

// hexagon is a point on layer ring, p being its place on the six sides.
func (f form) hexagon(ring, p float64) (x, y float64) {
	layers := steps((math.Sqrt(1+8*math.Max(1, f.n)/perHex) - 1) / 2)
	r := math.Min(1, (ring+1)/layers)
	if layers < 2 {
		r *= 0.85
	}
	turn := f.ph * 0.6 / (ring + 1)
	if int(ring)%2 == 1 {
		turn = -turn
	}
	side := math.Floor(p)
	x0, y0 := polar(r, side*math.Pi/3+turn)
	x1, y1 := polar(r, (side+1)*math.Pi/3+turn)
	return x0 + (x1-x0)*(p-side), y0 + (y1-y0)*(p-side)
}

// strand is a point on one side of the helix, u running from -1 to 1.
func (f form) strand(u float64, side int) (x, y, light float64) {
	sin, cos := math.Sincos(u*math.Pi*(1.3+0.7*f.vary) + f.ph*1.4 + float64(side)*math.Pi)
	return u * 0.92, sin * 0.36, 0.5 + 0.5*cos
}

// sphere is a point on the globe, which spins and leans towards us.
func (f form) sphere(lat, lon float64) (x, y, light float64) {
	r := math.Sqrt(math.Max(0, 1-lat*lat))
	sin, cos := math.Sincos(lon + f.ph*0.7)
	x, y, z := r*cos, lat, r*sin
	ls, lc := math.Sincos(0.3 + 0.35*f.vary)
	return x * 0.96, (y*lc - z*ls) * 0.96, 0.5 + 0.5*(z*lc+y*ls)
}

// frame draws what makes the shape recognisable, however few calls it has.
func (f form) frame(live bool, line func(x0, y0, x1, y1, light float64)) {
	curve := func(n int, at func(t float64) (x, y, light float64)) {
		x0, y0, l0 := at(0)
		for i := 1; i <= n; i++ {
			x1, y1, l1 := at(float64(i) / float64(n))
			line(x0, y0, x1, y1, (l0+l1)/2)
			x0, y0, l0 = x1, y1, l1
		}
	}
	switch f.shape {
	case shapeRadar:
		for ring := 1.0; ring <= 3; ring++ {
			from, long := noise(ring+f.vary*7)*2*math.Pi, 4.0+1.4*noise(ring*3+f.vary)
			curve(22, func(t float64) (float64, float64, float64) {
				x, y := polar(ring/3*0.98, from+long*t)
				return x, y, 0.35 + 0.2*ring/3
			})
		}
		if live {
			for k := 0.0; k < 5; k++ {
				x, y := polar(0.96, f.ph*1.6-k*0.09)
				line(0, 0, x, y, 1-k*0.2)
			}
		}
	case shapeCircuit:
		for j := 0; j < lanes; j++ {
			curve(36, func(t float64) (float64, float64, float64) {
				x, y := f.lane(j, t)
				return x, y, 0.55
			})
		}
	case shapeJelly:
		wide := 1 + 0.08*math.Sin(f.ph*2.6)
		for _, rib := range []float64{1, 0.45} {
			curve(24, func(t float64) (float64, float64, float64) {
				sin, cos := math.Sincos(t * math.Pi)
				return cos * 0.68 * wide * rib, 0.14 - 0.86*sin/wide, 0.35 + 0.55*rib*rib
			})
		}
		curve(30, func(t float64) (float64, float64, float64) {
			return (2*t - 1) * 0.68 * wide, 0.14 + 0.07*math.Abs(math.Sin(t*5*math.Pi)), 0.85
		})
		for j := 0; j < threads; j++ {
			curve(10, func(t float64) (float64, float64, float64) {
				x, y := f.thread(j, t)
				return x, y, 0.6 - 0.35*t
			})
		}
	case shapeCrystal:
		layers := math.Ceil((math.Sqrt(1+8*math.Max(1, f.n)/perHex) - 1) / 2)
		for ring := 0.0; ring < layers; ring++ {
			for side := 0.0; side < 6; side++ {
				x0, y0 := f.hexagon(ring, side)
				x1, y1 := f.hexagon(ring, side+0.9999)
				line(x0, y0, x1, y1, 0.75)
				if ring == 0 {
					line(0, 0, x0, y0, 0.4)
				}
			}
		}
	case shapeHelix:
		for side := 0; side < 2; side++ {
			curve(32, func(t float64) (float64, float64, float64) { return f.strand(2*t-1, side) })
		}
		rungs := math.Floor(math.Min(6+f.n/6, 13))
		for i := 0.0; i < rungs; i++ {
			u := (i+0.5)/rungs*2 - 1
			x0, y0, _ := f.strand(u, 0)
			x1, y1, _ := f.strand(u, 1)
			line(x0, y0, x1, y1, 0.35)
		}
	case shapeGlobe:
		for _, lat := range []float64{-0.6, 0, 0.6} {
			curve(24, func(t float64) (float64, float64, float64) { return f.sphere(lat, t*2*math.Pi) })
		}
		for k := 0.0; k < 3; k++ {
			curve(24, func(t float64) (float64, float64, float64) {
				sin, cos := math.Sincos(t * 2 * math.Pi)
				lon := k * math.Pi / 3
				if cos < 0 {
					lon += math.Pi
				}
				return f.sphere(sin, lon)
			})
		}
	}
}

// inHub tells whether a dot belongs to the hub of a shape with radius r.
func inHub(shape int, x, y, r float64) bool {
	d, big := math.Hypot(x, y), r >= 2.5
	switch shape {
	case shapeRadar: // a target
		return d <= r && (!big || d <= r*0.4 || d >= r*0.75)
	case shapeCircuit: // a chip, with a notch
		return math.Max(math.Abs(x), math.Abs(y)) <= r*0.9 && !(big && y < -r*0.4 && math.Abs(x) < r*0.25)
	case shapeCrystal: // a diamond
		return math.Abs(x)+math.Abs(y) <= r*1.35
	case shapeHelix: // an eye
		lid := 0.85 * r * (1 - x*x/(r*r*2.2))
		return math.Abs(y) <= lid && !(big && d > r*0.35 && d < r*0.6)
	case shapeGlobe: // a ringed planet
		return d <= r*0.75 || math.Abs(y) <= 0.5 && math.Abs(x) <= r*1.5
	}
	return d <= r
}

// tint shifts a colour's hue by some degrees.
func tint(c RGB, deg float64) RGB {
	r, g, b := float64(c.R)/255, float64(c.G)/255, float64(c.B)/255
	hi, lo := math.Max(r, math.Max(g, b)), math.Min(r, math.Min(g, b))
	d := hi - lo
	if d == 0 {
		return c
	}
	var h float64
	switch hi {
	case r:
		h = (g - b) / d
	case g:
		h = 2 + (b-r)/d
	default:
		h = 4 + (r-g)/d
	}
	h = math.Mod(h+deg/60+12, 6)
	ch := func(k float64) uint8 {
		t := math.Mod(k+h, 6)
		return uint8(math.Round(255 * (hi - d*clamp01(math.Min(t, 4-t)))))
	}
	return RGB{ch(5), ch(3), ch(1)}
}
