//go:build darwin

package monitor

import (
	"fmt"
	"os/exec"
	"strings"
)

func shQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func appleScriptQuote(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	return strings.ReplaceAll(s, `"`, `\"`)
}

// OpenTerminal opens Terminal.app following logPath with tail -f.
func OpenTerminal(title, logPath string) error {
	shellCmd := fmt.Sprintf("printf '\\033]0;%%s\\007' %s; tail -n +1 -f %s", shQuote(title), shQuote(logPath))
	cmd := exec.Command("osascript",
		"-e", fmt.Sprintf(`tell application "Terminal" to do script "%s"`, appleScriptQuote(shellCmd)),
		"-e", `tell application "Terminal" to activate`,
	)
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}
