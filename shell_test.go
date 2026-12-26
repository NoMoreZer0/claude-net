package main

import (
	"fmt"
	"runtime/debug"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestShellChanges(t *testing.T) {
	for _, c := range [][2]string{
		// Redirects
		{`echo hi > a.go`, "/p/a.go"},
		{`echo hi >>src/a.go 2>&1`, "/p/src/a.go"},
		{`go test ./... > /dev/null 2>&1`, ""},
		{`cmd 2> err.log`, "/p/err.log"},
		{`cmd &> all.log`, "/p/all.log"},
		{`cmd >& all.log`, "/p/all.log"},
		{`cmd >| a.go`, "/p/a.go"},
		{`tee a.go <<< b.go`, "/p/a.go"},
		{`diff <(sort a.go) <(sort b.go) > c.go`, "/p/c.go"},

		// Commands
		{`cat a.go | tee -a b.go c.go`, "/p/b.go|/p/c.go"},
		{`sed -i 's/a > b/c/' a.go b.go`, "/p/a.go|/p/b.go"},
		{`sed -i '' -e 's/a/b/' a.go`, "/p/a.go"},
		{`sed -Ei.bak 's/a/b/' a.go`, "/p/a.go"},
		{`sed --in-place=.bak -e 's/a/b/' -e 's/c/d/' a.go`, "/p/a.go"},
		{`sed -i "s/$a/b/" a.go`, "/p/a.go"},
		{`sed -i 's/a/b/' -- a.go`, "/p/a.go"},
		{`sed -n 's/a/b/p' a.go`, ""},
		{`perl -pi -e 's/a/b/' a.go`, "/p/a.go"},
		{`perl -i -0pe 's/a/b/' a.go`, "/p/a.go"},
		{`perl -Mstrict -e 'print' a.go`, ""},
		{`cp a.go b.go`, "/p/b.go"},
		{`cp a.go b.go src/`, "/p/src/a.go|/p/src/b.go"},
		{`cp /tmp/a.go .`, "/p/a.go"},
		{`cp -t src a.go b.go`, ""},
		{`mv a.go src/b.go`, "/p/a.go|/p/src/b.go"},
		{`mv a.go src/`, "/p/a.go|/p/src/a.go"},
		{`rm -f a.go b.go a.go`, "/p/a.go|/p/b.go"},
		{`rm -- -a.go`, "/p/-a.go"},
		{`rm -rf src`, ""},
		{`/bin/rm a.go`, "/p/a.go"},
		{`git mv a.go b.go`, "/p/a.go|/p/b.go"},
		{`git rm a.go`, "/p/a.go"},
		{`git rm --cached a.go`, ""},
		{`git restore a.go`, "/p/a.go"},
		{`git restore --source HEAD~1 a.go`, "/p/a.go"},
		{`git restore --staged a.go`, ""},
		{`git restore --staged --worktree a.go`, "/p/a.go"},
		{`git -C src checkout -- a.go`, "/p/src/a.go"},
		{`git -c core.pager=cat checkout HEAD -- a.go`, "/p/a.go"},
		{`git checkout main`, ""},

		// Folders
		{`cd src && echo x > a.go`, "/p/src/a.go"},
		{`(cd src && rm a.go); rm b.go`, "/p/src/a.go|/p/b.go"},
		{`cd "$DIR" && rm a.go /p/b.go`, "/p/b.go"},
		{`cd src; cd - ; rm a.go /p/b.go`, "/p/b.go"},
		{`cd; rm a.go /p/b.go`, "/p/b.go"},
		{`cd "$DIR"; cd /p/src; rm a.go`, "/p/src/a.go"},
		{`pushd src && rm a.go /p/b.go`, "/p/b.go"},

		// Words
		{`rm "$f" *.go ~/x.go ok.go`, "/p/ok.go"},
		{"rm `ls -t | head -1` \"${d}/x.go\" $(ls > b.go) ok.go", "/p/ok.go"},
		{`echo "a > b.go" 'rm c.go'`, ""},
		{`echo "a \" > b.go" && rm a.go`, "/p/a.go"},
		{`echo $'it\'s > b.go' && rm a.go`, "/p/a.go"},
		{`echo "${x:-"a}b"}" && rm a.go`, "/p/a.go"},
		{`echo ${x:-'}'\}} > a.go`, "/p/a.go"},
		{`rm 'my file.go' "файл.go" b\ c.go`, "/p/my file.go|/p/файл.go|/p/b c.go"},
		{"sed -i 's/a/b/' \\\n  a.go", "/p/a.go"},
		{strings.Repeat("echo x > log\n", 500) + "rm a.go", "/p/log|/p/a.go"},
		{"rm " + strings.Repeat("dir/", 100) + "a.go", "/p/" + strings.Repeat("dir/", 100) + "a.go"},

		// Structure
		{`echo rm a.go # rm b.go`, ""},
		{`if true; then rm a.go; fi`, "/p/a.go"},
		{`FOO=1 sudo rm a.go`, "/p/a.go"},
		{`case x in a) rm a.go;; esac`, "/p/a.go"},
		{"echo $((1 << 2)) > a.go\nrm b.go", "/p/a.go|/p/b.go"},
		{"for ((i = 9; i > 1; i--)); do rm a.go; done", "/p/a.go"},

		// Heredocs
		{"cat > a.go <<'EOF'\nrm b.go\nx > c.go\nEOF\nrm d.go", "/p/a.go|/p/d.go"},
		{"cat <<-EOF > a.go\n\trm b.go\n\tEOF\nrm c.go", "/p/a.go|/p/c.go"},
		{"cat <<A <<\"B C\" > a.go\nrm b.go\nA\nrm c.go\nB C\nrm d.go", "/p/a.go|/p/d.go"},
		{"git commit -m \"$(cat <<'EOF'\nsay \"hi\" > b.go, don't\nEOF\n)\" && rm a.go", "/p/a.go"},
	} {
		if got := strings.Join(shellChanges(c[0], "/p"), "|"); got != c[1] {
			t.Errorf("%s\n got %q\nwant %q", c[0], got, c[1])
		}
	}
}

func TestShellChangesWithoutAFolder(t *testing.T) {
	if got := strings.Join(shellChanges(`rm a.go /p/b.go`, ""), "|"); got != "/p/b.go" {
		t.Fatalf("%q", got)
	}
}

func TestShellChangesOnBrokenInput(t *testing.T) {
	limit := 400 * time.Millisecond
	if info, ok := debug.ReadBuildInfo(); ok && slices.Contains(info.Settings, debug.BuildSetting{Key: "-race", Value: "true"}) {
		limit *= 10 // everything takes longer then
	}
	many := ""
	for i := 0; i < 199; i++ {
		many += fmt.Sprint(" z", i)
	}
	for _, s := range []string{
		`"`, `'`, `\`, "`", `>`, `>&`, `<`, `$`, `$(`, `$((`, `((`, `${`, `$'`, `)`, `cd`, `git`, `git -C`, `sed -i -e`, `mv`, `cp a.go`,
		`cat <<`, "cat <<\n", "cat <<EOF\nrm a.go", `rm "a.go`, "rm \x00\xff",
		strings.Repeat("$(", 1e5), strings.Repeat(`"$(`, 1e5), strings.Repeat("${", 1e5), strings.Repeat("$((", 1e5),
		strings.Repeat("(", 1e5), strings.Repeat("( ", 1e5), strings.Repeat("rm a ", 1e6), strings.Repeat("rm a ", 5e4),
		strings.Repeat("a", 2e5), `"` + strings.Repeat("a", 2e5) + `"`,
		strings.Repeat("cat <<E ", 3e4) + "\nx\n", strings.Repeat("`", 1e5), strings.Repeat("rm a\n", 2e4),
		// Long paths, made over and over.
		strings.Repeat("cd a;", 5e4) + "rm x", "cd /" + strings.Repeat("n", 24e4) + "; rm" + strings.Repeat(" a", 5e3),
		"cd /" + strings.Repeat("n", 4000) + "; rm" + many + strings.Repeat(" z198", 5e4),
		"cp" + strings.Repeat(" a", 1e4) + " /" + strings.Repeat("n", 1e5) + "/",
	} {
		start := time.Now()
		got := shellChanges(s, "/p")
		if d := time.Since(start); d > limit {
			t.Errorf("%.20q took %v", s, d)
		}
		if len(got) > 200 {
			t.Errorf("%.20q gave %d paths", s, len(got))
		}
	}
}

func TestShellChangesHasLimits(t *testing.T) {
	many := "rm"
	for i := 0; i < 300; i++ {
		many += fmt.Sprintf(" f%d.go", i)
	}
	if got := shellChanges(many, "/p"); len(got) != 200 {
		t.Errorf("%d paths", len(got))
	}
	// The cut must not leave half a name at the end.
	long := "rm a.go\nrm " + strings.Repeat("x", 300<<10)
	if got := strings.Join(shellChanges(long, "/p"), "|"); got != "/p/a.go" {
		t.Errorf("%.40q", got)
	}
}
