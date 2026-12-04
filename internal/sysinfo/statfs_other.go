//go:build !linux

package sysinfo

func statfsOf(string) (total, used uint64, ok bool) { return 0, 0, false }
