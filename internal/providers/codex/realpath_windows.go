//go:build windows

package codex

import (
	"path/filepath"

	"golang.org/x/sys/windows"
)

// resolveRealPath resolves NTFS symlinks and junctions (mount points) via
// GetFinalPathNameByHandle, matching Python's os.path.realpath under Go 1.27
// where winsymlink=1 makes filepath.EvalSymlinks skip junctions.
func resolveRealPath(p string) (string, error) {
	ptr, err := windows.UTF16PtrFromString(p)
	if err != nil {
		return "", err
	}
	h, err := windows.CreateFile(
		ptr,
		0,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS,
		0,
	)
	if err != nil {
		if abs, aerr := filepath.Abs(p); aerr == nil {
			return abs, nil
		}
		return "", err
	}
	defer windows.CloseHandle(h)

	const fileNameNormalized = 0
	buf := make([]uint16, windows.MAX_PATH)
	for {
		n, err := windows.GetFinalPathNameByHandle(h, &buf[0], uint32(len(buf)), fileNameNormalized)
		if err != nil {
			return "", err
		}
		if int(n) < len(buf) {
			return windows.UTF16ToString(buf[:n]), nil
		}
		buf = make([]uint16, int(n)+1)
	}
}
