//go:build !windows

package recovery

import (
	"os"
	"syscall"
)

// copyOwner gives path the owner and group of like, as far as the process is allowed to: a restore run
// as root must not leave an application's files owned by root.
func copyOwner(path, like string) {
	info, err := os.Lstat(like)
	if err != nil {
		return
	}
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		_ = os.Lchown(path, int(st.Uid), int(st.Gid))
	}
}
