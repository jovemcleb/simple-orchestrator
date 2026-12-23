//go:build !windows

package codex

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// codexThreadLocked reports whether another process holds an OS lock on
// thread-writer-locks/<id>.lock. On Unix it probes with a non-blocking flock.
func codexThreadLocked(sessionID string) bool {
	home := strings.TrimSpace(os.Getenv("CODEX_HOME"))
	if home == "" {
		h, _ := os.UserHomeDir()
		home = filepath.Join(h, ".codex")
	}
	p := filepath.Join(home, "thread-writer-locks", sessionID+".lock")
	f, err := os.OpenFile(p, os.O_RDWR, 0)
	if err != nil {
		return false
	}
	defer f.Close()
	err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if err != nil {
		return errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN)
	}
	_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	return false
}
