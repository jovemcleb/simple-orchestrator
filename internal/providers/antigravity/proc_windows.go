//go:build windows

package antigravity

import (
	"fmt"
	"os/exec"
	"strings"
)

// agyConversationOpen reports whether another agy process was started on this
// conversation. Unlike Codex, agy does not lock a conversation: a second window
// only warns ("Conversation already open") and both rewrite the transcript.
// Conversations open in the Antigravity IDE are not detected here.
func agyConversationOpen(sessionID string) bool {
	script := fmt.Sprintf("@(Get-CimInstance Win32_Process -Filter \"Name='agy.exe'\" | Where-Object { $_.CommandLine -like '*%s*' }).Count", strings.ReplaceAll(sessionID, "'", ""))
	out, err := exec.Command("powershell.exe", "-NoLogo", "-NoProfile", "-NonInteractive", "-Command", script).Output()
	if err != nil {
		return false
	}
	return strings.TrimSpace(string(out)) != "0" && strings.TrimSpace(string(out)) != ""
}
