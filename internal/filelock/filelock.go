// Package filelock provides locks between bridge processes. The operating system
// releases them when the owner ends, even in a crash.
package filelock

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"
)

const (
	deniedGrace  = 2 * time.Second
	pollInterval = 25 * time.Millisecond
)

// ErrBusy means another live owner holds the lock.
var ErrBusy = errors.New("lock is held by another process")

// Acquire waits for the lock until ctx ends. The returned function releases it.
func Acquire(ctx context.Context, path string) (func(), error) {
	var deniedSince time.Time
	for {
		unlock, err := TryLock(path)
		if err == nil {
			return unlock, nil
		}
		// Windows answers "access denied" for a moment while the previous lock file
		// is being deleted. Only a denial that persists is a real permission error.
		denied := errors.Is(err, os.ErrPermission)
		if !denied {
			deniedSince = time.Time{}
		} else if deniedSince.IsZero() {
			deniedSince = time.Now()
		}
		transient := denied && time.Since(deniedSince) < deniedGrace
		if !errors.Is(err, ErrBusy) && !transient {
			return nil, fmt.Errorf("failed to create lock %q: %w", path, err)
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("timed out waiting for lock %q: %w", path, ctx.Err())
		case <-time.After(pollInterval):
		}
	}
}
