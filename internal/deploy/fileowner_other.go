//go:build !unix

package deploy

import "io/fs"

// fileOwner is unknown off Unix, where files have no numeric owner.
func fileOwner(fs.FileInfo) (uid, gid int, ok bool) { return 0, 0, false }
