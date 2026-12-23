//go:build !windows

package antigravity

import (
	"errors"
	"os"
)

// tryLock creates the lock file exclusively. The bridge only supports Windows,
// where the lock also disappears if the process dies (see lock_windows.go).
func tryLock(path string) (func(), error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if errors.Is(err, os.ErrExist) {
		return nil, errLockBusy
	}
	if err != nil {
		return nil, err
	}
	_ = f.Close()
	return func() { _ = os.Remove(path) }, nil
}
