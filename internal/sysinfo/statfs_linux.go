//go:build linux

package sysinfo

import "syscall"

// statfsOf measures one mounted file system like df: size, and what is in use (free space for
// root is counted as free, as df does not hide it from the "used" column either).
func statfsOf(path string) (total, used uint64, ok bool) {
	var st syscall.Statfs_t
	if syscall.Statfs(path, &st) != nil {
		return 0, 0, false
	}
	bs := uint64(st.Bsize)
	total = st.Blocks * bs
	return total, total - st.Bfree*bs, true
}
