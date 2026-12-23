//go:build !windows

package antigravity

import (
	"os/exec"
	"path/filepath"
	"strings"
)

// agyConversationOpen reports whether another agy process was started on this
// conversation by inspecting running process command lines via ps.
func agyConversationOpen(sessionID string) bool {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return false
	}
	out, err := exec.Command("ps", "-eo", "args=").Output()
	if err != nil {
		return false
	}
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || !strings.Contains(line, sessionID) {
			continue
		}
		lower := strings.ToLower(line)
		if strings.Contains(lower, "simple-orchestrator") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) == 0 || filepath.Base(fields[0]) == "ps" {
			continue
		}
		if strings.Contains(lower, "agy") {
			return true
		}
	}
	return false
}
