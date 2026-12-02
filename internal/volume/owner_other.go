//go:build !unix

package volume

import "io/fs"

// rootOwned is unknown off Unix, where files have no numeric owner: everything counts as root's.
func rootOwned(fs.FileInfo) bool { return true }
