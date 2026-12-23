//go:build windows

package antigravity

import (
	"context"
	"encoding/json"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
)

var (
	reCSRFToken  = regexp.MustCompile(`--csrf_token\s+(\S+)`)
	reAppDataDir = regexp.MustCompile(`--app_data_dir\s+antigravity(\s|$)`)
)

// ideLanguageServers locates running Antigravity IDE language servers on Windows.
func ideLanguageServers(ctx context.Context) []ideEndpoint {
	ps := exec.CommandContext(ctx, "powershell.exe", "-NoLogo", "-NoProfile", "-NonInteractive", "-Command",
		`Get-CimInstance Win32_Process -Filter "Name='language_server.exe'" | Select-Object ProcessId,CommandLine | ConvertTo-Json -Compress`)
	psOut, err := ps.Output()
	if err != nil {
		return nil
	}
	raw := strings.TrimSpace(string(psOut))
	if raw == "" {
		return nil
	}
	type procInfo struct {
		ProcessId   int    `json:"ProcessId"`
		CommandLine string `json:"CommandLine"`
	}
	var procs []procInfo
	if strings.HasPrefix(raw, "{") {
		var single procInfo
		if json.Unmarshal([]byte(raw), &single) == nil {
			procs = []procInfo{single}
		}
	} else {
		_ = json.Unmarshal([]byte(raw), &procs)
	}
	if len(procs) == 0 {
		return nil
	}
	nsOut, err := exec.CommandContext(ctx, "netstat", "-ano", "-p", "TCP").Output()
	if err != nil {
		return nil
	}
	lines := strings.Split(string(nsOut), "\n")
	var found []ideEndpoint
	for _, p := range procs {
		m := reCSRFToken.FindStringSubmatch(p.CommandLine)
		if len(m) < 2 || !reAppDataDir.MatchString(p.CommandLine) {
			continue
		}
		pidStr := strconv.Itoa(p.ProcessId)
		for _, line := range lines {
			parts := strings.Fields(line)
			if len(parts) >= 5 && parts[len(parts)-1] == pidStr && parts[len(parts)-2] == "LISTENING" && strings.HasPrefix(parts[1], "127.0.0.1:") {
				port := strings.TrimPrefix(parts[1], "127.0.0.1:")
				found = append(found, ideEndpoint{Port: port, Token: m[1]})
			}
		}
	}
	return found
}
