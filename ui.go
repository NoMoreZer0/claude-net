package main

import (
	"bytes"
	"fmt"
	"math"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	listWidth    = 38
	minListWidth = 90  // narrower terminals start with the list hidden
	minSplit     = 150 // narrower terminals show the open agent instead of the graph
)

// UI is what the user has picked and opened. Agents are remembered by id, so a
// restarted replay keeps the selection.
type UI struct {
	Picked bool
	ID     string // "" is the main session
	Open   bool
	List   int // 0 automatic, 1 shown, -1 hidden

	Writing bool // the message box is open, for agent ID
	draft   []rune
	cur     int // cursor, as an index into draft
	room    int // width of the message box, from the last draw
	pasting bool
	post    *post // nil when messages can't be sent, as in a replay

	follow bool // the open log sticks to its end
	top    int  // first visible line otherwise
	page   int
	lines  int

	anim motion
	last camera

	rows     map[int]string // screen row -> agent id, from the last draw
	hubs     []hubHit
	buttons  []button
	logX     int // left edge of the open log, or -1
	listEdge int

	cache struct {
		key   string
		lines []logLine
	}
}

// button is a clickable label from the last draw, standing for a key.
type button struct {
	x0, x1, y int
	key       string
}

// addButton draws a button and returns the column after it.
func (u *UI) addButton(c *Canvas, x, y int, label, key string, col RGB) int {
	end := c.print(x, y, label, col)
	u.buttons = append(u.buttons, button{x, end, y, key})
	return end
}

// press runs the button at a cell, if there is one.
func (u *UI) press(x, y int, w *World) bool {
	for _, b := range u.buttons {
		if y != b.y || x < b.x0 || x >= b.x1 {
			continue
		}
		if b.key == "X" {
			u.removeUnused(w)
		} else {
			u.removeOne(w)
		}
		return true
	}
	return false
}

type hubHit struct {
	id   string
	x, y int // cell
	r    float64
}

func (u *UI) listShown(w int) bool { return u.List > 0 || u.List == 0 && w >= minListWidth }

// listFits tells whether the list is on a screen of some size.
func (u *UI) listFits(w, h int) bool { return h > tickerRows+6 && w > listWidth+20 && u.listShown(w) }

// order lists agents as the sidebar does: main, working, then finished, newest
// first. Each session has its own below it.
func order(w *World) []*Agent {
	var out []*Agent
	for _, m := range w.mains() {
		out = append(out, m)
		for _, working := range []bool{true, false} {
			for i := len(w.Agents) - 1; i >= 0; i-- {
				if a := w.Agents[i]; (a.State == Working) == working && !a.leaving && a != m && a.main() == m {
					out = append(out, a)
				}
			}
		}
	}
	return out
}

func (u *UI) selected(w *World) *Agent {
	if !u.Picked {
		return nil
	}
	if a := w.byID[u.ID]; a != nil && !a.leaving && !a.gone {
		return a
	}
	return nil
}

func (u *UI) pick(id string) {
	if !u.Picked || u.ID != id {
		u.follow, u.top, u.draft, u.cur = true, 0, nil, 0
	}
	u.Picked, u.ID = true, id
}

func (u *UI) move(w *World, d int) {
	list := order(w)
	at := -1
	for i, a := range list {
		if u.Picked && a.ID == u.ID {
			at = i
		}
	}
	if at < 0 && d < 0 {
		at = len(list)
	}
	u.pick(list[max(0, min(at+d, len(list)-1))].ID)
}

func (u *UI) scroll(d int) {
	last := max(0, u.lines-u.page)
	if u.follow {
		u.top = last
	}
	u.top = max(0, min(u.top+d, last))
	u.follow = u.top == last
}

// input is one key press or mouse action.
type input struct {
	key  string
	x, y int // cell, for click and wheel
}

// decode splits terminal input into keys and mouse actions. rest is an
// unfinished sequence to be completed by the next read.
func decode(b []byte) (out []input, rest []byte) {
	names := map[byte]string{'A': "up", 'B': "down", 'C': "right", 'D': "left", 'H': "home", 'F': "end", 'Z': "backtab"}
	for len(b) > 0 {
		if b[0] != 0x1b {
			if !utf8.FullRune(b) {
				return out, b
			}
			_, size := utf8.DecodeRune(b)
			k := string(b[:size])
			switch b[0] {
			case '\r':
				k = "enter"
			case '\n': // ctrl-j, or shift+enter in some terminal setups
				k = "newline"
			case '\t':
				k = "tab"
			case 0x7f, 0x08:
				k = "backspace"
			}
			out = append(out, input{key: k})
			b = b[size:]
			continue
		}
		if len(b) > 1 && b[1] == '\r' { // option+enter
			out = append(out, input{key: "newline"})
			b = b[2:]
			continue
		}
		if len(b) > 1 { // option with a key, in the older form
			if k := map[byte]string{'b': "wordleft", 'f': "wordright", 0x7f: "delword"}[b[1]]; k != "" {
				out = append(out, input{key: k})
				b = b[2:]
				continue
			}
		}
		if len(b) == 1 || (b[1] != '[' && b[1] != 'O') {
			out = append(out, input{key: "esc"})
			b = b[1:]
			continue
		}
		end := bytes.IndexFunc(b[2:], func(r rune) bool { return r >= 0x40 && r <= 0x7e })
		if end < 0 {
			if len(b) > 64 { // not a sequence we know; don't hoard it
				return out, nil
			}
			return out, b
		}
		args, final := string(b[2:2+end]), b[2+end]
		b = b[3+end:]
		if strings.HasPrefix(args, "<") {
			var btn, x, y int
			if n, _ := fmt.Sscanf(args, "<%d;%d;%d", &btn, &x, &y); n != 3 {
				continue
			}
			in := input{x: x - 1, y: y - 1}
			switch {
			case btn == 64:
				in.key = "wheelup"
			case btn == 65:
				in.key = "wheeldown"
			case btn == 0 && final == 'M':
				in.key = "click"
			default:
				continue
			}
			out = append(out, in)
			continue
		}
		switch {
		case final == 'u':
			if k := modifiedKey(args); k != "" {
				out = append(out, input{key: k})
			}
		case final == '~' && strings.HasPrefix(args, "27;"): // xterm's form: 27;modifier;key
			if p := strings.Split(args, ";"); len(p) == 3 {
				if k := modifiedKey(p[2] + ";" + p[1]); k != "" {
					out = append(out, input{key: k})
				}
			}
		case final == '~' && args == "3":
			out = append(out, input{key: "delete"})
		case final == '~' && (args == "1" || args == "7"):
			out = append(out, input{key: "home"})
		case final == '~' && (args == "4" || args == "8"):
			out = append(out, input{key: "end"})
		case (final == 'C' || final == 'D') && (args == "1;3" || args == "1;5"): // option or ctrl
			out = append(out, input{key: "word" + names[final]})
		case final == '~' && args == "5":
			out = append(out, input{key: "pgup"})
		case final == '~' && args == "200":
			out = append(out, input{key: "paste"})
		case final == '~' && args == "201":
			out = append(out, input{key: "pasted"})
		case final == '~' && args == "6":
			out = append(out, input{key: "pgdn"})
		case names[final] != "":
			out = append(out, input{key: names[final]})
		}
	}
	return out, nil
}

// modifiedKey reads "key;modifier", which terminals send for keys that have no
// code of their own, such as shift+enter.
func modifiedKey(args string) string {
	var key int
	mod := 1
	k, m, _ := strings.Cut(args, ";")
	fmt.Sscanf(k, "%d", &key)
	fmt.Sscanf(m, "%d", &mod)
	mod--
	shift, alt, ctrl := mod&1 != 0, mod&2 != 0, mod&4 != 0
	switch key {
	case 13, 57414: // enter, keypad enter
		if shift || alt || ctrl {
			return "newline"
		}
		return "enter"
	case 27:
		return "esc"
	case 9:
		if shift {
			return "backtab"
		}
		return "tab"
	case 127:
		if alt {
			return "delword"
		}
		return "backspace"
	}
	if alt && !ctrl {
		switch key {
		case 'b', 'и':
			return "wordleft"
		case 'f', 'а':
			return "wordright"
		}
	}
	if ctrl && !alt {
		switch key {
		case 'a', 'ф':
			return "\x01"
		case 'e', 'у':
			return "\x05"
		case 'w', 'ц':
			return "\x17"
		case 'c', 'с': // Latin, and the same key on a Cyrillic layout
			return "\x03"
		case 'u', 'г':
			return "\x15"
		case 'j', 'о':
			return "newline"
		}
	}
	return ""
}

// handle applies an action. It reports whether the action was used.
func (u *UI) handle(in input, w *World, width int) bool {
	if in.key == "paste" || in.key == "pasted" {
		u.pasting = in.key == "paste"
		return true
	}
	if u.Writing {
		u.write(in, w)
		return true
	}
	if u.pasting { // pasted text must not act as commands
		return true
	}
	switch in.key {
	case "up", "k", "backtab":
		u.move(w, -1)
	case "down", "j", "tab":
		u.move(w, 1)
	case "enter", "newline", "right":
		if !u.Picked {
			u.move(w, 1)
		}
		u.Open = true
	case "esc", "left":
		if u.Open {
			u.Open = false
		} else {
			u.Picked = false
		}
	case "m":
		switch {
		case u.post == nil:
			w.say(time.Now(), w.Main, "messages can only be sent in live mode", true)
		case !connected(u.post.project):
			w.say(time.Now(), w.Main, "not connected yet: run claude-net connect in "+u.post.project, true)
		case u.selected(w) == nil && w.several():
			w.say(time.Now(), w.Main, "pick a session or an agent to write to first", true)
		default:
			if !u.Picked {
				u.pick(w.Main.ID)
			}
			u.Writing, u.Open, u.follow = true, true, true
		}
	case "x":
		u.removeOne(w)
	case "X":
		u.removeUnused(w)
	case "l":
		if u.listShown(width) {
			u.List = -1
		} else {
			u.List = 1
		}
	case "pgup", "u":
		u.scroll(-max(1, u.page-2))
	case "pgdn", "d":
		u.scroll(max(1, u.page-2))
	case "home", "g":
		u.scroll(-u.lines)
	case "end", "G":
		u.scroll(u.lines)
	case "wheelup", "wheeldown":
		d := 3
		if in.key == "wheelup" {
			d = -3
		}
		if u.Open && u.logX >= 0 && in.x >= u.logX {
			u.scroll(d)
		} else {
			u.move(w, d/3)
		}
	case "click":
		if !u.press(in.x, in.y, w) {
			u.click(in.x, in.y)
		}
	default:
		return false
	}
	return true
}

// write edits the message box.
func (u *UI) write(in input, w *World) {
	switch in.key {
	case "esc":
		u.Writing = false // the draft stays for next time
	case "click":
		u.press(in.x, in.y, w)
	case "pgup":
		u.scroll(-max(1, u.page-2))
	case "pgdn":
		u.scroll(max(1, u.page-2))
	case "wheelup":
		u.scroll(-3)
	case "wheeldown":
		u.scroll(3)
	case "backspace":
		u.cut(u.cur-1, u.cur)
	case "delete":
		u.cut(u.cur, u.cur+1)
	case "left":
		u.cur = max(0, u.cur-1)
	case "right":
		u.cur = min(len(u.draft), u.cur+1)
	case "wordleft":
		u.cur = u.wordLeft()
	case "wordright":
		u.cur = u.wordRight()
	case "up":
		u.vertical(-1)
	case "down":
		u.vertical(1)
	case "home", "\x01": // ctrl-a
		u.cur, _ = u.line()
	case "end", "\x05": // ctrl-e
		_, u.cur = u.line()
	case "delword", "\x17": // ctrl-w
		u.cut(u.wordLeft(), u.cur)
	case "\x15": // ctrl-u
		from, _ := u.line()
		u.cut(from, u.cur)
	case "newline":
		u.insert('\n')
	case "tab":
		u.insert(' ')
	case "enter":
		if u.pasting {
			u.insert('\n')
			return
		}
		a, text := u.selected(w), strings.TrimSpace(string(u.draft))
		if a == nil || text == "" {
			return
		}
		if err := u.post.send(w, a, text); err != nil {
			w.say(time.Now(), a, "not sent: "+err.Error(), true)
			return // keep the draft
		}
		w.say(time.Now(), a, "you wrote: "+clean(text), false)
		u.draft, u.cur, u.follow = nil, 0, true // stay in the chat
	default:
		r := []rune(in.key)
		if len(r) == 1 && r[0] >= ' ' {
			u.insert(r[0])
		}
	}
}

// deliveryHint says when a message to a would be read.
func (u *UI) deliveryHint(w *World, a *Agent) string {
	if a.main().Idle && (a.Parent == nil || a.State != Working) {
		if !canWake(u.post.of(a)) {
			return "claude is idle and can't be woken until its next turn ends"
		}
		if a.Parent == nil {
			return "claude is idle, this wakes it up"
		}
		return "finished: claude will be woken to pass it on"
	}
	if a.Parent != nil && a.State != Working {
		return "finished: claude will be asked to pass it on"
	}
	return "read after its current step"
}

// draftLines wraps a draft at the exact width and returns where each screen
// line starts. A line break belongs to the line it ends.
func draftLines(d []rune, room int) []int {
	starts := []int{0}
	col := 0
	for i, r := range d {
		if r == '\n' {
			starts, col = append(starts, i+1), 0
			continue
		}
		if col == room {
			starts, col = append(starts, i), 0
		}
		col++
	}
	if col == room { // the cursor after a full line sits on the next one
		starts = append(starts, len(d))
	}
	return starts
}

// lineOf finds the screen line that holds the cursor.
func lineOf(starts []int, cur int) int {
	n := 0
	for i, s := range starts {
		if s <= cur {
			n = i
		}
	}
	return n
}

func (u *UI) insert(r rune) {
	if len(u.draft) >= 4000 {
		return
	}
	u.draft = append(u.draft, 0)
	copy(u.draft[u.cur+1:], u.draft[u.cur:])
	u.draft[u.cur] = r
	u.cur++
}

// cut removes the draft between from and the cursor.
func (u *UI) cut(from, to int) {
	from, to = max(0, from), min(to, len(u.draft))
	if from < to {
		u.draft = append(u.draft[:from], u.draft[to:]...)
		u.cur = from
	}
}

func (u *UI) wordLeft() int {
	i := u.cur
	for i > 0 && unicode.IsSpace(u.draft[i-1]) {
		i--
	}
	for i > 0 && !unicode.IsSpace(u.draft[i-1]) {
		i--
	}
	return i
}

func (u *UI) wordRight() int {
	i := u.cur
	for i < len(u.draft) && unicode.IsSpace(u.draft[i]) {
		i++
	}
	for i < len(u.draft) && !unicode.IsSpace(u.draft[i]) {
		i++
	}
	return i
}

// line returns the bounds of the text line the cursor is on.
func (u *UI) line() (from, to int) {
	from, to = u.cur, u.cur
	for from > 0 && u.draft[from-1] != '\n' {
		from--
	}
	for to < len(u.draft) && u.draft[to] != '\n' {
		to++
	}
	return from, to
}

// vertical moves the cursor by screen lines, keeping its column.
func (u *UI) vertical(d int) {
	starts := draftLines(u.draft, max(1, u.room))
	at := lineOf(starts, u.cur)
	to := at + d
	if to < 0 {
		u.cur = 0
		return
	}
	if to >= len(starts) {
		u.cur = len(u.draft)
		return
	}
	last := len(u.draft)
	if to+1 < len(starts) {
		last = starts[to+1] - 1
	}
	u.cur = min(starts[to]+u.cur-starts[at], last)
}

// drawInput draws the message box upwards from row bottom-1 and returns its
// first row. When the draft is too tall, the part around the cursor shows.
func drawInput(c *Canvas, w *World, u *UI, a *Agent, x, wd, bottom, maxLines int) int {
	u.room = max(1, wd-2)
	starts := draftLines(u.draft, u.room)
	at := lineOf(starts, u.cur)
	n := min(maxLines, len(starts))
	first := max(0, min(at-n/2, len(starts)-n))

	y := bottom - 1 - n
	c.blank(x-1, y-1, x+wd, bottom)
	c.print(x, y-1, strings.Repeat("─", wd), glow(a.Color, 0.5))
	c.print(x, y, "›", a.Color)
	white := RGB{255, 255, 255}
	for i := 0; i < n; i++ {
		from, to := starts[first+i], len(u.draft)
		if first+i+1 < len(starts) {
			to = starts[first+i+1]
		}
		for k := from; k < to; k++ {
			ch := "·" // stands in for what one cell can't show
			if u.draft[k] == '\n' {
				ch = " "
			} else if s := clean(string(u.draft[k])); s != "" {
				ch = s
			} else if u.draft[k] == ' ' {
				ch = " "
			}
			c.print(x+2+k-from, y+i, ch, white)
		}
	}
	if cx, cy := x+2+u.cur-starts[at], y+at-first; cx >= 0 && cx < c.W && cy >= 0 && cy < c.H {
		p := &c.text[cy*c.W+cx]
		if !p.isText {
			p.r = ' '
		}
		p.isText, p.inv, p.fg = true, true, a.Color
	}
	c.print(x, bottom-1, trunc("enter send · shift+enter new line · esc done · "+u.deliveryHint(w, a), wd), textDim)
	return y - 1
}

func (u *UI) click(x, y int) {
	if u.Open && u.logX >= 0 && x >= u.logX {
		return
	}
	if x < u.listEdge {
		if id, ok := u.rows[y]; ok {
			u.choose(id)
		}
		return
	}
	best, id := math.Inf(1), ""
	for _, h := range u.hubs {
		// Cells are twice as tall as they are wide.
		if d := math.Hypot(float64(x-h.x), float64(y-h.y)*2); d <= h.r && d < best {
			best, id = d, h.id
		}
	}
	if math.IsInf(best, 1) {
		u.Picked, u.Open = false, false
		return
	}
	u.choose(id)
}

// choose selects an agent; choosing the selected one again opens it.
func (u *UI) choose(id string) {
	if u.Picked && u.ID == id {
		u.Open = true
	}
	u.pick(id)
}

func (c *Canvas) blank(x0, y0, x1, y1 int) {
	for y := max(0, y0); y < min(c.H, y1); y++ {
		for x := max(0, x0); x < min(c.W, x1); x++ {
			c.text[y*c.W+x] = cell{r: ' ', isText: true}
		}
	}
}

func (a *Agent) mark() (string, RGB) {
	if a.Idle {
		return "○", a.Color
	}
	switch a.State {
	case Done:
		return "○", glow(a.Color, 0.6)
	case Failed:
		return "×", crimson
	}
	return "●", a.Color
}

func drawList(c *Canvas, w *World, u *UI, top, bottom int) {
	c.blank(0, top, listWidth, bottom)
	for y := top; y < bottom; y++ {
		c.print(listWidth-1, y, "│", glow(textDim, 0.4))
	}
	c.print(1, top, "AGENTS", textDim)
	hint := "↑↓ pick  enter open  m message"
	if u.Open {
		hint = "↑↓ pick  esc close  m message"
	}
	c.print(1, bottom-1, hint, glow(textDim, 0.8))
	if n := len(w.unused()); n > 0 && bottom-top > 5 {
		u.addButton(c, 1, bottom-2, "× delete "+unusedAgents(n)+" (X)", "X", glow(crimson, 0.85))
	}

	list, several := order(w), w.several()
	first, room := top+1, bottom-top-3
	if room < 1 {
		return
	}
	at := 0
	for i, a := range list {
		if u.Picked && a.ID == u.ID {
			at = i
		}
	}
	from := max(0, min(at-room/2, len(list)-room))
	for i := from; i < min(len(list), from+room); i++ {
		a, y := list[i], first+i-from
		u.rows[y] = a.ID
		name, in := a.Type, 0
		if about := w.about(a); about != "" {
			name += " " + about
		}
		if several && a.Parent != nil { // below its session
			in = 2
		}
		tok := human(a.Tokens)
		wd := listWidth - 6 - len(tok) - in
		mark, mc := a.mark()
		col := textBright
		if a.State != Working {
			col = textDim
		}
		if u.Picked && a.ID == u.ID {
			c.print(0, y, "▌", a.Color)
			col = RGB{255, 255, 255}
		}
		c.print(1+in, y, mark, mc)
		c.print(3+in, y, trunc(name, wd), col)
		c.print(3+in, y, trunc(a.Type, wd), mc)
		c.print(listWidth-2-len(tok), y, tok, textDim)
	}
	if hidden := len(list) - room; hidden > 0 {
		c.print(9, top, fmt.Sprintf("%d-%d of %d", from+1, from+room, len(list)), glow(textDim, 0.8))
	}
}

type logLine struct {
	head  string
	text  string
	hc, c RGB
}

// logLines wraps an agent's history to a width.
func (u *UI) logLines(a *Agent, width int) []logLine {
	key := fmt.Sprintf("%p %d %d %d", a, len(a.Log), a.rev, width)
	if u.cache.key == key {
		return u.cache.lines
	}
	var out []logLine
	add := func(head string, hc RGB, text string, c RGB) {
		for _, l := range wrap(text, max(8, width-10)) {
			out = append(out, logLine{head, l, hc, c})
			head = ""
		}
	}
	for _, e := range a.Log {
		at := e.T.Local().Format("15:04:05")
		switch e.Kind {
		case EvCall:
			add(at, textDim, e.Text, mix(textDim, textBright, 0.5))
		case EvFail:
			add(at, crimson, e.Text, crimson)
		case EvConflict:
			add(at, yellow, e.Text, yellow)
		default:
			title := map[Kind]string{EvPrompt: "TASK", EvText: "SAYS", EvFinish: "REPORT", EvMail: "YOU"}[e.Kind]
			if e.Kind == EvPrompt && a.Parent == nil {
				title = "YOU"
			}
			out = append(out, logLine{}, logLine{at, title, textDim, a.Color})
			add("", textDim, e.Text, textBright)
			out = append(out, logLine{})
		}
	}
	u.cache.key, u.cache.lines = key, out
	return out
}

// wrap breaks text at spaces, keeping indentation and blank lines.
func wrap(s string, width int) []string {
	var out []string
	for _, line := range strings.Split(s, "\n") {
		r := []rune(line)
		for len(r) > width {
			cut := width
			for i := width; i > width/2; i-- {
				if r[i] == ' ' {
					cut = i
					break
				}
			}
			out = append(out, string(r[:cut]))
			r = r[cut:]
			for len(r) > 0 && r[0] == ' ' {
				r = r[1:]
			}
		}
		out = append(out, string(r))
	}
	return out
}

func drawLog(c *Canvas, w *World, u *UI, a *Agent, x0, x1, top, bottom int) {
	c.blank(x0, top, x1, bottom)
	for y := top; y < bottom; y++ {
		c.print(x0, y, "│", glow(a.Color, 0.5))
	}
	x, wd := x0+2, x1-x0-3
	if wd < 10 || bottom-top < 6 {
		return
	}
	mark, mc := a.mark()
	state := map[State]string{Working: "working", Done: "finished", Failed: "failed"}[a.State]
	if a.Idle {
		state = "idle"
	}
	c.print(x, top, mark, mc)
	title := wd - 2
	if label := "× delete (x)"; u.Open && u.selected(w) == a && a.Parent != nil && a.State != Working && wd >= 30 { // not while it slides away
		title -= utf8.RuneCountInString(label) + 2
		u.addButton(c, x+wd-utf8.RuneCountInString(label), top, label, "x", glow(crimson, 0.85))
	}
	c.print(x+2, top, trunc(strings.TrimSpace(a.Type+"  "+w.about(a)), title), a.Color)
	sc := orange
	if a.State == Failed {
		sc = crimson
	}
	c.print(x, top+1, trunc(state, wd), sc)
	info := fmt.Sprintf(" · %s · %d calls · %d files · %s tokens", clock(a.LastEvent.Sub(a.Started)), len(a.calls), len(a.fans), human(a.Tokens))
	c.print(x+len(state), top+1, trunc(info, wd-len(state)), textDim)

	lines := u.logLines(a, wd)
	if u.post != nil { // sent but not read yet
		lines = lines[:len(lines):len(lines)]
		for _, o := range u.post.pending {
			if o.agent != a {
				continue
			}
			lines = append(lines, logLine{}, logLine{o.m.Sent.Local().Format("15:04:05"), "YOU · not read yet", textDim, palette[4]})
			for _, l := range wrap(cleanText(o.m.Text), max(8, wd-10)) {
				lines = append(lines, logLine{"", l, textDim, textDim})
			}
		}
	}
	y0, end := top+3, bottom-1
	if u.Writing {
		end = drawInput(c, w, u, a, x, wd, bottom, max(1, min(6, (bottom-top)/3)))
	}
	u.page, u.lines = max(1, end-y0), len(lines)
	last := max(0, u.lines-u.page)
	if u.follow {
		u.top = last
	}
	u.top = max(0, min(u.top, last))
	for i := 0; i < u.page && y0+i < end && u.top+i < len(lines); i++ {
		l := lines[u.top+i]
		c.print(x, y0+i, l.head, l.hc)
		c.print(x+10, y0+i, trunc(l.text, wd-10), l.c)
	}
	if u.Writing {
		return
	}
	foot := "end"
	if !u.follow {
		foot = fmt.Sprintf("%d%%", u.top*100/max(1, last))
	}
	if len(lines) == 0 {
		foot = "nothing recorded yet"
	}
	c.print(x, bottom-1, trunc(foot+" · u/d or wheel scroll · m message · esc close", wd), glow(textDim, 0.8))
}
