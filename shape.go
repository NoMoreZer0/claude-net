package main

import "math"

// Clusters come in several shapes and tints, so that agents can be told apart.
// Like a face, a shape means nothing by itself.
const (
	shapeBall   = iota // spokes to a sunflower ball
	shapeOrbits        // rings
	shapeStar          // straight arms
	shapeGalaxy        // curved arms
	shapeBunch         // small groups on stalks
	shapeMesh          // a dense lattice
	shapes
)

const bunchSize = 7

func arms(shape int) int {
	if shape == shapeGalaxy {
		return 3
	}
	return 7
}

// layoutCall places call i of about n in a unit disc.
func layoutCall(shape, i int, n float64) (x, y float64) {
	const golden = 2.399963
	polar := func(r, th float64) (float64, float64) { return math.Cos(th) * r, math.Sin(th) * r }
	f := float64(i)
	n = math.Max(n, f+1)
	switch shape {
	case shapeOrbits:
		// Ring k holds 6(k+1) calls, so k rings hold 3k(k+1).
		ring := math.Floor((math.Sqrt(9+12*f) - 3) / 6)
		rings := math.Max(1, math.Ceil((math.Sqrt(9+12*n)-3)/6))
		in := f - 3*ring*(ring+1)
		return polar((ring+1)/rings, in/(6*(ring+1))*2*math.Pi+ring*0.7)
	case shapeStar, shapeGalaxy:
		k := float64(arms(shape))
		r := (math.Floor(f/k) + 1) / math.Max(1, math.Ceil(n/k))
		th := math.Mod(f, k) / k * 2 * math.Pi
		if shape == shapeGalaxy {
			return polar(r, th+r*3.4)
		}
		// Uneven arms look grown, not drawn.
		return polar(r*(0.7+0.3*math.Abs(math.Sin(th*2.7+1))), th)
	case shapeBunch:
		g, in := math.Floor(f/bunchSize), math.Mod(f, bunchSize)
		gx, gy := polar(0.8*math.Sqrt((g+0.7)/math.Max(1, math.Ceil(n/bunchSize))), g*golden)
		if in == 0 {
			return gx, gy
		}
		dx, dy := polar(0.24, in/(bunchSize-1)*2*math.Pi+g)
		return gx + dx, gy + dy
	}
	return polar(math.Sqrt((f+0.6)/n), f*golden)
}

// linksOf lists the earlier calls that call i is drawn joined to; -1 is the hub.
func linksOf(shape, i int) []int {
	switch shape {
	case shapeOrbits:
		if i%6 == 0 {
			return []int{-1, i - 1}
		}
		return []int{i - 1}
	case shapeStar, shapeGalaxy:
		return []int{max(-1, i-arms(shape))}
	case shapeBunch:
		if i%bunchSize == 0 {
			return []int{-1}
		}
		return []int{i - i%bunchSize}
	case shapeMesh: // neighbours in a sunflower are 5, 8 and 13 calls apart
		return []int{max(-1, i-5), max(-1, i-8), max(-1, i-13)}
	}
	return []int{-1}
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
