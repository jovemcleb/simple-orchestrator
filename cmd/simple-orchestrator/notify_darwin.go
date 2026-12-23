//go:build darwin

package main

import (
	"fmt"
	"os/exec"
	"strings"
)

func appleScriptQuote(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	return strings.ReplaceAll(s, `"`, `\"`)
}

func showNotification(title, body string) error {
	script := fmt.Sprintf(`display notification "%s" with title "%s"`, appleScriptQuote(body), appleScriptQuote(title))
	return exec.Command("osascript", "-e", script).Run()
}
