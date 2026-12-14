//go:build !windows

package claude

import "syscall"

func defaultProcessAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	return syscall.Kill(pid, 0) == nil
}
