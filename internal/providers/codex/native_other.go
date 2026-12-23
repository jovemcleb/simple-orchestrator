//go:build !windows && !darwin && !linux

package codex

import "errors"

func DefaultNativeLauncher(dir string, argv []string) (<-chan struct{}, func(), error) {
	return nil, nil, errors.New("--watch-native is not yet supported on this platform; use --no-watch")
}
