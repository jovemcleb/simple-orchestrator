//go:build windows

package main

import (
	"encoding/base64"
	"encoding/xml"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"unicode/utf16"
)

const (
	createNewProcessGroup  = 0x00000200
	createBreakawayFromJob = 0x01000000
	createNoWindow         = 0x08000000
	processQueryLimited    = 0x1000
	waitTimeout            = 0x00000102
)

// startDetachedProcess runs the child with a hidden console that outlives the
// caller. Hosts run commands inside a job killed when the command ends, so it
// first tries to break away from the job and falls back to WMI, which creates
// the process outside the caller's job (Antigravity's job forbids breakaway).
func startDetachedProcess(exe string, args []string, dir string) (int, string, error) {
	c := exec.Command(exe, args...)
	c.Dir = dir
	c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow | createNewProcessGroup | createBreakawayFromJob}
	if err := c.Start(); err == nil {
		pid := c.Process.Pid
		_ = c.Process.Release()
		return pid, "breakaway", nil
	}
	pid, err := startViaWMI(exe, args, dir)
	if err != nil {
		return 0, "", err
	}
	return pid, "wmi", nil
}

func startViaWMI(exe string, args []string, dir string) (int, error) {
	parts := []string{syscall.EscapeArg(exe)}
	for _, a := range args {
		parts = append(parts, syscall.EscapeArg(a))
	}
	q := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }
	script := fmt.Sprintf("$su = New-CimInstance -ClassName Win32_ProcessStartup -ClientOnly -Property @{ShowWindow=[uint16]0}; "+
		"$r = Invoke-CimMethod -ClassName Win32_Process -MethodName Create -Arguments @{CommandLine=%s; CurrentDirectory=%s; ProcessStartupInformation=$su}; "+
		"\"$($r.ReturnValue) $($r.ProcessId)\"", q(strings.Join(parts, " ")), q(dir))
	c := exec.Command("powershell.exe", "-NoLogo", "-NoProfile", "-NonInteractive", "-EncodedCommand", encodePS(script))
	c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow}
	out, err := c.Output()
	if err != nil {
		return 0, err
	}
	f := strings.Fields(string(out))
	if len(f) < 2 || f[0] != "0" {
		return 0, fmt.Errorf("Win32_Process.Create falhou: %q", strings.TrimSpace(string(out)))
	}
	return strconv.Atoi(f[len(f)-1])
}

func isProcessAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	h, err := syscall.OpenProcess(syscall.SYNCHRONIZE|processQueryLimited, false, uint32(pid))
	if err != nil {
		return false
	}
	defer syscall.CloseHandle(h)
	ev, err := syscall.WaitForSingleObject(h, 0)
	return err == nil && ev == waitTimeout
}

// showNotification shows a Windows toast using PowerShell's registered app ID,
// which needs no installation step.
func showNotification(title, body string) error {
	esc := func(s string) string {
		var b strings.Builder
		_ = xml.EscapeText(&b, []byte(s))
		return b.String()
	}
	toast := "<toast><visual><binding template='ToastGeneric'><text>" + esc(title) + "</text><text>" + esc(body) + "</text></binding></visual></toast>"
	script := "$ErrorActionPreference='Stop'\n" +
		"[Windows.UI.Notifications.ToastNotificationManager, Windows.UI.Notifications, ContentType = WindowsRuntime] > $null\n" +
		"[Windows.Data.Xml.Dom.XmlDocument, Windows.Data.Xml.Dom.XmlDocument, ContentType = WindowsRuntime] > $null\n" +
		"$x = New-Object Windows.Data.Xml.Dom.XmlDocument\n" +
		"$x.LoadXml('" + strings.ReplaceAll(toast, "'", "''") + "')\n" +
		"[Windows.UI.Notifications.ToastNotificationManager]::CreateToastNotifier('{1AC14E77-02E7-4E5D-B744-2EB1AE5198B7}\\WindowsPowerShell\\v1.0\\powershell.exe').Show([Windows.UI.Notifications.ToastNotification]::new($x))\n"
	c := exec.Command("powershell.exe", "-NoLogo", "-NoProfile", "-NonInteractive", "-EncodedCommand", encodePS(script))
	c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow}
	return c.Run()
}

func encodePS(s string) string {
	u := utf16.Encode([]rune(s))
	b := make([]byte, 0, len(u)*2)
	for _, c := range u {
		b = append(b, byte(c), byte(c>>8))
	}
	return base64.StdEncoding.EncodeToString(b)
}
