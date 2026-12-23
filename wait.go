package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// An idle session runs no tools, so no ordinary hook can hand it a message.
// Claude Code therefore starts `claude-net hook wait` in the background each
// time the main session stops; exiting with code 2 wakes the session.

func waiterFile(session string) (string, error) {
	dir, err := mailDir(session, mainBox)
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(dir), "waiter"), nil
}

func alive(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || err == syscall.EPERM
}

// canWake reports whether a listener is running for the session.
func canWake(session string) bool {
	f, err := waiterFile(session)
	if err != nil {
		return false
	}
	raw, err := os.ReadFile(f)
	if err != nil {
		return false
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	return err == nil && pid > 1 && alive(pid)
}

// ancestors are the processes whose end means that the session is gone: our
// parent, and its parent in case ours is only a shell.
func ancestors() []int {
	out := []int{os.Getppid()}
	raw, err := exec.Command("ps", "-o", "ppid=", "-p", strconv.Itoa(out[0])).Output()
	if err == nil {
		if pid, err := strconv.Atoi(strings.TrimSpace(string(raw))); err == nil && pid > 1 {
			out = append(out, pid)
		}
	}
	return out
}

// hookWait blocks until there is mail for the main session. It returns the
// process exit code.
func hookWait(in io.Reader, errOut io.Writer) int {
	var h struct {
		Session string `json:"session_id"`
	}
	if json.NewDecoder(in).Decode(&h) != nil {
		return 0
	}
	file, err := waiterFile(h.Session)
	if err != nil || os.MkdirAll(filepath.Dir(file), 0o700) != nil || ownFolders(filepath.Join(filepath.Dir(file), mainBox)) != nil {
		return 0
	}
	me := strconv.Itoa(os.Getpid())
	if os.WriteFile(file, []byte(me), 0o600) != nil {
		return 0
	}
	parent := os.Getppid()
	parents := ancestors()
	for {
		// A later listener replaces this one, so they never pile up.
		if raw, err := os.ReadFile(file); err != nil || string(raw) != me {
			return 0
		}
		// Orphans are adopted by another process, so a new parent also means that
		// the session is gone.
		if parent <= 1 || os.Getppid() != parent {
			os.Remove(file)
			return 0
		}
		for _, p := range parents {
			if !alive(p) {
				os.Remove(file)
				return 0
			}
		}
		if ms := takeMail(h.Session, mainBox); len(ms) > 0 {
			os.Remove(file)
			fmt.Fprintln(errOut, mailText(ms))
			return 2
		}
		time.Sleep(500 * time.Millisecond)
	}
}
