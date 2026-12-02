//go:build !linux

package dbengine

// ownerOf is unknown off Linux; Docker databases are only managed on Linux hosts.
func ownerOf(string) (owner, bool) { return owner{}, false }
