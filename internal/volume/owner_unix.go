//go:build unix

package volume

import (
	"io/fs"
	"syscall"
)

// rootOwned reports whether fi belongs to uid 0 and gid 0.
func rootOwned(fi fs.FileInfo) bool {
	st, ok := fi.Sys().(*syscall.Stat_t)
	return !ok || (st.Uid == 0 && st.Gid == 0)
}
