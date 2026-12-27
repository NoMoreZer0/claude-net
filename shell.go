package main

import (
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// Agents often change files with shell commands rather than the edit tools.
// This finds the files a command writes to, as far as its text tells. What a
// script does, or what a variable or a wildcard stands for, it doesn't. Nothing
// here runs anything or looks at the disk.

const (
	maxShell   = 256 << 10 // bytes of a command to read
	maxChanges = 200       // files to report for one command
	maxNames   = 2000      // names to look at in one command
	maxPath    = 4096      // bytes; Linux takes no longer one
	maxNesting = 20        // levels of $( and ${ inside each other
)

// shellChanges lists the files a command changes, without repeats.
func shellChanges(cmd, cwd string) []string {
	if len(cmd) > maxShell { // stop at a full line: half a name would be a wrong one
		cmd = cmd[:strings.LastIndexByte(cmd[:maxShell], '\n')+1]
	}
	r := &shellReader{s: cmd, dir: cwd}
	r.run()
	return r.out
}

// word is one argument, with its quotes taken off.
type word struct {
	text    string
	unknown bool // only the shell can tell what it stands for
}

type heredoc struct {
	end  string
	tabs bool // <<- allows tabs before the end
}

// shellReader goes through a command once, from left to right.
type shellReader struct {
	s     string
	i     int
	depth int // above 0 inside of $(…)

	dir     string    // current folder, "" when unknown
	dirs    []string  // folders to go back to at the next )
	cmd     []word    // the simple command being read
	targets []word    // files its output goes to
	docs    []heredoc // bodies that start on the next line
	names   int       // looked at so far
	out     []string
}

func (r *shellReader) at(prefix string) bool { return strings.HasPrefix(r.s[r.i:], prefix) }

// skip moves on by n, but not past the end.
func (r *shellReader) skip(n int) { r.i = min(r.i+n, len(r.s)) }

// run reads to the end, or to the ) that closes a $(.
func (r *shellReader) run() {
	for r.i < len(r.s) {
		switch c := r.s[r.i]; {
		case c == ' ' || c == '\t':
			r.i++
		case c == '#':
			line, _, _ := strings.Cut(r.s[r.i:], "\n")
			r.i += len(line)
		case c == '\n':
			r.i++
			r.end()
			r.bodies()
		case c == '<' || c == '>' || r.at("&>"):
			r.redirect()
		case c == ';' || c == '|' || c == '&':
			r.i++
			r.end()
		case r.at("(("):
			r.arithmetic()
		case c == '(':
			r.i++
			r.end()
			r.dirs = append(r.dirs, r.dir)
		case c == ')':
			r.i++
			r.end()
			if n := len(r.dirs); n > 0 {
				r.dir, r.dirs = r.dirs[n-1], r.dirs[:n-1]
			} else if r.depth > 0 {
				return
			}
		default:
			start := r.i
			w, ok := r.word()
			// Digits right before a redirect say what to redirect, as in 2>file.
			if number := strings.Trim(r.s[start:r.i], "0123456789") == ""; ok && !(number && (r.at("<") || r.at(">"))) {
				r.cmd = append(r.cmd, w)
			}
		}
	}
	r.end()
}

// redirect reads a redirect and the word that belongs to it.
func (r *shellReader) redirect() {
	op := ""
	for _, op = range []string{"<<<", "<<-", "&>>", "<<", "<&", "<>", ">>", ">|", ">&", "&>", "<", ">"} {
		if r.at(op) {
			break
		}
	}
	r.skip(len(op))
	for r.at(" ") || r.at("\t") {
		r.i++
	}
	w, ok := r.word()
	switch {
	case !ok:
	case op == "<<" || op == "<<-":
		r.docs = append(r.docs, heredoc{w.text, op == "<<-"})
	case op[0] == '<':
	case op == ">&" && strings.Trim(w.text, "0123456789-") == "": // as in 2>&1
	default:
		r.targets = append(r.targets, w)
	}
}

// bodies skips the heredocs announced on the line before.
func (r *shellReader) bodies() {
	for _, d := range r.docs {
		for r.i < len(r.s) {
			line, _, _ := strings.Cut(r.s[r.i:], "\n")
			r.skip(len(line) + 1)
			if d.tabs {
				line = strings.TrimLeft(line, "\t")
			}
			if line == d.end {
				break
			}
		}
	}
	r.docs = nil
}

// word reads one word. There is none if only a line break was escaped.
func (r *shellReader) word() (w word, ok bool) {
	var b []byte // adding to a string would be slow for long words
	start := r.i
	for r.i < len(r.s) && strings.IndexByte(" \t\n;&|()<>", r.s[r.i]) < 0 {
		switch c := r.s[r.i]; c {
		case '\'':
			r.i++
			text, _, closed := strings.Cut(r.s[r.i:], "'")
			r.skip(len(text) + 1)
			b, ok = append(b, text...), true
			w.unknown = w.unknown || !closed
		case '"':
			r.i++
			var unknown bool
			b, unknown = r.quoted(b)
			w.unknown, ok = w.unknown || unknown, true
		case '\\':
			if !r.at("\\\n") && r.i+1 < len(r.s) {
				b = append(b, r.s[r.i+1])
			}
			r.skip(2)
		case '$', '`':
			r.expansion(false)
			w.unknown = true
		default:
			if strings.IndexByte("*?[{", c) >= 0 || c == '~' && r.i == start {
				w.unknown = true
			}
			b = append(b, c)
			r.i++
		}
	}
	w.text = string(b)
	return w, ok || w.unknown || len(b) > 0
}

// quoted adds the rest of a "…" to b, and tells whether only the shell knows
// what it stands for.
func (r *shellReader) quoted(b []byte) (_ []byte, unknown bool) {
	for r.i < len(r.s) {
		switch c := r.s[r.i]; {
		case c == '"':
			r.i++
			return b, unknown
		case c == '\\' && r.i+1 < len(r.s) && strings.IndexByte("\"\\$`", r.s[r.i+1]) >= 0:
			b = append(b, r.s[r.i+1])
			r.i += 2
		case c == '$' || c == '`':
			r.expansion(true)
			unknown = true
		default:
			b = append(b, c)
			r.i++
		}
	}
	return b, true // it was never closed
}

// expansion skips what the shell would fill in: $x, ${x}, $(…), $((…)), `…`
// and $'…', which is different within quotes.
func (r *shellReader) expansion(quoted bool) {
	if r.depth >= maxNesting { // give up on the rest
		r.i = len(r.s)
		return
	}
	r.depth++
	defer func() { r.depth-- }()
	switch {
	case r.at("`"):
		r.i++
		r.pass('`')
	case r.at("$(("):
		r.i++
		r.arithmetic()
	case r.at("$("):
		// Read like any other commands, to find the ) that is not in quotes or in
		// a heredoc. What they change is left out.
		in := &shellReader{s: r.s, i: r.i + 2, depth: r.depth}
		in.run()
		r.i = in.i
	case r.at("${"):
		r.i += 2
		r.braces(quoted)
	case r.at("$'") && !quoted:
		r.i += 2
		r.pass('\'')
	default:
		r.i++
	}
}

// pass skips to after the next c that isn't escaped.
func (r *shellReader) pass(c byte) {
	for r.i < len(r.s) {
		switch r.s[r.i] {
		case c:
			r.i++
			return
		case '\\':
			r.skip(2)
		default:
			r.i++
		}
	}
}

// braces skips the rest of a ${…}.
func (r *shellReader) braces(quoted bool) {
	for r.i < len(r.s) {
		switch c := r.s[r.i]; {
		case c == '}':
			r.i++
			return
		case c == '\\':
			r.skip(2)
		case c == '"':
			r.i++
			r.quoted(nil)
		case c == '\'' && !quoted:
			text, _, _ := strings.Cut(r.s[r.i+1:], "'")
			r.skip(len(text) + 2)
		case c == '$' || c == '`':
			r.expansion(quoted)
		default:
			r.i++
		}
	}
}

// arithmetic skips ((…)), where > and << mean something else.
func (r *shellReader) arithmetic() {
	for open := 0; r.i < len(r.s); {
		c := r.s[r.i]
		r.i++
		if c == '(' {
			open++
		} else if c == ')' {
			if open--; open == 0 {
				return
			}
		}
	}
}

// reLead matches what can stand before the name of a command.
var reLead = regexp.MustCompile(`^((sudo|time|command|!|\{|then|do|else|elif|if|while|until)$|[A-Za-z_]\w*\+?=)`)

// end works out what the command that was just read changes.
func (r *shellReader) end() {
	cmd, targets := r.cmd, r.targets
	r.cmd, r.targets = nil, nil
	for len(cmd) > 0 && reLead.MatchString(cmd[0].text) {
		cmd = cmd[1:]
	}
	name, args, dir := "", []word(nil), r.dir
	if len(cmd) > 0 {
		name, args = filepath.Base(cmd[0].text), cmd[1:]
	}
	if name == "git" {
		name, args, dir = r.gitCommand(args, dir)
	}
	for _, w := range written(name, args) {
		r.report(w, dir)
	}
	for _, w := range targets {
		r.report(w, r.dir)
	}
	switch name {
	case "cd":
		if _, to := split(args); len(to) == 1 {
			r.dir = r.locate(to[0], r.dir)
		} else {
			r.dir = ""
		}
	case "pushd", "popd":
		r.dir = ""
	}
}

func (r *shellReader) report(w word, dir string) {
	p := r.locate(w, dir)
	if p == "" || strings.HasPrefix(p, "/dev/") || len(r.out) >= maxChanges || slices.Contains(r.out, p) {
		return
	}
	r.out = append(r.out, p)
}

// locate is the full path of what w names when used in dir, or "" when that
// can't be told.
func (r *shellReader) locate(w word, dir string) string {
	r.names++
	if w.unknown || w.text == "" || w.text == "-" || dir == "" && !filepath.IsAbs(w.text) {
		return ""
	}
	if len(dir)+len(w.text) > maxPath || r.names > maxNames { // a strange command could keep us busy for long
		return ""
	}
	return absPath(w.text, dir)
}

// written picks the arguments that a command writes to, moves or deletes.
func written(name string, args []word) []word {
	flags, files := split(args)
	switch name {
	case "tee":
		return files
	case "sed":
		return inPlace(args, "ef", "")
	case "perl":
		return inPlace(args, "eE", "CDFIMVmx")
	case "rm", "git rm":
		if has(flags, "--recursive", "rR") || has(flags, "--cached", "") {
			return nil
		}
		return files
	case "cp", "mv", "git mv":
		if has(flags, "--target-directory", "t") || len(files) < 2 {
			return nil
		}
		from, to := files[:len(files)-1], files[len(files)-1]
		var out []word
		if name != "cp" {
			out = append(out, from...)
		}
		base := filepath.Base(to.text)
		if len(from) == 1 && !strings.HasSuffix(to.text, "/") && base != "." && base != ".." {
			return append(out, to)
		}
		for _, f := range from[:min(len(from), maxChanges)] { // into a folder
			out = append(out, word{filepath.Join(to.text, filepath.Base(f.text)), f.unknown || to.unknown})
		}
		return out
	case "git restore":
		if has(flags, "--staged", "S") && !has(flags, "--worktree", "W") {
			return nil
		}
		_, files = split(args, "-s", "--source")
		return files
	case "git checkout": // without -- the names could be branches
		if i := slices.Index(args, word{text: "--"}); i >= 0 {
			return args[i+1:]
		}
	}
	return nil
}

// split separates flags from other arguments. The flags in valued take the
// argument after them.
func split(args []word, valued ...string) (flags []string, rest []word) {
	for i := 0; i < len(args); i++ {
		t := args[i].text
		switch {
		case t == "--":
			return flags, append(rest, args[i+1:]...)
		case len(t) > 1 && t[0] == '-':
			flags = append(flags, t)
			if slices.Contains(valued, t) {
				i++
			}
		default:
			rest = append(rest, args[i])
		}
	}
	return flags, rest
}

// has tells whether a flag is given: by its long name, or by one of its
// letters, also in a group such as -rf.
func has(flags []string, long, letters string) bool {
	return slices.ContainsFunc(flags, func(f string) bool {
		if strings.HasPrefix(f, "--") {
			return strings.HasPrefix(f, long)
		}
		return strings.ContainsAny(f, letters)
	})
}

// inPlace returns the files that sed or perl rewrites, which takes the flag -i.
// The letters in script are flags with a script, those in attached have a value
// in the same word.
func inPlace(args []word, script, attached string) []word {
	var files []word
	rewrites, scripted := false, false
	for i := 0; i < len(args); i++ {
		t := args[i].text
		if t == "--" {
			files = append(files, args[i+1:]...)
			break
		}
		if len(t) < 2 || t[0] != '-' {
			files = append(files, args[i])
			continue
		}
		if t[1] == '-' {
			rewrites = rewrites || strings.HasPrefix(t, "--in-place")
			continue
		}
		for j := 1; j < len(t); j++ {
			last := j == len(t)-1
			if t[j] == 'i' { // the rest is the ending for backups
				rewrites = true
				if last && i+1 < len(args) && args[i+1] == (word{}) { // -i '' on macOS
					i++
				}
				break
			}
			if strings.IndexByte(script, t[j]) >= 0 {
				scripted = true
				if last {
					i++
				}
				break
			}
			if strings.IndexByte(attached, t[j]) >= 0 {
				break
			}
		}
	}
	if !rewrites {
		return nil
	}
	if !scripted && len(files) > 0 {
		files = files[1:] // the script
	}
	return files
}

// gitCommand gets past git's own options: it returns the subcommand, its
// arguments and the folder it works in.
func (r *shellReader) gitCommand(args []word, dir string) (string, []word, string) {
	for len(args) > 0 && strings.HasPrefix(args[0].text, "-") {
		flag := args[0].text
		args = args[1:]
		if len(args) > 0 && (flag == "-C" || flag == "-c") {
			if flag == "-C" {
				dir = r.locate(args[0], dir)
			}
			args = args[1:]
		}
	}
	if len(args) == 0 {
		return "git", nil, dir
	}
	return "git " + args[0].text, args[1:], dir
}
