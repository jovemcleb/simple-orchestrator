//go:build linux

package codex

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestLinuxTerminalCommand(t *testing.T) {
	t.Parallel()

	// Override wins over auto-detection.
	cmd, err := linuxTerminalCommand(func(name string) (string, error) {
		if name == "kitty" {
			return "/usr/bin/kitty", nil
		}
		return "", errors.New("not found")
	}, "kitty", "Simple Orchestrator · codex", "/tmp/run.sh")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := []string{"/usr/bin/kitty", "--title", "Simple Orchestrator · codex", "/tmp/run.sh"}
	if !slices.Equal(cmd.Args, want) {
		t.Fatalf("override args = %v, want %v", cmd.Args, want)
	}

	// Auto-detect picks first available in preference order (gnome-terminal before xterm).
	cmd, err = linuxTerminalCommand(func(name string) (string, error) {
		if name == "gnome-terminal" || name == "xterm" {
			return "/usr/bin/" + name, nil
		}
		return "", errors.New("not found")
	}, "", "T", "/tmp/run.sh")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want = []string{"/usr/bin/gnome-terminal", "--title=T", "--", "/tmp/run.sh"}
	if !slices.Equal(cmd.Args, want) {
		t.Fatalf("auto-detect args = %v, want %v", cmd.Args, want)
	}

	// Falls back to xterm.
	cmd, err = linuxTerminalCommand(func(name string) (string, error) {
		if name == "xterm" {
			return "/usr/bin/xterm", nil
		}
		return "", errors.New("not found")
	}, "", "T", "/tmp/run.sh")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want = []string{"/usr/bin/xterm", "-T", "T", "-e", "/tmp/run.sh"}
	if !slices.Equal(cmd.Args, want) {
		t.Fatalf("xterm args = %v, want %v", cmd.Args, want)
	}

	// Returns helpful error when none exist.
	_, err = linuxTerminalCommand(func(string) (string, error) {
		return "", errors.New("not found")
	}, "", "T", "/tmp/run.sh")
	if err == nil || !strings.Contains(err.Error(), "--no-watch") {
		t.Fatalf("expected error suggesting --no-watch, got %v", err)
	}
}

func TestWriteUnixLaunchScript_PreservesSpecialChars(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	outPath := filepath.Join(dir, "arg.txt")
	special := "linha 1\nlinha 2 com 'aspas', \"duplas\", & | $VAR"
	scriptPath, pidPath, err := writeUnixLaunchScript(dir, []string{"/bin/sh", "-c", "printf '%s' \"$1\" > \"$2\"", "--", special, outPath})
	if err != nil {
		t.Fatalf("writeUnixLaunchScript error = %v", err)
	}
	defer os.Remove(scriptPath)
	defer os.Remove(pidPath)

	info, err := os.Stat(scriptPath)
	if err != nil {
		t.Fatalf("stat script: %v", err)
	}
	if info.Mode().Perm()&0o100 == 0 {
		t.Fatalf("script must be executable, mode = %v", info.Mode())
	}

	if err := exec.Command(scriptPath).Run(); err != nil {
		t.Fatalf("running launch script failed: %v", err)
	}
	out, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("reading output file failed: %v", err)
	}
	if string(out) != special {
		t.Fatalf("output = %q, want %q", string(out), special)
	}
	pidBytes, err := os.ReadFile(pidPath)
	if err != nil || strings.TrimSpace(string(pidBytes)) == "" {
		t.Fatalf("expected PID recorded in %s, got %q err=%v", pidPath, string(pidBytes), err)
	}
}
