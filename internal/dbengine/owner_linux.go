package dbengine

import (
	"os"
	"syscall"
)

// ownerOf returns who owns a directory (the image's account for the data dir of a container
// database).
func ownerOf(path string) (owner, bool) {
	info, err := os.Stat(path)
	if err != nil {
		return owner{}, false
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return owner{}, false
	}
	return owner{UID: int(st.Uid), GID: int(st.Gid)}, true
}
