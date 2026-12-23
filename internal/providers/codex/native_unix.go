//go:build !windows

package codex

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// shQuote wraps s in POSIX single quotes so spaces, quotes, &, |, $ and
// newlines are passed literally to the shell.
func shQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func unixWindowTitle(argv []string) string {
	if len(argv) == 0 {
		return "Simple Orchestrator"
	}
	name := filepath.Base(argv[0])
	if strings.TrimSpace(name) == "" || name == "." || name == "/" {
		return "Simple Orchestrator"
	}
	return "Simple Orchestrator · " + name
}

// writeUnixLaunchScript creates a temporary wrapper script that prepares the
// interactive terminal environment, records the worker PID (preserved by exec),
// and execs argv directly.
func writeUnixLaunchScript(dir string, argv []string) (scriptPath, pidPath string, err error) {
	if len(argv) == 0 {
		return "", "", errors.New("modo interativo: comando vazio")
	}

	pf, err := os.CreateTemp("", "myo-launch-*.pid")
	if err != nil {
		return "", "", err
	}
	pidPath = pf.Name()
	_ = pf.Close()

	sf, err := os.CreateTemp("", "myo-launch-*.sh")
	if err != nil {
		_ = os.Remove(pidPath)
		return "", "", err
	}
	scriptPath = sf.Name()

	var b strings.Builder
	b.WriteString("#!/bin/sh\n")
	fmt.Fprintf(&b, "printf '\\033]0;%%s\\007' %s\n", shQuote(unixWindowTitle(argv)))
	b.WriteString("unset NO_COLOR CLICOLOR\n")
	b.WriteString("export CI=true\n")
	b.WriteString("export COLORTERM=truecolor\n")
	b.WriteString("if [ \"${TERM:-}\" = \"dumb\" ]; then export TERM=xterm-256color; fi\n")
	if strings.TrimSpace(dir) != "" {
		fmt.Fprintf(&b, "cd %s || exit $?\n", shQuote(dir))
	}
	fmt.Fprintf(&b, "[ -f %s ] || exit 0\n", shQuote(pidPath))
	fmt.Fprintf(&b, "echo \"$$\" > %s\n", shQuote(pidPath))

	quoted := make([]string, len(argv))
	for i, a := range argv {
		quoted[i] = shQuote(a)
	}
	fmt.Fprintf(&b, "exec %s\n", strings.Join(quoted, " "))

	if _, err := sf.WriteString(b.String()); err != nil {
		_ = sf.Close()
		_ = os.Remove(scriptPath)
		_ = os.Remove(pidPath)
		return "", "", err
	}
	if err := sf.Close(); err != nil {
		_ = os.Remove(scriptPath)
		_ = os.Remove(pidPath)
		return "", "", err
	}
	if err := os.Chmod(scriptPath, 0o700); err != nil {
		_ = os.Remove(scriptPath)
		_ = os.Remove(pidPath)
		return "", "", err
	}
	return scriptPath, pidPath, nil
}

func waitUnixPID(pidPath string, timeout time.Duration) (int, error) {
	deadline := time.Now().Add(timeout)
	for {
		if data, err := os.ReadFile(pidPath); err == nil {
			s := strings.TrimSpace(string(data))
			if pid, perr := strconv.Atoi(s); perr == nil && pid > 0 {
				return pid, nil
			}
		}
		if time.Now().After(deadline) {
			return 0, errors.New("modo interativo: não foi possível capturar o PID do terminal")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func unixPIDAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	return syscall.Kill(pid, 0) == nil
}

func watchUnixPID(pid int, cleanup func()) (<-chan struct{}, func()) {
	exited := make(chan struct{})
	var cleanOnce sync.Once
	clean := func() {
		if cleanup != nil {
			cleanOnce.Do(cleanup)
		}
	}

	go func() {
		defer func() {
			clean()
			close(exited)
		}()
		t := time.NewTicker(200 * time.Millisecond)
		defer t.Stop()
		for range t.C {
			if !unixPIDAlive(pid) {
				return
			}
		}
	}()

	var killOnce sync.Once
	kill := func() {
		killOnce.Do(func() {
			if unixPIDAlive(pid) {
				_ = syscall.Kill(pid, syscall.SIGTERM)
				deadline := time.Now().Add(500 * time.Millisecond)
				for time.Now().Before(deadline) {
					if !unixPIDAlive(pid) {
						break
					}
					time.Sleep(50 * time.Millisecond)
				}
				if unixPIDAlive(pid) {
					_ = syscall.Kill(pid, syscall.SIGKILL)
				}
			}
			clean()
		})
	}
	return exited, kill
}
