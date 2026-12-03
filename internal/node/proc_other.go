//go:build !linux

package node

import "os/exec"

// ownGroup only keeps the package buildable on a developer's machine: servers run Linux, where
// proc_linux.go kills the whole process tree. Here the default cancel kills just the command.
func ownGroup(*exec.Cmd) {}
