//go:build windows

package codex

import (
	"os"
	"path/filepath"
	"strings"
)

// codexThreadLocked reports whether another process (Codex Desktop, the VS Code
// extension or another Codex window) holds the conversation. Codex keeps an OS
// lock on thread-writer-locks/<id>.lock while a thread is open, and a second
// client blocks on "This conversation is open in another app".
func codexThreadLocked(sessionID string) bool {
	home := strings.TrimSpace(os.Getenv("CODEX_HOME"))
	if home == "" {
		h, _ := os.UserHomeDir()
		home = filepath.Join(h, ".codex")
	}
	p := filepath.Join(home, "thread-writer-locks", sessionID+".lock")
	if _, err := os.Stat(p); err != nil {
		return false
	}
	_, err := os.ReadFile(p)
	return err != nil
}
