//go:build !linux

package dbengine

import "os"

// ownerOf is unknown off Linux; Docker databases are only managed on Linux hosts.
func ownerOf(string) (owner, bool) { return owner{}, false }

// ownerOfInfo is unknown off Linux.
func ownerOfInfo(os.FileInfo) (owner, bool) { return owner{}, false }
