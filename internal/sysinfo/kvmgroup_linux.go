//go:build linux

package sysinfo

import (
	"os"
	"syscall"
)

// fileGroup is the group id that owns path, or -1.
func fileGroup(path string) int {
	fi, err := os.Stat(path)
	if err != nil {
		return -1
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		return int(st.Gid)
	}
	return -1
}
