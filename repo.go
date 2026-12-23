package main

import (
	"bytes"
	"context"
	"io/fs"
	"math"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

const (
	maxCoreNodes = 900
	maxWalk      = 40000
	maxMentions  = 2500
	maxDepth     = 12 // folder levels drawn
)

// Repo is the project as a graph: files and folders laid out in a unit disc.
type Repo struct {
	Root  string
	Files int // before folders were collapsed
	Nodes []RepoNode
	Edges [][2]int // folder -> child
	Refs  [][2]int // file that mentions another file
	index map[string]int
}

type RepoNode struct {
	Path string // relative; "." is the root
	Dir  bool
	X, Y float64
}

var skipDirs = map[string]bool{
	"node_modules": true, "vendor": true, "dist": true, "build": true, "target": true,
	"__pycache__": true, "venv": true, "Library": true, "Pods": true,
}

func listFiles(root string) []string {
	// A project's own git settings can name programs for git to run. Looking at a
	// project must never run its code, so those are switched off.
	ctx, stop := context.WithTimeout(context.Background(), 10*time.Second)
	defer stop()
	cmd := exec.CommandContext(ctx, "git", "-c", "core.fsmonitor=false", "-c", "safe.bareRepository=explicit",
		"-C", root, "ls-files", "-co", "--exclude-standard", "-z")
	if out, err := cmd.Output(); err == nil {
		var files []string
		for _, f := range strings.Split(string(out), "\x00") {
			if f != "" && len(files) < maxWalk {
				files = append(files, f)
			}
		}
		return files
	}
	var files []string
	seen := 0
	filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if seen++; seen > maxWalk {
			return filepath.SkipAll
		}
		if err != nil {
			if d != nil && d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			if p != root && (skipDirs[d.Name()] || strings.HasPrefix(d.Name(), ".")) {
				return filepath.SkipDir
			}
			return nil
		}
		if rel, err := filepath.Rel(root, p); err == nil {
			files = append(files, rel)
		}
		return nil
	})
	return files
}

func loadRepo(root string) *Repo {
	r := buildRepo(root, listFiles(root))
	r.findMentions()
	r.layout()
	return r
}

// buildRepo makes the tree, folding deep folders into one node when the
// project is too large to draw.
func buildRepo(root string, files []string) *Repo {
	sort.Strings(files)
	r := &Repo{Root: root, Files: len(files), index: map[string]int{}}
	depth := 1
	seen := map[string]bool{}
	for d := 1; d <= maxDepth; d++ {
		deeper := false
		for _, f := range files {
			parts := strings.SplitN(f, "/", d+1)
			if len(parts) > d {
				deeper = true
			}
			if len(parts) >= d {
				seen[strings.Join(parts[:d], "/")] = true
			}
			if len(seen) > maxCoreNodes && d > 1 {
				break
			}
		}
		if len(seen) > maxCoreNodes && d > 1 {
			break
		}
		depth = d
		if !deeper {
			break
		}
	}
	r.add(".", true)
	for _, f := range files {
		parts := strings.Split(f, "/")
		parent := 0
		for i := 1; i <= min(depth, len(parts)); i++ {
			p := strings.Join(parts[:i], "/")
			n, ok := r.index[p]
			if !ok {
				if len(r.Nodes) > maxCoreNodes {
					break
				}
				n = r.add(p, i < len(parts))
				r.Edges = append(r.Edges, [2]int{parent, n})
			}
			parent = n
		}
	}
	return r
}

func (r *Repo) add(p string, dir bool) int {
	r.index[p] = len(r.Nodes)
	r.Nodes = append(r.Nodes, RepoNode{Path: p, Dir: dir})
	return len(r.Nodes) - 1
}

// Find maps an absolute path to its node. If the path itself has no node,
// near is the closest folder that does.
func (r *Repo) Find(abs string) (node, near int, ok bool) {
	rel, err := filepath.Rel(r.Root, abs)
	if err != nil || rel == ".." || strings.HasPrefix(rel, "../") {
		return -1, -1, false
	}
	if n, hit := r.index[rel]; hit {
		return n, n, true
	}
	for d := filepath.Dir(rel); ; d = filepath.Dir(d) {
		if n, hit := r.index[d]; hit {
			return -1, n, true
		}
		if d == "." || d == "/" {
			return -1, 0, true
		}
	}
}

// Grow adds a file that appeared during the session, beside its folder.
func (r *Repo) Grow(abs string, near int, rng *rand.Rand) int {
	rel, _ := filepath.Rel(r.Root, abs)
	n := r.add(rel, false)
	a := rng.Float64() * 2 * math.Pi
	r.Nodes[n].X = r.Nodes[near].X + math.Cos(a)*0.09
	r.Nodes[n].Y = r.Nodes[near].Y + math.Sin(a)*0.09
	r.Edges = append(r.Edges, [2]int{near, n})
	return n
}

var (
	reWord   = regexp.MustCompile(`[\w.\-]+`)
	reImport = regexp.MustCompile(`\b(import|require|from|include|use|extends|load|preload)\b`)
)

// findMentions links files that name each other: by file name anywhere, or by
// bare name on an import-like line. Ambiguous names are ignored.
func (r *Repo) findMentions() {
	names, stems := map[string]int{}, map[string]int{}
	put := func(m map[string]int, k string, i int) {
		if _, dup := m[k]; dup {
			i = -1
		}
		m[k] = i
	}
	for i, n := range r.Nodes {
		if n.Dir {
			continue
		}
		base := filepath.Base(n.Path)
		if strings.Contains(base, ".") {
			put(names, base, i)
		}
		if stem := strings.TrimSuffix(base, filepath.Ext(base)); len(stem) >= 3 {
			put(stems, stem, i)
		}
	}
	seen := map[[2]int]bool{}
	for i, n := range r.Nodes {
		if n.Dir {
			continue
		}
		p := filepath.Join(r.Root, n.Path)
		st, err := os.Lstat(p)
		if err != nil || !st.Mode().IsRegular() || st.Size() > 256<<10 {
			continue
		}
		data, err := os.ReadFile(p)
		if err != nil || bytes.IndexByte(data[:min(len(data), 1024)], 0) >= 0 {
			continue
		}
		for _, line := range bytes.Split(data, []byte("\n")) {
			if len(line) > 2000 {
				continue
			}
			imp := reImport.Match(line)
			for _, w := range reWord.FindAll(line, -1) {
				j, ok := names[string(w)]
				if !ok && imp {
					j, ok = stems[string(w)]
				}
				if !ok || j < 0 || j == i || seen[[2]int{i, j}] || seen[[2]int{j, i}] {
					continue
				}
				seen[[2]int{i, j}] = true
				r.Refs = append(r.Refs, [2]int{i, j})
				if len(r.Refs) >= maxMentions {
					return
				}
			}
		}
	}
}

// layout runs a force simulation once, up front. The core then never moves, so
// any motion on screen means something happened.
func (r *Repo) layout() {
	n := len(r.Nodes)
	if n < 2 {
		return
	}
	rng := rand.New(rand.NewSource(7))
	x, y := make([]float64, n), make([]float64, n)
	fx, fy := make([]float64, n), make([]float64, n)
	for i := range x {
		a, d := rng.Float64()*2*math.Pi, math.Sqrt(rng.Float64())
		x[i], y[i] = math.Cos(a)*d, math.Sin(a)*d
	}
	k := 1.2 / math.Sqrt(float64(n))
	const steps = 180
	for s := 0; s < steps; s++ {
		for i := range fx {
			fx[i], fy[i] = -x[i]*0.6*k*10, -y[i]*0.6*k*10
		}
		for i := 0; i < n; i++ {
			for j := i + 1; j < n; j++ {
				dx, dy := x[i]-x[j], y[i]-y[j]
				f := k * k / (dx*dx + dy*dy + 1e-5)
				fx[i] += dx * f
				fy[i] += dy * f
				fx[j] -= dx * f
				fy[j] -= dy * f
			}
		}
		pull := func(es [][2]int, w float64) {
			for _, e := range es {
				dx, dy := x[e[0]]-x[e[1]], y[e[0]]-y[e[1]]
				f := math.Hypot(dx, dy) / k * w
				fx[e[0]] -= dx * f
				fy[e[0]] -= dy * f
				fx[e[1]] += dx * f
				fy[e[1]] += dy * f
			}
		}
		pull(r.Edges, 1)
		pull(r.Refs, 0.05)
		limit := 0.1 * (1 - float64(s)/steps)
		for i := range x {
			if d := math.Hypot(fx[i], fy[i]); d > 0 {
				m := math.Min(d, limit) / d
				x[i] += fx[i] * m
				y[i] += fy[i] * m
			}
		}
	}
	var cx, cy float64
	for i := range x {
		cx += x[i] / float64(n)
		cy += y[i] / float64(n)
	}
	rad := make([]float64, n)
	for i := range x {
		rad[i] = math.Hypot(x[i]-cx, y[i]-cy)
	}
	sorted := append([]float64(nil), rad...)
	sort.Float64s(sorted)
	scale := math.Max(sorted[(n-1)*95/100], 1e-6)
	for i := range x {
		m := 1 / scale
		if v := rad[i] / scale; v > 1.15 {
			m *= 1.15 / v
		}
		r.Nodes[i].X, r.Nodes[i].Y = (x[i]-cx)*m, (y[i]-cy)*m
	}
}
