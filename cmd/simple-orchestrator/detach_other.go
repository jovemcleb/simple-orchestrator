//go:build !windows

package main

import (
	"os"
	"os/exec"
	"syscall"
)

func startDetachedProcess(exe string, args []string, dir string) (int, string, error) {
	c := exec.Command(exe, args...)
	c.Dir = dir
	if err := c.Start(); err != nil {
		return 0, "", err
	}
	pid := c.Process.Pid
	_ = c.Process.Release()
	return pid, "process", nil
}

func isProcessAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	p, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	return p.Signal(syscall.Signal(0)) == nil
}

func showNotification(title, body string) error { return nil }
