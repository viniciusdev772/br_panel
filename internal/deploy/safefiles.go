package deploy

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"syscall"
)

// The folder of a systemd app (apps/<app>, its HOME) and its checkout belong to the apps' account,
// which runs the repository's build and the app itself. The panel is root: everything it reads or
// writes there goes through the helpers of this file, so that a link (or a device, or a FIFO)
// planted by that account can never make root write, chown or read without end somewhere else.

// maxStateBytes bounds the small state files the panel keeps in an app's folder.
const maxStateBytes = 1 << 20

// maxDepFileBytes bounds a manifest or lockfile read for the dependency fingerprint.
const maxDepFileBytes = 64 << 20

// errNotRegular is the answer to a path that is a link, a folder, a device or a FIFO.
var errNotRegular = errors.New("não é um arquivo comum")

// readRegularFile reads path only when it is a regular file of at most max bytes. A symbolic link
// is refused instead of followed, and the open never blocks (a FIFO) nor reads without end (a
// device): the file opened must be the very one Lstat saw.
func readRegularFile(path string, max int64) ([]byte, error) {
	lfi, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !lfi.Mode().IsRegular() {
		return nil, fmt.Errorf("%s: %w", filepath.Base(path), errNotRegular)
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() || !os.SameFile(lfi, fi) {
		return nil, fmt.Errorf("%s: %w", filepath.Base(path), errNotRegular)
	}
	b, err := io.ReadAll(io.LimitReader(f, max+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > max {
		return nil, fmt.Errorf("%s: arquivo grande demais (mais de %d MiB)", filepath.Base(path), max>>20)
	}
	return b, nil
}

// writeStateFile replaces path with a new file holding data. Whatever is there is unlinked first
// and the file is created with O_EXCL, so the bytes always land in a fresh inode: a symbolic or
// hard link planted under that name is removed, never written through. The folder itself must be
// one only the panel can rename (apps/<app> lives in a root-owned folder).
func writeStateFile(path string, data []byte, perm os.FileMode) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

// appIDs is the numeric uid and login gid of the apps' account; ok is false when apps run as the
// panel's own user (nothing to hand over).
func (d *Deployer) appIDs() (uid, gid int, ok bool, err error) {
	name := d.Settings().AppUser
	if name == "" {
		return 0, 0, false, nil
	}
	u, err := user.Lookup(name)
	if err != nil {
		return 0, 0, false, fmt.Errorf("usuário das aplicações %q: %w", name, err)
	}
	uid, e1 := strconv.Atoi(u.Uid)
	gid, e2 := strconv.Atoi(u.Gid)
	if e1 != nil || e2 != nil {
		return 0, 0, false, fmt.Errorf("usuário das aplicações %q: uid/gid não numéricos", name)
	}
	return uid, gid, true, nil
}

// sealAppDir makes the folder of a container app (apps/<app>) the panel's own again. Nothing of a
// container app runs as the apps' account except git, which only needs the checkout (src): the
// compose models, the inline Dockerfile and the state files beside it are read back by root (and
// by `docker compose`, as root) and must not sit in a folder another account can rename or fill.
// Every systemd app shares that account, so any of them could otherwise swap a compose model.
func (d *Deployer) sealAppDir(app string) error {
	dir := d.Paths.AppDir(app)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if os.Geteuid() != 0 {
		return nil
	}
	if err := os.Lchown(dir, 0, 0); err != nil {
		return err
	}
	return os.Chmod(dir, 0o755)
}

// makeCheckoutDir creates the empty checkout folder of a container app and hands it to the apps'
// account, so `git clone` (run as that account) can fill it although apps/<app> is the panel's.
func (d *Deployer) makeCheckoutDir(src string) error {
	if err := os.Mkdir(src, 0o755); err != nil {
		return err
	}
	uid, gid, ok, err := d.appIDs()
	if err != nil || !ok {
		return err
	}
	return os.Lchown(src, uid, gid) // never follows a link
}

// makeMountTargetIn is makeMountTarget for a destination inside the app's folder (a path relative
// to the project): every step goes through an os.Root of base, so a folder of the checkout swapped
// for a link while the panel works cannot make root create the mount point outside it.
func makeMountTargetIn(base, target string, file bool) error {
	rel, err := filepath.Rel(base, target)
	if err != nil || !filepath.IsLocal(rel) {
		return fmt.Errorf("%q sai da pasta da aplicação", target)
	}
	if err := os.MkdirAll(base, 0o755); err != nil {
		return err
	}
	root, err := os.OpenRoot(base)
	if err != nil {
		return err
	}
	defer root.Close()
	fi, err := root.Stat(rel)
	if err == nil {
		if file && fi.IsDir() {
			return fmt.Errorf("%q é uma pasta; escolha um nome de arquivo", target)
		}
		if !file && !fi.IsDir() {
			return fmt.Errorf("%q já existe e não é uma pasta", target)
		}
		return nil
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if !file {
		return root.MkdirAll(rel, 0o755)
	}
	if dir := filepath.Dir(rel); dir != "." {
		if err := root.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	f, err := root.OpenFile(rel, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	return f.Close()
}
