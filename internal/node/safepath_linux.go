//go:build linux

package node

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// The panel and the agent write, as root, inside folders that belong to the apps' unprivileged
// account (the checkout, <data>/apps/<app>). Code running as that account can swap any name there
// for a symbolic link, and os.WriteFile or os.MkdirAll would follow it to anywhere on the server.
// So paths are walked one component at a time, by file descriptor: inside a folder that someone
// other than root can change, a symbolic link is never followed. Links in root's own folders (a
// data folder that is a link, see cmd/brpanel/clusterbridge.go) keep working.

// errSymlink is what a refused link turns into.
func errSymlink(name string) error {
	return fmt.Errorf("%q é um atalho numa pasta que não é só do root; o caminho não pode passar por ele", name)
}

func retry(f func() error) error {
	for {
		if err := f(); err != syscall.EINTR {
			return err
		}
	}
}

// trustedDir reports whether only root (or the account this process runs as, for the tests) can
// change the entries of the open folder fd.
func trustedDir(fd int) (bool, error) {
	var st syscall.Stat_t
	if err := retry(func() error { return syscall.Fstat(fd, &st) }); err != nil {
		return false, err
	}
	own := st.Uid == 0 || int(st.Uid) == os.Geteuid()
	return own && st.Mode&0o022 == 0, nil
}

// openDirSafe opens the folder at the absolute path dir and returns its descriptor. With create,
// missing folders are made with perm.
func openDirSafe(dir string, create bool, perm uint32) (int, error) {
	dir = filepath.Clean(dir)
	if !filepath.IsAbs(dir) {
		return -1, fmt.Errorf("caminho não absoluto: %q", dir)
	}
	fd, err := syscall.Open("/", syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_CLOEXEC, 0)
	if err != nil {
		return -1, err
	}
	for _, seg := range strings.Split(dir, "/") {
		if seg == "" {
			continue
		}
		next, err := openChildDir(fd, seg, create, perm)
		_ = syscall.Close(fd)
		if err != nil {
			return -1, &fs.PathError{Op: "open", Path: dir, Err: err}
		}
		fd = next
	}
	return fd, nil
}

func openChildDir(fd int, seg string, create bool, perm uint32) (int, error) {
	trusted, err := trustedDir(fd)
	if err != nil {
		return -1, err
	}
	flags := syscall.O_RDONLY | syscall.O_DIRECTORY | syscall.O_CLOEXEC
	if !trusted {
		flags |= syscall.O_NOFOLLOW
	}
	var next int
	open := func() error {
		var e error
		next, e = syscall.Openat(fd, seg, flags, 0)
		return e
	}
	err = retry(open)
	if errors.Is(err, syscall.ENOENT) && create {
		if merr := retry(func() error { return syscall.Mkdirat(fd, seg, perm) }); merr != nil && !errors.Is(merr, syscall.EEXIST) {
			return -1, merr
		}
		err = retry(open)
	}
	switch {
	case err == nil:
		return next, nil
	case !trusted && (errors.Is(err, syscall.ELOOP) || errors.Is(err, syscall.ENOTDIR)) && isSymlinkAt(fd, seg):
		return -1, errSymlink(seg)
	}
	return -1, err
}

// isSymlinkAt reports whether name inside the open folder fd is a symbolic link.
func isSymlinkAt(fd int, name string) bool {
	fi, err := os.Lstat(fmt.Sprintf("/proc/self/fd/%d/%s", fd, name))
	return err == nil && fi.Mode()&os.ModeSymlink != 0
}

// writeFileSafe is os.WriteFile (after creating the parent folders, 0755) that never writes
// through a link, nor into a FIFO, placed by someone other than root.
func writeFileSafe(path string, data []byte, perm fs.FileMode) error {
	path = filepath.Clean(path)
	dfd, err := openDirSafe(filepath.Dir(path), true, 0o755)
	if err != nil {
		return err
	}
	defer syscall.Close(dfd)
	trusted, err := trustedDir(dfd)
	if err != nil {
		return err
	}
	base := filepath.Base(path)
	flags := syscall.O_WRONLY | syscall.O_CREAT | syscall.O_TRUNC | syscall.O_CLOEXEC
	if !trusted {
		// O_NONBLOCK: a FIFO left under the name fails at once instead of blocking for ever.
		flags |= syscall.O_NOFOLLOW | syscall.O_NONBLOCK
	}
	var fd int
	err = retry(func() error {
		var e error
		fd, e = syscall.Openat(dfd, base, flags, uint32(perm.Perm()))
		return e
	})
	if err != nil {
		if !trusted && errors.Is(err, syscall.ELOOP) {
			return errSymlink(base)
		}
		return &fs.PathError{Op: "open", Path: path, Err: err}
	}
	if !trusted {
		var st syscall.Stat_t
		if err := syscall.Fstat(fd, &st); err != nil || st.Mode&syscall.S_IFMT != syscall.S_IFREG {
			_ = syscall.Close(fd)
			return fmt.Errorf("%q não é um arquivo comum", path)
		}
	}
	for len(data) > 0 {
		n, werr := syscall.Write(fd, data)
		if werr == syscall.EINTR {
			continue
		}
		if werr != nil {
			_ = syscall.Close(fd)
			return &fs.PathError{Op: "write", Path: path, Err: werr}
		}
		data = data[n:]
	}
	return syscall.Close(fd)
}

// mkdirAllSafe is os.MkdirAll (0755) that, with chown, also hands the folder itself to uid:gid.
func mkdirAllSafe(path string, chown bool, uid, gid int) error {
	fd, err := openDirSafe(path, true, 0o755)
	if err != nil {
		return err
	}
	defer syscall.Close(fd)
	if !chown {
		return nil
	}
	return syscall.Fchown(fd, uid, gid)
}

// makeMountPoint is MakeMountPoint on Linux.
func makeMountPoint(path string, file bool) error {
	path = filepath.Clean(path)
	if !file {
		fd, err := openDirSafe(path, true, 0o755)
		if err != nil {
			if errors.Is(err, syscall.ENOTDIR) {
				return fmt.Errorf("%q já existe e não é uma pasta", path)
			}
			return err
		}
		return syscall.Close(fd)
	}
	dfd, err := openDirSafe(filepath.Dir(path), true, 0o755)
	if err != nil {
		return err
	}
	defer syscall.Close(dfd)
	base := filepath.Base(path)
	// O_EXCL never follows a link: a new, empty file is only ever created under this very name.
	fd, err := syscall.Openat(dfd, base, syscall.O_WRONLY|syscall.O_CREAT|syscall.O_EXCL|syscall.O_CLOEXEC, 0o600)
	if err == nil {
		return syscall.Close(fd)
	}
	if !errors.Is(err, syscall.EEXIST) {
		return &fs.PathError{Op: "open", Path: path, Err: err}
	}
	trusted, terr := trustedDir(dfd)
	if terr != nil {
		return terr
	}
	if !trusted && isSymlinkAt(dfd, base) {
		return errSymlink(base)
	}
	fi, err := os.Stat(path)
	if err != nil {
		return err
	}
	if fi.IsDir() {
		return fmt.Errorf("%q é uma pasta; escolha um nome de arquivo", path)
	}
	return nil
}
