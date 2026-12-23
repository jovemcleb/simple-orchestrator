//go:build darwin

package codex

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestAppleScriptQuote(t *testing.T) {
	t.Parallel()
	in := `echo "hello" from C:\tmp\a`
	want := `echo \"hello\" from C:\\tmp\\a`
	if got := appleScriptQuote(in); got != want {
		t.Fatalf("appleScriptQuote(%q) = %q, want %q", in, got, want)
	}
}

func TestWriteUnixLaunchScript_PreservesSpecialChars(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	outPath := filepath.Join(dir, "arg.txt")
	special := "linha 1\nlinha 2 com 'aspas', \"duplas\", & | $VAR"
	scriptPath, pidPath, err := writeUnixLaunchScript(dir, []string{"/bin/sh", "-c", "printf '%s' \"$1\" > \"$2\"", "--", special, outPath})
	if err != nil {
		t.Fatalf("writeUnixLaunchScript error = %v", err)
	}
	defer os.Remove(scriptPath)
	defer os.Remove(pidPath)

	info, err := os.Stat(scriptPath)
	if err != nil {
		t.Fatalf("stat script: %v", err)
	}
	if info.Mode().Perm()&0o100 == 0 {
		t.Fatalf("script must be executable, mode = %v", info.Mode())
	}

	if err := exec.Command(scriptPath).Run(); err != nil {
		t.Fatalf("running launch script failed: %v", err)
	}
	out, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("reading output file failed: %v", err)
	}
	if string(out) != special {
		t.Fatalf("output = %q, want %q", string(out), special)
	}
	pidBytes, err := os.ReadFile(pidPath)
	if err != nil || strings.TrimSpace(string(pidBytes)) == "" {
		t.Fatalf("expected PID recorded in %s, got %q err=%v", pidPath, string(pidBytes), err)
	}
}
