//go:build linux

package main

import "os/exec"

func showNotification(title, body string) error {
	p, err := exec.LookPath("notify-send")
	if err != nil {
		return nil
	}
	return exec.Command(p, title, body).Run()
}
