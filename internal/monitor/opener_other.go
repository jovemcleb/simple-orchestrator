//go:build !windows && !darwin && !linux

package monitor

import "fmt"

// OpenTerminal reports that live log tailing in a new terminal is not yet wired
// for this platform; callers continue writing to logPath.
func OpenTerminal(title, logPath string) error {
	return fmt.Errorf("abertura automática de terminal ainda não suportada neste SO; acompanhe o log em %s", logPath)
}
