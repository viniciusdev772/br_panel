package dbengine

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
)

// The panel runs as root, but the folders data/, run/, pool/ and pgbackrest/ of a database belong
// to the unprivileged database user, and whoever holds a database's admin password can run
// programs as that user (PostgreSQL's COPY … TO PROGRAM, for one). Anything root reads, writes or
// chowns in there by path would follow a symlink that user planted: /etc/shadow handed over by a
// chown, a root-owned file overwritten. So on this server every such access is anchored at the
// database's folder with os.Root (a path that leaves it is refused), new content is written to a
// fresh file that replaces the old name (never through it), and ownership is set on the open file.

// maxSmallFile bounds what readFile takes from a folder the database user controls.
const maxSmallFile = 16 << 20

// rooted opens the runner's root folder when path lies inside it; ok is false for a runner
// without a root (tests, another server) or a path outside it, which keep the plain file calls.
func (r runner) rooted(path string) (root *os.Root, rel string, ok bool, err error) {
	if r.rn != nil || r.root == "" {
		return nil, "", false, nil
	}
	rel, rerr := filepath.Rel(r.root, path)
	if rerr != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return nil, "", false, nil
	}
	root, err = os.OpenRoot(r.root)
	if err != nil {
		return nil, "", true, err
	}
	return root, rel, true, nil
}

// ownerIDs resolves the account files are handed to; ok is false when there is nothing to do
// (no account, or the panel does not run as root).
func ownerIDs(owner string) (uid, gid int, ok bool, err error) {
	if owner == "" || os.Geteuid() != 0 {
		return 0, 0, false, nil
	}
	u, err := user.Lookup(owner)
	if err != nil {
		return 0, 0, false, err
	}
	uid, _ = strconv.Atoi(u.Uid)
	gid, _ = strconv.Atoi(u.Gid)
	return uid, gid, true, nil
}

// replaceIn writes src into a new file next to rel and renames it over rel, so that neither a
// symlink nor a hard link sitting at rel is ever written through. The mode and the owner are set
// on the open file.
func replaceIn(root *os.Root, rel string, src io.Reader, mode os.FileMode, chown func(*os.File) error) error {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return err
	}
	tmp := filepath.Join(filepath.Dir(rel), "."+filepath.Base(rel)+".tmp-"+hex.EncodeToString(b))
	f, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	fail := func(err error) error {
		f.Close()
		_ = root.Remove(tmp)
		return err
	}
	if _, err := io.Copy(f, src); err != nil {
		return fail(err)
	}
	if err := f.Chmod(mode.Perm()); err != nil {
		return fail(err)
	}
	if chown != nil {
		if err := chown(f); err != nil {
			return fail(err)
		}
	}
	if err := f.Close(); err != nil {
		_ = root.Remove(tmp)
		return err
	}
	if err := root.Rename(tmp, rel); err != nil {
		_ = root.Remove(tmp)
		return err
	}
	return nil
}

// chownFile gives an open file to the named account (no-op unless root with a known account).
func chownFile(owner string) func(*os.File) error {
	return func(f *os.File) error {
		uid, gid, ok, err := ownerIDs(owner)
		if err != nil || !ok {
			return err
		}
		return f.Chown(uid, gid)
	}
}

// openNoFollow opens rel below root and refuses it when its last component is a symlink. os.Root
// keeps every path inside root but still follows a link that stays inside it, so the database
// user could point data/pg_hba.conf at ../backups/<dump> (root would copy a dump into a file that
// user reads) or pgbackrest/log at ../backups (root would hand the backups folder over). The
// entry is compared with what was opened after the open, so swapping it in between is caught too.
func openNoFollow(root *os.Root, rel string, flag int) (*os.File, error) {
	f, err := root.OpenFile(rel, flag, 0)
	if err != nil {
		return nil, err
	}
	opened, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	entry, err := root.Lstat(rel)
	if err != nil {
		f.Close()
		return nil, err
	}
	if entry.Mode()&fs.ModeSymlink != 0 || !os.SameFile(opened, entry) {
		f.Close()
		return nil, fmt.Errorf("%s é um link simbólico; recusado", filepath.Base(rel))
	}
	return f, nil
}

// readIn reads a small regular file below root. A FIFO or a device the database user left there
// is refused instead of blocking the panel, and so is a symlink (openNoFollow).
func readIn(root *os.Root, rel string) ([]byte, error) {
	f, err := openNoFollow(root, rel, os.O_RDONLY|syscall.O_NONBLOCK)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, fmt.Errorf("%s não é um arquivo comum", filepath.Base(rel))
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxSmallFile+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > maxSmallFile {
		return nil, fmt.Errorf("%s é grande demais", filepath.Base(rel))
	}
	return raw, nil
}

// mkdirOwned creates dir (and what is missing above it, inside the runner's root) with mode and
// hands it to owner. Mode and owner are set on the opened directory, and a symlink planted at dir
// is refused, so they can never land on another folder (outside the database's or inside it).
func (r runner) mkdirOwned(dir string, mode os.FileMode, owner string) error {
	root, rel, ok, err := r.rooted(dir)
	if err != nil {
		return err
	}
	if !ok {
		if err := os.MkdirAll(dir, mode); err != nil {
			return err
		}
		if err := os.Chmod(dir, mode); err != nil {
			return err
		}
		return chownTo(dir, owner)
	}
	defer root.Close()
	if err := root.MkdirAll(rel, mode); err != nil {
		return err
	}
	d, err := openNoFollow(root, rel, os.O_RDONLY)
	if err != nil {
		return err
	}
	defer d.Close()
	if st, err := d.Stat(); err != nil {
		return err
	} else if !st.IsDir() {
		return fmt.Errorf("%s não é uma pasta", filepath.Base(dir))
	}
	if err := d.Chmod(mode.Perm()); err != nil {
		return err
	}
	return chownFile(owner)(d)
}

// ---- the database's own folder ----

// dirLocks remembers the folders lockDir already brought in line (one Lstat per database per run).
type dirLocks struct{ done sync.Map }

// lockDir makes the folder of a systemd database on this server root's, readable by the database
// user through its group: the user can still enter it and read its config files, but can no
// longer rename or replace what root keeps there (backups/, the files root rewrites, the scripts
// root hands to the engines' clients). Databases created by older versions own their folder; this
// brings them in line the first time they are used.
func (l *dirLocks) lockDir(dir, owner string) {
	if _, done := l.done.Load(dir); done {
		return
	}
	_, gid, ok, err := ownerIDs(owner)
	if err != nil || !ok {
		return
	}
	st, err := os.Lstat(dir)
	if err != nil || !st.IsDir() { // not created yet: checked again next time
		return
	}
	if o, known := ownerOfInfo(st); known && o.UID == 0 && o.GID == gid && st.Mode().Perm() == 0o750 {
		takeBackBackups(dir)
		l.done.Store(dir, true)
		return
	}
	// The entry lives in the root-owned databases folder, so the database user cannot swap it for
	// a link between the Lstat and here; Lchown would not follow one anyway.
	if os.Lchown(dir, 0, gid) == nil && os.Chmod(dir, 0o750) == nil {
		takeBackBackups(dir)
		l.done.Store(dir, true)
	}
}

// takeBackBackups makes <dir>/backups a folder only root can write again. Root writes every dump
// there by path (pg_dump -f, mysqldump --result-file, the S3 download), so a link the database user
// left in it would let a backup overwrite any file of the server. While the database's folder was
// that user's (older versions, or a point-in-time copy made by one), it could replace backups/ or
// fill it with links; dir is root's by now, so the entry can no longer change under us.
func takeBackBackups(dir string) {
	b := filepath.Join(dir, "backups")
	st, err := os.Lstat(b)
	if err != nil {
		return
	}
	if !st.IsDir() { // a link or anything else in its place: provisioning creates the real folder
		_ = os.Remove(b)
		return
	}
	if o, known := ownerOfInfo(st); known && o.UID == 0 && st.Mode().Perm()&0o077 == 0 {
		return
	}
	if os.Lchown(b, 0, 0) != nil || os.Chmod(b, 0o700) != nil {
		return
	}
	entries, err := os.ReadDir(b)
	if err != nil {
		return
	}
	for _, e := range entries {
		p := filepath.Join(b, e.Name())
		if !e.Type().IsRegular() {
			_ = os.RemoveAll(p) // links, pipes, folders: no backup is any of these
			continue
		}
		_ = os.Lchown(p, 0, 0)
	}
}

// errIsNotExist reports a missing file, also when the root folder itself is gone.
func errIsNotExist(err error) bool { return errors.Is(err, fs.ErrNotExist) }
