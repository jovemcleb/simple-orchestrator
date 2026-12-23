//go:build !windows

package codex

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestCodexThreadLocked_HeldFlockReturnsTrue(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CODEX_HOME", home)
	locksDir := filepath.Join(home, "thread-writer-locks")
	if err := os.MkdirAll(locksDir, 0o755); err != nil {
		t.Fatalf("MkdirAll error = %v", err)
	}
	lockPath := filepath.Join(locksDir, "busy.lock")
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatalf("OpenFile error = %v", err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		t.Fatalf("Flock acquire error = %v", err)
	}
	if !codexThreadLocked("busy") {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		_ = f.Close()
		t.Fatal("expected codexThreadLocked to return true while flock is held")
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_UN); err != nil {
		_ = f.Close()
		t.Fatalf("Flock release error = %v", err)
	}
	_ = f.Close()
	if codexThreadLocked("busy") {
		t.Fatal("expected codexThreadLocked to return false after flock is released")
	}
}
