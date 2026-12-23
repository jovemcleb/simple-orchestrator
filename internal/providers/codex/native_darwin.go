//go:build darwin

package codex

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

func appleScriptQuote(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	return strings.ReplaceAll(s, `"`, `\"`)
}

// DefaultNativeLauncher opens argv in a new macOS Terminal.app (or iTerm2) window
// via osascript running a wrapper script that records the real worker PID.
func DefaultNativeLauncher(dir string, argv []string) (<-chan struct{}, func(), error) {
	if len(argv) == 0 {
		return nil, nil, errors.New("modo interativo: comando vazio")
	}
	scriptPath, pidPath, err := writeUnixLaunchScript(dir, argv)
	if err != nil {
		return nil, nil, err
	}
	cleanup := func() {
		_ = os.Remove(scriptPath)
		_ = os.Remove(pidPath)
	}

	cmdStr := appleScriptQuote(shQuote(scriptPath))
	term := strings.ToLower(strings.TrimSpace(os.Getenv("SIMPLE_ORCHESTRATOR_TERMINAL")))
	var osaArgs []string
	if term == "iterm" || term == "iterm2" {
		osaArgs = []string{
			"-e", `tell application "iTerm"`,
			"-e", `activate`,
			"-e", fmt.Sprintf(`create window with default profile command "%s"`, cmdStr),
			"-e", `end tell`,
		}
	} else {
		osaArgs = []string{
			"-e", fmt.Sprintf(`tell application "Terminal" to do script "%s"`, cmdStr),
			"-e", `tell application "Terminal" to activate`,
		}
	}

	if out, err := exec.Command("osascript", osaArgs...).CombinedOutput(); err != nil {
		cleanup()
		msg := strings.TrimSpace(string(out))
		if msg != "" {
			return nil, nil, fmt.Errorf("osascript falhou ao abrir terminal: %w (%s)", err, msg)
		}
		return nil, nil, fmt.Errorf("osascript falhou ao abrir terminal: %w", err)
	}

	pid, err := waitUnixPID(pidPath, 15*time.Second)
	if err != nil {
		cleanup()
		return nil, nil, err
	}
	exited, kill := watchUnixPID(pid, cleanup)
	return exited, kill, nil
}
