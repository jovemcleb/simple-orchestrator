//go:build linux

package monitor

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

var defaultLinuxTerminals = []string{
	"x-terminal-emulator",
	"gnome-terminal",
	"konsole",
	"kitty",
	"alacritty",
	"wezterm",
	"xfce4-terminal",
	"xterm",
}

func shQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func linuxTermArgs(bin, title string, execArgs []string) []string {
	switch strings.ToLower(filepath.Base(bin)) {
	case "gnome-terminal":
		return append([]string{"--title=" + title, "--"}, execArgs...)
	case "konsole":
		return append([]string{"--title", title, "-e"}, execArgs...)
	case "kitty":
		return append([]string{"--title", title}, execArgs...)
	case "alacritty":
		return append([]string{"--title", title, "-e"}, execArgs...)
	case "wezterm":
		return append([]string{"start", "--"}, execArgs...)
	case "xfce4-terminal":
		return append([]string{"--title=" + title, "-x"}, execArgs...)
	case "xterm":
		return append([]string{"-T", title, "-e"}, execArgs...)
	default:
		return append([]string{"-e"}, execArgs...)
	}
}

// OpenTerminal opens an available Linux terminal emulator following logPath with tail -f.
func OpenTerminal(title, logPath string) error {
	override := strings.TrimSpace(os.Getenv("SIMPLE_ORCHESTRATOR_TERMINAL"))
	if strings.TrimSpace(os.Getenv("DISPLAY")) == "" &&
		strings.TrimSpace(os.Getenv("WAYLAND_DISPLAY")) == "" &&
		override == "" {
		return fmt.Errorf("ambiente gráfico não detectado; acompanhe o log em %s", logPath)
	}
	shellCmd := fmt.Sprintf("printf '\\033]0;%%s\\007' %s; tail -n +1 -f %s", shQuote(title), shQuote(logPath))
	execArgs := []string{"sh", "-c", shellCmd}

	var bin string
	var err error
	if override != "" {
		bin, err = exec.LookPath(override)
		if err != nil {
			return fmt.Errorf("terminal %q não encontrado; acompanhe o log em %s", override, logPath)
		}
	} else {
		for _, candidate := range defaultLinuxTerminals {
			if p, lerr := exec.LookPath(candidate); lerr == nil {
				bin = p
				break
			}
		}
		if bin == "" {
			return fmt.Errorf("nenhum emulador de terminal Linux encontrado; acompanhe o log em %s", logPath)
		}
	}

	cmd := exec.Command(bin, linuxTermArgs(bin, title, execArgs)...)
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}
