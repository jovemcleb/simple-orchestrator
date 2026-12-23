//go:build windows

package monitor

import "os/exec"

// OpenTerminal is the default Opener. It starts the terminal and does not wait for it.
func OpenTerminal(title, logPath string) error {
	cmd := terminalCommand(exec.LookPath, title, logPath)
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}
