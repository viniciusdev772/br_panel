//go:build !linux

package node

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// The panel and the agent only run on Linux (safepath_linux.go); these keep the package compiling
// for development on other systems.

func writeFileSafe(path string, data []byte, perm fs.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, data, perm)
}

func mkdirAllSafe(path string, chown bool, uid, gid int) error {
	if err := os.MkdirAll(path, 0o755); err != nil {
		return err
	}
	if !chown {
		return nil
	}
	return os.Lchown(path, uid, gid)
}

func makeMountPoint(path string, file bool) error {
	fi, err := os.Stat(path)
	if err == nil {
		if file && fi.IsDir() {
			return fmt.Errorf("%q é uma pasta; escolha um nome de arquivo", path)
		}
		if !file && !fi.IsDir() {
			return fmt.Errorf("%q já existe e não é uma pasta", path)
		}
		return nil
	}
	if !os.IsNotExist(err) {
		return err
	}
	if file {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		return os.WriteFile(path, nil, 0o600)
	}
	return os.MkdirAll(path, 0o755)
}
