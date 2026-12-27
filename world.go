package main

import (
	"math"
	"math/rand"
	"slices"
	"time"
)

const (
	longAgo   = -1e6 // birth time of things that skip their animation
	maxDust   = 260  // per agent
	travel    = 0.9  // seconds a new hub takes to reach the rim
	reportFor = 0.9
	failFor   = 1.4
)

type State int

const (
	Working State = iota
	Done
	Failed
)

// callNode is one tool call in an agent's cluster.
type callNode struct {
	name  string
	born  float64
	err   bool
	errAt float64
	done  bool // its result is in
}

// totals are the numbers in the header.
type totals struct{ calls, tokens, fails int }

type dust struct {
	call   int // index into calls, or -1 for the hub (tokens written)
	dx, dy float64
	born   float64
}

// fan is the line from an agent to a project file it touched.
type fan struct {
	file int
	last float64
	seq  int // order of the latest touch
}

type Agent struct {
	ID, Type, Desc string
	Session        string // whose agent it is
	Parent         *Agent // nil for a main session
	Color          RGB
	NX, NY         float64 // rim position, -1..1 on both axes
	Born           float64
	State          State
	Idle           bool // main session only: waiting for the user
	EndedAt        float64
	Flash          float64
	Tokens         int
	Tool, Label    string
	LabelAt        float64
	LastEvent      time.Time
	Started        time.Time
	Active         time.Time // when it was last given work
	Log            []logEntry

	calls   []callNode
	shape   int
	phase   float64 // the shape moves while its agent works
	tilt    float64
	vary    float64
	open    []int   // calls that may still be running
	since   float64 // time of the latest event
	wroteAt float64 // time of the latest text
	dust    []dust
	fans    map[int]*fan
	touches int
	size    float64 // smoothed call count, so growth is gradual
	tokRest int

	title string    // main sessions only
	began time.Time // main sessions only: the first there is in its logs
	sum   totals    // main sessions only; includes its agents, also deleted ones
	crew  []*Agent  // agents that left the picture with their main session
	ended bool      // as its log has it; State goes by the clock as well
	rev   int       // counts changes to what is already in Log

	leaving bool    // deleted, and falling apart
	left    float64 // seconds into that; negative while it waits its turn
	gone    bool    // deleted, no longer in Agents
}

type fileState struct {
	last   float64
	color  RGB
	agents map[*Agent]bool
}

type pulse struct {
	agent *Agent
	file  int // target file, or -1 for the agent's parent (report packets)
	start float64
	dur   float64

	inbound bool // from the parent instead of to it
}

type tick struct {
	T     time.Time
	Who   string
	Text  string
	Color RGB
	Err   bool
	Warn  bool
}

// logEntry is one step of an agent's history, shown when it is opened.
type logEntry struct {
	T    time.Time
	Kind Kind // EvPrompt, EvText, EvCall, EvFail, EvFinish, EvMail or EvConflict
	Text string
}

type callRef struct {
	agent   *Agent
	idx     int
	changes []change
}

// World holds what is on screen. Positions are functions of time, not of
// integrated physics, so nothing drifts and history can be loaded instantly.
type World struct {
	Now    float64
	Aspect float64
	Repo   *Repo
	Main   *Agent
	Agents []*Agent // excludes Main, in spawn order
	Ticker []tick

	Last time.Time

	byID   map[string]*Agent
	byCall map[string]*Agent // launching call -> agent
	calls  map[string]callRef
	files  map[int]*fileState
	pulses []pulse
	colors map[string]RGB
	shapes map[string]int // by agent type
	room   float64        // size of clusters; less when there are many
	rng    *rand.Rand

	sessions map[string]*Agent // main hubs by session
	arriving bool              // see arrive
	apart    float64           // 0 when Main is in the middle, 1 when it is on the rim, like the others

	changes   map[string][]lastChange // by path, the latest at the end
	conflicts []*conflict             // in the order they were found
}

func newWorld(repo *Repo) *World {
	w := &World{
		Aspect: 2, Repo: repo,
		byID: map[string]*Agent{}, byCall: map[string]*Agent{}, calls: map[string]callRef{},
		files: map[int]*fileState{}, colors: map[string]RGB{}, shapes: map[string]int{}, room: 1, rng: rand.New(rand.NewSource(1)),
		changes: map[string][]lastChange{}, sessions: map[string]*Agent{},
	}
	w.Main = newMain("", mainColor)
	w.byID[""] = w.Main
	return w
}

// Apply feeds one event in. With instant set it lands fully settled, which is
// how history is loaded.
func (w *World) Apply(e Event, instant bool) {
	now := w.Now
	if instant {
		now = longAgo
	}
	if e.Kind == EvTitle {
		w.mainOf(e.Session, now).title = e.Text
		return
	}
	if e.T.After(w.Last) {
		w.Last = e.T
	}
	if m := w.mainOf(e.Session, now); m.began.IsZero() {
		m.began = e.T
	}

	if e.Kind == EvSpawn {
		w.spawn(e, now)
		return
	}
	a := w.byID[e.Agent]
	if e.Agent == "" {
		a = w.mainOf(e.Session, now)
	}
	if e.Kind == EvFail && e.CallID != "" {
		a = w.byCall[e.CallID]
	}
	if a == nil {
		return // e.g. a background shell
	}
	w.resume(a.main())
	if e.T.Sub(a.LastEvent) > staleAfter { // so long that it counted as finished
		a.Active = e.T
	}
	a.LastEvent, a.since = e.T, w.Now
	if a.Started.IsZero() {
		a.Started = e.T
	}
	a.Idle = e.Kind == EvIdle
	if e.Kind == EvIdle || e.Kind == EvPrompt { // interrupted calls never get a result
		for _, i := range a.open {
			a.calls[i].done = true
		}
		a.open = nil
	}
	// A session is at work once it is told something. An agent's log doesn't say
	// when that was, so it counts from its first call, as does a session that was
	// woken by something else.
	told := a.Parent == nil && (e.Kind == EvPrompt && !e.Recap || e.Kind == EvMail)
	if a.ended && (told || e.Kind == EvCall) {
		a.Active, a.ended = e.T, false
	}
	record := func(k Kind, text string) {
		if text != "" {
			a.Log = append(a.Log, logEntry{e.T, k, text})
		}
	}

	switch e.Kind {
	case EvPrompt:
		record(EvPrompt, e.Text)
		if a.Parent == nil { // an agent's task is already announced by its launch
			a.Flash = now
			w.say(e.T, a, "prompt "+e.Label, false)
		}

	case EvIdle:
		a.ended = true

	case EvMail:
		record(EvMail, e.Text)

	case EvText:
		record(EvText, e.Text)
		a.wroteAt = now

	case EvTokens:
		a.Tokens += e.Tokens
		a.main().sum.tokens += e.Tokens
		a.tokRest += e.Tokens
		n := a.tokRest / 400
		a.tokRest %= 400
		w.puff(a, -1, min(n, 12), now)

	case EvCall:
		if a.State != Working { // a finished agent was sent more work
			a.State = Working
			a.Flash = now
			w.restore(a)
		}
		a.main().sum.calls++
		record(EvCall, e.Tool+" "+e.Label)
		a.Tool, a.Label, a.LabelAt = e.Tool, e.Label, now
		idx := len(a.calls)
		a.calls = append(a.calls, callNode{name: e.Tool + " " + e.Label, born: now})
		w.calls[e.CallID] = callRef{a, idx, e.Changes}
		a.open = append(a.open, idx)
		hits := 0
		for _, p := range e.Paths {
			f, ok := w.nodeFor(p, e.Explicit)
			if !ok {
				continue
			}
			w.touch(a, f, now, instant)
			if hits++; hits >= 12 {
				break
			}
		}
		w.say(e.T, a, e.Tool+" "+e.Label, false)

	case EvResult:
		ref, ok := w.calls[e.CallID]
		if !ok {
			return
		}
		delete(w.calls, e.CallID)
		ref.agent.calls[ref.idx].done = true
		ref.agent.open = slices.DeleteFunc(ref.agent.open, func(i int) bool { return i == ref.idx })
		if e.Lines > 0 {
			w.puff(ref.agent, ref.idx, min(1+e.Lines/25, 24), now)
		}
		if e.Err {
			c := &ref.agent.calls[ref.idx]
			c.err, c.errAt = true, now
			ref.agent.main().sum.fails++
			record(EvFail, "failed: "+e.Text)
			w.say(e.T, a, "tool call failed", true)
		}
		for _, c := range ref.changes {
			if e.Ran && !(e.Err && c.sure) {
				w.changed(ref.agent, c, e.T)
			}
		}

	case EvFinish:
		a.ended = true
		record(EvFinish, e.Text)
		if a.Parent == nil || a.State != Working {
			return
		}
		a.State, a.EndedAt = Done, now
		w.say(e.T, a, "reported back: "+a.Desc, false)
		if !instant {
			for i := 0; i < 9; i++ {
				w.pulses = append(w.pulses, pulse{agent: a, file: -1, start: now + float64(i)*0.05, dur: reportFor - 0.4})
			}
			w.launcher(a).Flash = now + reportFor - 0.4
		}

	case EvFail:
		a.ended = true
		if a.Parent == nil || a.State == Failed {
			return
		}
		a.State, a.EndedAt = Failed, now
		record(EvFail, "agent failed")
		a.main().sum.fails++
		w.say(e.T, a, "FAILED: "+a.Desc, true)
	}
}

func (w *World) spawn(e Event, now float64) {
	if w.byID[e.Agent] != nil {
		return
	}
	parent := w.mainOf(e.Session, now)
	w.resume(parent)
	if ref, ok := w.calls[e.CallID]; ok && ref.agent.Session == e.Session {
		parent = ref.agent
	}
	col, ok := w.colors[e.AgentType]
	if !ok {
		col = palette[len(w.colors)%len(palette)]
		w.colors[e.AgentType] = col
	}
	a := &Agent{
		ID: e.Agent, Type: e.AgentType, Desc: e.Desc, Session: e.Session, Parent: parent, Color: col,
		Born: now, Flash: now + travel, LabelAt: now + travel*0.6, LastEvent: e.T, Started: e.T, Active: e.T,
		since: w.Now, wroteAt: longAgo, fans: map[int]*fan{},
	}
	a.NX, a.NY = w.place(a, w.rim())
	a.shape = w.shapeFor(e.AgentType)
	a.phase, a.vary = w.rng.Float64()*20, w.rng.Float64()
	switch lean := w.rng.Float64()*2 - 1; a.shape {
	case shapeCircuit: // its angles stay right
	case shapeJelly, shapeGlobe:
		a.tilt = lean * 0.4
	default:
		a.tilt = lean * math.Pi
	}
	a.Color = tint(col, w.rng.Float64()*44-22)
	w.byID[e.Agent] = a
	if e.CallID != "" {
		w.byCall[e.CallID] = a
	}
	w.Agents = append(w.Agents, a)
	w.say(e.T, a, "spawned: "+e.Desc, false)
}

// place picks the free-est of many random spots on the rim, away from others.
// With several sessions, an agent that has enough room stays near its own.
func (w *World) place(a *Agent, others []*Agent) (float64, float64) {
	bx, by, best := 0.0, 0.0, -9.0
	home, several := a.main(), w.several()
	for i := 0; i < 160; i++ {
		th := w.rng.Float64() * 2 * math.Pi
		r := 0.68 + w.rng.Float64()*0.32
		x, y := math.Cos(th)*r*0.88, math.Sin(th)*r*0.84
		d := 9.0
		for _, o := range others {
			d = math.Min(d, math.Hypot((x-o.NX)*w.Aspect, y-o.NY))
		}
		if several && a != home {
			d = math.Min(d, 0.6) - 0.2*math.Hypot((x-home.NX)*w.Aspect, y-home.NY)
		}
		if d > best {
			bx, by, best = x, y, d
		}
		if len(others) == 0 {
			break
		}
	}
	return bx, by
}

// nodeFor is the dot that stands for a file of the project. A file that isn't on
// the map yet is added if grow is set.
func (w *World) nodeFor(path string, grow bool) (int, bool) {
	f, near, inside := w.Repo.Find(path)
	switch {
	case !inside || f == 0 || f < 0 && !grow:
		return 0, false
	case f > 0:
		return f, true
	case len(w.Repo.Nodes) < maxCoreNodes+400:
		return w.Repo.Grow(path, near, w.rng), true
	}
	return near, true
}

func (w *World) touch(a *Agent, f int, now float64, instant bool) {
	fs := w.files[f]
	if fs == nil {
		fs = &fileState{agents: map[*Agent]bool{}}
		w.files[f] = fs
	}
	arrive := now
	if !instant {
		arrive += 0.3
		if len(w.pulses) < 400 {
			w.pulses = append(w.pulses, pulse{agent: a, file: f, start: now, dur: 0.35})
		}
	}
	fs.last, fs.color = arrive, a.Color
	fs.agents[a] = true
	if a.fans[f] == nil {
		a.fans[f] = &fan{file: f}
	}
	a.touches++
	a.fans[f].last, a.fans[f].seq = now, a.touches
}

func (w *World) puff(a *Agent, call, n int, now float64) {
	for i := 0; i < n && len(a.dust) < maxDust; i++ {
		a.dust = append(a.dust, dust{call, w.rng.NormFloat64(), w.rng.NormFloat64(), now})
	}
}

func (w *World) say(t time.Time, a *Agent, text string, err bool) {
	if w.arriving {
		return
	}
	who := a.Type
	if title := w.about(a); a.Parent == nil && title != "" {
		who = title
	}
	w.Ticker = append(w.Ticker, tick{T: t, Who: who, Text: text, Color: a.Color, Err: err})
	if len(w.Ticker) > 8 {
		w.Ticker = w.Ticker[1:]
	}
}

// Step advances animation time by dt seconds.
func (w *World) Step(dt float64) {
	w.Now += dt
	k := 1 - math.Exp(-dt*4)
	w.room += (w.roomFor() - w.room) * k
	w.apart += (w.apartFor() - w.apart) * k
	w.Main.size += (float64(len(w.Main.calls)) - w.Main.size) * k
	for _, a := range w.Agents {
		a.size += (float64(len(a.calls)) - a.size) * k
		if a.State == Working {
			pace := 0.5
			if _, ok := w.thinking(a); ok {
				pace = 1
			}
			a.phase += dt * pace
		}
	}
	live := w.pulses[:0]
	for _, p := range w.pulses {
		if w.Now < p.start+p.dur {
			live = append(live, p)
		}
	}
	w.pulses = live
}

func (w *World) roomFor() float64 {
	return math.Max(0.6, math.Min(1, math.Sqrt(14/float64(max(1, len(w.Agents))))))
}

func (w *World) apartFor() float64 {
	if w.several() {
		return 1
	}
	return 0
}

// Settle finishes gradual growth after history was loaded.
func (w *World) Settle() {
	w.room, w.apart = w.roomFor(), w.apartFor()
	for _, a := range append([]*Agent{w.Main}, w.Agents...) {
		a.size = float64(len(a.calls))
	}
}

// RetireStale marks agents silent for long as done, for sessions that were
// interrupted. New activity brings them back.
func (w *World) RetireStale(now time.Time, after time.Duration) {
	for _, a := range w.Agents {
		if a.Parent != nil && a.State == Working && now.Sub(a.LastEvent) > after {
			a.State, a.EndedAt = Done, longAgo
		}
	}
}

// totals adds up the sessions that are in the picture.
func (w *World) totals() totals {
	var t totals
	for _, m := range w.mains() {
		t.calls += m.sum.calls
		t.tokens += m.sum.tokens
		t.fails += m.sum.fails
	}
	return t
}

// age is for how long, at some time, the sessions in the picture have been going on.
func (w *World) age(t time.Time) time.Duration {
	var first time.Time
	for _, m := range w.mains() {
		if first.IsZero() || !m.began.IsZero() && m.began.Before(first) {
			first = m.began
		}
	}
	if first.IsZero() {
		return 0
	}
	return t.Sub(first)
}

func (w *World) Active() int {
	n := 0
	for _, a := range w.Agents {
		if a.Parent != nil && a.State == Working {
			n++
		}
	}
	return n
}

// subagents counts all but the main hubs.
func (w *World) subagents() int {
	n := 0
	for _, a := range w.Agents {
		if a.Parent != nil {
			n++
		}
	}
	return n
}

func easeOut(t float64) float64 {
	t = clamp01(t)
	return 1 - math.Pow(1-t, 3)
}

func clamp01(t float64) float64 { return math.Max(0, math.Min(1, t)) }

// hub is where an agent is now; new agents fly out from their parent.
func (w *World) hub(a *Agent) (float64, float64) {
	if a == w.Main {
		return a.NX * w.apart, a.NY * w.apart
	}
	t := easeOut((w.Now - a.Born) / travel)
	out := 1.0
	if a.State != Working {
		out += 0.04 * easeOut((w.Now-a.EndedAt)/2)
	}
	if t >= 1 {
		return a.NX * out, a.NY * out
	}
	px, py := 0.0, 0.0
	if a.Parent != nil {
		px, py = w.hub(a.Parent)
	}
	return px + (a.NX-px)*t, py + (a.NY-py)*t
}

// radius of an agent's cluster, relative to half the short side of the screen.
func (w *World) radius(a *Agent) float64 {
	r := math.Min(0.11+0.021*math.Sqrt(a.size), 0.3) * w.room
	if a == w.Main { // larger in the middle
		mid := math.Min((0.055+0.021*math.Sqrt(a.size))*1.6, 0.42)
		return mid + (r-mid)*w.apart
	}
	switch a.State {
	case Done:
		r *= 1 - 0.2*easeOut((w.Now-a.EndedAt-reportFor)/2)
	case Failed:
		r *= 1 + 0.35*easeOut((w.Now-a.EndedAt)/failFor)
	}
	return r
}

func (w *World) form(a *Agent) form {
	return form{shape: a.shape, n: a.size, ph: a.phase, vary: a.vary}
}

// turned puts a point of a's shape in place, as an offset from its hub.
func (w *World) turned(a *Agent, x, y float64) (float64, float64) {
	r := w.radius(a) * easeOut((w.Now-a.Born)/travel)
	sin, cos := math.Sincos(a.tilt)
	return (x*cos - y*sin) * r, (x*sin + y*cos) * r
}

// callPos is a call's offset from its hub.
func (w *World) callPos(a *Agent, i int) (float64, float64) {
	x, y, _ := w.form(a).call(i)
	return w.turned(a, x, y)
}

// thinking is for how long an agent has been between two steps, in seconds.
// The logs say when an agent thinks, but not what.
func (w *World) thinking(a *Agent) (float64, bool) {
	for _, i := range a.open {
		if !a.calls[i].done {
			return 0, false
		}
	}
	t := w.Now - a.since
	if a.State != Working || a.Idle || a.LastEvent.IsZero() || a.Parent == nil && t > 120 {
		return 0, false
	}
	return t, true
}

func (w *World) dustPos(a *Agent, d *dust) (float64, float64) {
	x, y, spread := 0.0, 0.0, 0.13
	if d.call >= 0 {
		x, y = w.callPos(a, d.call)
		spread = 0.05 // close to the call, so the cluster keeps its shape
	}
	m := w.radius(a) * spread * easeOut((w.Now-d.born)/0.7)
	return x + d.dx*m, y + d.dy*m
}
