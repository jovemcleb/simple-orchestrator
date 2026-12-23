//go:build linux

package codex

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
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

func linuxTerminalArgs(bin, title string, execArgs []string) []string {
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

func linuxTerminalCommand(lookPath func(string) (string, error), override, title, scriptPath string) (*exec.Cmd, error) {
	override = strings.TrimSpace(override)
	if override != "" {
		bin, err := lookPath(override)
		if err != nil {
			return nil, fmt.Errorf("terminal configurado em SIMPLE_ORCHESTRATOR_TERMINAL (%q) não encontrado: %w", override, err)
		}
		return exec.Command(bin, linuxTerminalArgs(bin, title, []string{scriptPath})...), nil
	}
	for _, candidate := range defaultLinuxTerminals {
		if bin, err := lookPath(candidate); err == nil {
			return exec.Command(bin, linuxTerminalArgs(bin, title, []string{scriptPath})...), nil
		}
	}
	return nil, errors.New("nenhum emulador de terminal Linux encontrado (instale xterm/gnome-terminal/kitty/etc., defina SIMPLE_ORCHESTRATOR_TERMINAL ou use --no-watch)")
}

// DefaultNativeLauncher opens argv in a Linux terminal emulator running a
// wrapper script that records the real worker PID.
func DefaultNativeLauncher(dir string, argv []string) (<-chan struct{}, func(), error) {
	if len(argv) == 0 {
		return nil, nil, errors.New("modo interativo: comando vazio")
	}
	if strings.TrimSpace(os.Getenv("DISPLAY")) == "" &&
		strings.TrimSpace(os.Getenv("WAYLAND_DISPLAY")) == "" &&
		strings.TrimSpace(os.Getenv("SIMPLE_ORCHESTRATOR_TERMINAL")) == "" {
		return nil, nil, errors.New("ambiente gráfico não detectado (DISPLAY e WAYLAND_DISPLAY vazios); use --no-watch")
	}
	scriptPath, pidPath, err := writeUnixLaunchScript(dir, argv)
	if err != nil {
		return nil, nil, err
	}
	cleanup := func() {
		_ = os.Remove(scriptPath)
		_ = os.Remove(pidPath)
	}

	cmd, err := linuxTerminalCommand(exec.LookPath, os.Getenv("SIMPLE_ORCHESTRATOR_TERMINAL"), unixWindowTitle(argv), scriptPath)
	if err != nil {
		cleanup()
		return nil, nil, err
	}
	if err := cmd.Start(); err != nil {
		cleanup()
		return nil, nil, fmt.Errorf("falha ao abrir terminal Linux (%s): %w", cmd.Path, err)
	}
	go func() { _ = cmd.Wait() }()

	pid, err := waitUnixPID(pidPath, 15*time.Second)
	if err != nil {
		cleanup()
		return nil, nil, err
	}
	exited, kill := watchUnixPID(pid, cleanup)
	return exited, kill, nil
}
