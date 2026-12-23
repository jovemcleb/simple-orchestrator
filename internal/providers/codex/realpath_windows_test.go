//go:build windows

package codex

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestResolveRealPath_FollowsJunction(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "real-dir")
	link := filepath.Join(root, "junction-dir")
	if err := os.MkdirAll(target, 0o755); err != nil {
		t.Fatalf("MkdirAll target: %v", err)
	}
	if out, err := exec.Command("cmd.exe", "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
		t.Fatalf("mklink /J failed: %v (%s)", err, strings.TrimSpace(string(out)))
	}
	got, err := resolveRealPath(link)
	if err != nil {
		t.Fatalf("resolveRealPath error = %v", err)
	}
	gotClean := strings.TrimPrefix(got, `\\?\`)
	if !SameDir(gotClean, target) || !strings.EqualFold(filepath.Base(gotClean), "real-dir") || strings.Contains(strings.ToLower(gotClean), "junction-dir") {
		t.Fatalf("resolveRealPath(%q) = %q, want real path for %q", link, gotClean, target)
	}
}
