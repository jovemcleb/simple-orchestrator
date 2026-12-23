//go:build linux

package monitor

import (
	"slices"
	"strings"
	"testing"
)

func TestLinuxTermArgs(t *testing.T) {
	t.Parallel()
	execArgs := []string{"sh", "-c", "tail -n +1 -f /tmp/x.live.log"}
	cases := []struct {
		bin  string
		want []string
	}{
		{"/usr/bin/gnome-terminal", []string{"--title=T", "--", "sh", "-c", "tail -n +1 -f /tmp/x.live.log"}},
		{"/usr/bin/konsole", []string{"--title", "T", "-e", "sh", "-c", "tail -n +1 -f /tmp/x.live.log"}},
		{"/usr/bin/kitty", []string{"--title", "T", "sh", "-c", "tail -n +1 -f /tmp/x.live.log"}},
		{"/usr/bin/alacritty", []string{"--title", "T", "-e", "sh", "-c", "tail -n +1 -f /tmp/x.live.log"}},
		{"/usr/bin/wezterm", []string{"start", "--", "sh", "-c", "tail -n +1 -f /tmp/x.live.log"}},
		{"/usr/bin/xfce4-terminal", []string{"--title=T", "-x", "sh", "-c", "tail -n +1 -f /tmp/x.live.log"}},
		{"/usr/bin/xterm", []string{"-T", "T", "-e", "sh", "-c", "tail -n +1 -f /tmp/x.live.log"}},
		{"/usr/bin/x-terminal-emulator", []string{"-e", "sh", "-c", "tail -n +1 -f /tmp/x.live.log"}},
	}
	for _, tc := range cases {
		if got := linuxTermArgs(tc.bin, "T", execArgs); !slices.Equal(got, tc.want) {
			t.Errorf("linuxTermArgs(%q) = %v, want %v", tc.bin, got, tc.want)
		}
	}
}

func TestOpenTerminal_HeadlessReturnsHelpfulError(t *testing.T) {
	t.Setenv("DISPLAY", "")
	t.Setenv("WAYLAND_DISPLAY", "")
	t.Setenv("SIMPLE_ORCHESTRATOR_TERMINAL", "")
	err := OpenTerminal("t", "/tmp/x.live.log")
	if err == nil || !strings.Contains(err.Error(), "/tmp/x.live.log") {
		t.Fatalf("expected helpful error mentioning log path, got %v", err)
	}
}
