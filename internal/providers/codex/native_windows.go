//go:build windows

package codex

import (
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"
)

const (
	createNewConsole         = 0x00000010
	createUnicodeEnvironment = 0x00000400
	createBreakawayFromJob   = 0x01000000
	processTerminate         = 0x0001
)

// interactiveEnv returns env prepared for an interactive TUI window: it sets
// CI=true so test runners (vitest, jest) do not hang in watch mode, while
// stripping non-interactive host markers (NO_COLOR, TERM=dumb, CLICOLOR=0) that
// parent CLIs like Codex set on tool subprocesses and that would otherwise turn
// the worker TUI monochrome.
func interactiveEnv(env []string) []string {
	out := make([]string, 0, len(env)+2)
	for _, kv := range env {
		u := strings.ToUpper(kv)
		switch {
		case strings.HasPrefix(u, "CI="),
			strings.HasPrefix(u, "NO_COLOR="),
			strings.HasPrefix(u, "COLORTERM="),
			u == "TERM=DUMB",
			u == "CLICOLOR=0":
			continue
		}
		out = append(out, kv)
	}
	return append(out, "CI=true", "COLORTERM=truecolor")
}

func nativeEnvBlock() []uint16 {
	var b []uint16
	for _, kv := range interactiveEnv(os.Environ()) {
		b = append(b, utf16.Encode([]rune(kv))...)
		b = append(b, 0)
	}
	return append(b, 0)
}

func commandLine(argv []string) string {
	quoted := make([]string, len(argv))
	for i, a := range argv {
		quoted[i] = syscall.EscapeArg(a)
	}
	return strings.Join(quoted, " ")
}

func psQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

// DefaultNativeLauncher starts argv in a new console window (Windows Terminal when
// it is the default terminal). CreateProcess is called directly because os/exec
// always redirects stdin to NUL, and the interactive CLIs require a real console.
// No shell parses the arguments, so the prompt is passed intact.
//
// The window must outlive the bridge. Hosts run commands inside a job object that
// is killed when the command ends; when that job forbids breakaway (Antigravity's
// run_command does), the window is created through WMI, outside the caller's job.
func DefaultNativeLauncher(dir string, argv []string) (<-chan struct{}, func(), error) {
	if wt := findWindowsTerminal(); wt != "" {
		if pid, script, err := createViaWT(wt, dir, argv); err == nil {
			h, err := syscall.OpenProcess(syscall.SYNCHRONIZE|processTerminate, false, pid)
			if err == nil {
				return watch(pid, h, func() { _ = os.Remove(script) })
			}
			_ = os.Remove(script)
		} else if errors.Is(err, errWTStarted) {
			return nil, nil, err
		}
	}
	if pid, h, err := createConsole(dir, argv, createNewConsole|createBreakawayFromJob); err == nil {
		return watch(pid, h, nil)
	}
	if pid, script, err := createViaWMI(dir, argv); err == nil {
		h, err := syscall.OpenProcess(syscall.SYNCHRONIZE|processTerminate, false, pid)
		if err == nil {
			return watch(pid, h, func() { _ = os.Remove(script) })
		}
	}
	// Last resort: the window works but closes when the caller's job ends.
	pid, h, err := createConsole(dir, argv, createNewConsole)
	if err != nil {
		return nil, nil, err
	}
	return watch(pid, h, nil)
}

func createConsole(dir string, argv []string, flags uint32) (uint32, syscall.Handle, error) {
	cmdLine, err := syscall.UTF16PtrFromString(commandLine(argv))
	if err != nil {
		return 0, 0, err
	}
	var dirPtr *uint16
	if dir != "" {
		if dirPtr, err = syscall.UTF16PtrFromString(dir); err != nil {
			return 0, 0, err
		}
	}
	env := nativeEnvBlock()
	si := &syscall.StartupInfo{}
	si.Cb = uint32(unsafe.Sizeof(*si))
	pi := &syscall.ProcessInformation{}
	if err := syscall.CreateProcess(nil, cmdLine, nil, nil, false, flags|createUnicodeEnvironment, &env[0], dirPtr, si, pi); err != nil {
		return 0, 0, err
	}
	_ = syscall.CloseHandle(pi.Thread)
	return pi.ProcessId, pi.Process, nil
}

// wrapperScript runs argv in the wrapper's own console and waits for it. It uses
// ProcessStartInfo with a prebuilt argument string, so PowerShell never
// re-parses the prompt. When pidFile is set, it records the CLI's PID there so
// the caller can watch the CLI itself rather than the wrapper.
func wrapperScript(dir string, argv []string, pidFile string) string {
	var b strings.Builder
	b.WriteString("$env:CI = 'true'\n")
	b.WriteString("Remove-Item Env:NO_COLOR -ErrorAction SilentlyContinue\n")
	b.WriteString("if ($env:TERM -eq 'dumb') { Remove-Item Env:TERM -ErrorAction SilentlyContinue }\n")
	b.WriteString("if ($env:CLICOLOR -eq '0') { Remove-Item Env:CLICOLOR -ErrorAction SilentlyContinue }\n")
	b.WriteString("$env:COLORTERM = 'truecolor'\n")
	// Windows Terminal and WMI start the wrapper with their own environment;
	// keep the bridge's PATH so the CLI finds the same tools (node, git, python).
	if p := os.Getenv("PATH"); p != "" {
		fmt.Fprintf(&b, "$env:PATH = %s\n", psQuote(p))
	}
	fmt.Fprintf(&b, "$psi = New-Object System.Diagnostics.ProcessStartInfo\n$psi.FileName = %s\n", psQuote(argv[0]))
	fmt.Fprintf(&b, "$psi.Arguments = %s\n", psQuote(commandLine(argv[1:])))
	if dir != "" {
		fmt.Fprintf(&b, "$psi.WorkingDirectory = %s\n", psQuote(dir))
	}
	b.WriteString("$psi.UseShellExecute = $false\n$p = [System.Diagnostics.Process]::Start($psi)\n")
	if pidFile != "" {
		fmt.Fprintf(&b, "[System.IO.File]::WriteAllText(%s, [string]$p.Id)\n[System.IO.File]::Move(%s, %s)\n", psQuote(pidFile+".tmp"), psQuote(pidFile+".tmp"), psQuote(pidFile))
	}
	b.WriteString("$p.WaitForExit()\nexit $p.ExitCode\n")
	return b.String()
}

func writeWrapperScript(dir string, argv []string, pidFile string) (string, error) {
	tmp := filepath.Join(os.TempDir(), "SimpleOrchestrator-launch")
	if err := os.MkdirAll(tmp, 0o755); err != nil {
		return "", err
	}
	script := filepath.Join(tmp, fmt.Sprintf("launch-%d.ps1", time.Now().UnixNano()))
	// UTF-8 with BOM so Windows PowerShell 5.1 reads non-ASCII prompts correctly.
	if err := os.WriteFile(script, append([]byte{0xEF, 0xBB, 0xBF}, wrapperScript(dir, argv, pidFile)...), 0o644); err != nil {
		return "", err
	}
	return script, nil
}

// windowsPowerShellProfile is the fixed GUID Windows Terminal gives its built-in
// "Windows PowerShell" profile; an unknown GUID falls back to the default profile.
const windowsPowerShellProfile = "{61c54bbd-c2c6-5271-96e7-009a87ff44bf}"

// findWindowsTerminal returns wt.exe unless SIMPLE_ORCHESTRATOR_CONSOLE=classic.
func findWindowsTerminal() string {
	if strings.EqualFold(strings.TrimSpace(os.Getenv("SIMPLE_ORCHESTRATOR_CONSOLE")), "classic") {
		return ""
	}
	p, err := exec.LookPath("wt.exe")
	if err != nil {
		return ""
	}
	return p
}

// wtArgs opens a new Windows Terminal window with the PowerShell profile and a
// fixed title (the CLIs' own shell commands would otherwise rename the tab). The
// prompt never appears here: wt treats ';' as a command separator, so argv lives
// in the wrapper script.
func wtArgs(dir, title, script string) []string {
	args := []string{"-w", "new", "new-tab", "-p", windowsPowerShellProfile, "--title", title, "--suppressApplicationTitle"}
	if dir != "" {
		args = append(args, "-d", dir)
	}
	return append(args, "powershell.exe", "-NoLogo", "-NoProfile", "-ExecutionPolicy", "Bypass", "-File", script)
}

func windowTitle(argv []string) string {
	name := strings.TrimSuffix(strings.ToLower(filepath.Base(argv[0])), ".exe")
	for _, a := range argv[1:] {
		if strings.Contains(strings.ToLower(a), "codex") && strings.HasSuffix(strings.ToLower(a), ".js") {
			name = "codex"
		}
	}
	return "Simple Orchestrator · " + name
}

// runWTDirect tries to invoke wt.exe with breakaway from the host job.
func runWTDirect(wt string, args []string) error {
	wtCmd := exec.Command(wt, args...)
	wtCmd.Env = interactiveEnv(os.Environ())
	wtCmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createBreakawayFromJob}
	return wtCmd.Run()
}

// runWTViaWMI invokes wt.exe outside the caller's job/session restrictions via WMI.
func runWTViaWMI(wt string, args []string) error {
	quoted := make([]string, 0, len(args)+1)
	quoted = append(quoted, "& "+psQuote(wt))
	for _, a := range args {
		quoted = append(quoted, psQuote(a))
	}
	psCmd := commandLine([]string{"powershell.exe", "-NoLogo", "-NoProfile", "-NonInteractive", "-WindowStyle", "Hidden", "-EncodedCommand", encodeUTF16Base64(strings.Join(quoted, " "))})
	create := fmt.Sprintf("$r = Invoke-CimMethod -ClassName Win32_Process -MethodName Create -Arguments @{CommandLine=%s}; \"$($r.ReturnValue)\"", psQuote(psCmd))
	out, err := exec.Command("powershell.exe", "-NoLogo", "-NoProfile", "-NonInteractive", "-EncodedCommand", encodeUTF16Base64(create)).Output()
	if err != nil {
		return err
	}
	if strings.TrimSpace(string(out)) != "0" {
		return fmt.Errorf("Win32_Process.Create(wt) falhou: %q", strings.TrimSpace(string(out)))
	}
	return nil
}

const (
	wtDirectProbeTimeout = 15 * time.Second
	wtPIDTimeout         = 120 * time.Second
)

func waitForPIDFile(pidFile string, timeout time.Duration) (uint32, bool) {
	for deadline := time.Now().Add(timeout); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		b, err := os.ReadFile(pidFile)
		if err != nil {
			continue
		}
		pid, err := strconv.ParseUint(strings.TrimSpace(string(b)), 10, 32)
		if err != nil {
			return 0, false
		}
		return uint32(pid), true
	}
	return 0, false
}

// createViaWT starts argv inside Windows Terminal and returns the CLI's PID.
// The window belongs to the Windows Terminal process, so it outlives the
// caller's job like the WMI path, and closing the tab ends the CLI.
// Inside restrictive host jobs (Antigravity, Codex), wt.exe's MSIX alias may
// exit 0 without opening a tab, so if no PID appears within 15s it falls back
// to WMI before waiting up to wtPIDTimeout.
func createViaWT(wt, dir string, argv []string) (uint32, string, error) {
	if !filepath.IsAbs(argv[0]) {
		if p, err := exec.LookPath(argv[0]); err == nil {
			argv = append([]string{p}, argv[1:]...)
		}
	}
	pidFile := filepath.Join(os.TempDir(), "SimpleOrchestrator-launch", fmt.Sprintf("pid-%d.txt", time.Now().UnixNano()))
	script, err := writeWrapperScript(dir, argv, pidFile)
	if err != nil {
		return 0, "", err
	}
	args := wtArgs(dir, windowTitle(argv), script)
	defer os.Remove(pidFile)

	if err := runWTDirect(wt, args); err == nil {
		if pid, ok := waitForPIDFile(pidFile, wtDirectProbeTimeout); ok {
			return pid, script, nil
		}
	}
	if err := runWTViaWMI(wt, args); err != nil {
		_ = os.Remove(script)
		return 0, "", err
	}
	if pid, ok := waitForPIDFile(pidFile, wtPIDTimeout); ok {
		return pid, script, nil
	}
	// The script is left in place: a late wrapper may still need it.
	return 0, "", errWTStarted
}

// errWTStarted means wt accepted the window but the CLI PID never showed up;
// the caller must not open a second window, or the task could run twice.
var errWTStarted = errors.New("o Windows Terminal abriu a janela, mas a ponte não conseguiu acompanhar a CLI (PID não informado em 120s); feche essa janela e delegue de novo, ou use SIMPLE_ORCHESTRATOR_CONSOLE=classic")

// createViaWMI asks the WMI service to start the PowerShell wrapper outside the
// caller's job.
func createViaWMI(dir string, argv []string) (uint32, string, error) {
	script, err := writeWrapperScript(dir, argv, "")
	if err != nil {
		return 0, "", err
	}
	wrapper := commandLine([]string{"powershell.exe", "-NoLogo", "-NoProfile", "-ExecutionPolicy", "Bypass", "-File", script})
	wd := dir
	if wd == "" {
		wd, _ = os.Getwd()
	}
	create := fmt.Sprintf("$r = Invoke-CimMethod -ClassName Win32_Process -MethodName Create -Arguments @{CommandLine=%s; CurrentDirectory=%s}; \"$($r.ReturnValue) $($r.ProcessId)\"", psQuote(wrapper), psQuote(wd))
	out, err := exec.Command("powershell.exe", "-NoLogo", "-NoProfile", "-NonInteractive", "-EncodedCommand", encodeUTF16Base64(create)).Output()
	if err != nil {
		_ = os.Remove(script)
		return 0, "", err
	}
	fields := strings.Fields(string(out))
	if len(fields) < 2 || fields[0] != "0" {
		_ = os.Remove(script)
		return 0, "", fmt.Errorf("Win32_Process.Create falhou: %q", strings.TrimSpace(string(out)))
	}
	pid, err := strconv.ParseUint(fields[len(fields)-1], 10, 32)
	if err != nil {
		_ = os.Remove(script)
		return 0, "", err
	}
	return uint32(pid), script, nil
}

func encodeUTF16Base64(s string) string {
	u := utf16.Encode([]rune(s))
	b := make([]byte, 0, len(u)*2)
	for _, c := range u {
		b = append(b, byte(c), byte(c>>8))
	}
	return base64.StdEncoding.EncodeToString(b)
}

func watch(pid uint32, h syscall.Handle, cleanup func()) (<-chan struct{}, func(), error) {
	done := make(chan struct{})
	go func() {
		_, _ = syscall.WaitForSingleObject(h, syscall.INFINITE)
		_ = syscall.CloseHandle(h)
		if cleanup != nil {
			cleanup()
		}
		close(done)
	}()
	kill := func() {
		_ = exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(int(pid))).Run()
	}
	return done, kill, nil
}
