//go:build !linux

package sysinfo

// fileGroup is the group id that owns path; unknown (-1) outside Linux.
func fileGroup(string) int { return -1 }
