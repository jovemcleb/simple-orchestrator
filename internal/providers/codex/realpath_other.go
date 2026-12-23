//go:build !windows

package codex

import "path/filepath"

func resolveRealPath(p string) (string, error) {
	if real, err := filepath.EvalSymlinks(p); err == nil {
		return real, nil
	}
	return filepath.Abs(p)
}
