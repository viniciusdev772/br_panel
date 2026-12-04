// Package volume archives and restores the folders of app volumes as .tar.gz files and manages the
// backup files of an app. It uses the standard library only and no external program.
package volume

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Archive writes the contents of dir (not dir itself) to w as tar.gz. Directories, regular files
// and symbolic links are stored; links are never followed, and a file swapped for a link while the
// archive is being written is refused, because the archive runs as root over a folder the app
// controls.
func Archive(dir string, w io.Writer) error { return archive(dir, w, false) }

// ArchiveNumeric is Archive that keeps the numeric owner (uid/gid) of every entry. Docker apps
// own their volume folders by the uid of the image user, which has no meaning as a name on the
// host, so a backup that zeroed it would hand the files to root on restore.
func ArchiveNumeric(dir string, w io.Writer) error { return archive(dir, w, true) }

// archive reads everything through an os.Root. The app (or the root of a container) owns the
// folder and may be running: with plain paths it could swap a directory for a link to /etc after
// the walk listed it, and the backup, made as root, would then carry files of the host that a
// restore hands back to the app. An os.Root refuses every lookup that leaves dir.
func archive(dir string, w io.Writer, numeric bool) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	gz := gzip.NewWriter(w)
	tw := tar.NewWriter(gz)
	err = fs.WalkDir(root.FS(), ".", func(p string, de fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == "." {
			return nil
		}
		name := filepath.FromSlash(p)
		info, err := root.Lstat(name)
		if err != nil {
			return err
		}
		// The walk decided to descend (or not) from the listing; an entry that changed kind since
		// then would be stored as one thing and walked as another.
		if de.IsDir() != info.IsDir() {
			return fmt.Errorf("%s mudou durante o backup", p)
		}
		link := ""
		switch {
		case info.Mode()&fs.ModeSymlink != 0:
			if link, err = root.Readlink(name); err != nil {
				return err
			}
		case !info.Mode().IsRegular() && !info.IsDir():
			return nil // sockets, pipes, devices
		}
		hdr, err := tar.FileInfoHeader(info, link)
		if err != nil {
			return err
		}
		hdr.Name = p
		if info.IsDir() {
			hdr.Name += "/"
		}
		hdr.Uname, hdr.Gname = "", "" // names are host specific; only ids can travel
		if !numeric {
			hdr.Uid, hdr.Gid = 0, 0 // restored files go to the app user
		}
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		// O_NONBLOCK: a file swapped for a named pipe must fail the check below, not hang the open.
		f, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
		if err != nil {
			return err
		}
		// Closed per file, not deferred: a folder with thousands of files would run out of
		// descriptors before the walk ended.
		if st, err := f.Stat(); err != nil || !os.SameFile(info, st) {
			_ = f.Close()
			return fmt.Errorf("%s mudou durante o backup", p)
		}
		_, cerr := io.CopyN(tw, f, hdr.Size)
		if err := errors.Join(cerr, f.Close()); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return err
	}
	if err := tw.Close(); err != nil {
		return err
	}
	return gz.Close()
}

// Extract unpacks a tar.gz made by Archive into dir, which must already exist. Entries that try to
// leave dir, hard links and special files are refused. Symbolic links are created last, and every
// write goes through an os.Root, so no entry can be written through a link: neither one that was
// already in the folder nor one the archive itself brought (a link "a" to /etc followed by an
// entry "a/b").
func Extract(r io.Reader, dir string) error { return extract(r, dir, false) }

// ExtractNumeric is Extract that also gives every entry (symbolic links included) the uid/gid
// recorded in the archive. It needs root to chown to other ids; the restore of a Docker app runs
// as the panel, which is root.
func ExtractNumeric(r io.Reader, dir string) error { return extract(r, dir, true) }

func extract(r io.Reader, dir string, numeric bool) error {
	gz, err := gzip.NewReader(r)
	if err != nil {
		return fmt.Errorf("não é um backup válido: %w", err)
	}
	defer gz.Close()
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	tr := tar.NewReader(gz)
	type link struct {
		path, target string
		uid, gid     int
	}
	var links []link
	dirs := map[string]os.FileMode{}
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		p, err := safeName(hdr.Name)
		if err != nil {
			return err
		}
		if p == "" {
			continue
		}
		if err := noLinks(root, p); err != nil {
			return err
		}
		mode := fs.FileMode(hdr.Mode).Perm()
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := root.MkdirAll(p, 0o700); err != nil {
				return err
			}
			if numeric {
				if err := root.Lchown(p, hdr.Uid, hdr.Gid); err != nil {
					return err
				}
			}
			dirs[p] = mode
		case tar.TypeReg:
			if err := mkParents(root, filepath.Dir(p), numeric, hdr.Uid, hdr.Gid); err != nil {
				return err
			}
			f, err := root.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
			if err != nil {
				return err
			}
			_, cerr := io.Copy(f, tr)
			// chown before chmod: changing the owner clears the setuid/setgid bits.
			var oerr error
			if numeric {
				oerr = root.Lchown(p, hdr.Uid, hdr.Gid)
			}
			if err := errors.Join(cerr, f.Close(), oerr, root.Chmod(p, mode)); err != nil {
				return err
			}
		case tar.TypeSymlink:
			links = append(links, link{p, hdr.Linkname, hdr.Uid, hdr.Gid})
		default:
			return fmt.Errorf("entrada não permitida no backup: %s", hdr.Name)
		}
	}
	for _, l := range links {
		// Checked again here: a link created a moment ago by this same loop may now be a parent of
		// this one, and root (the panel) would create the entry wherever it points.
		if err := noLinks(root, l.path); err != nil {
			return err
		}
		if err := mkParents(root, filepath.Dir(l.path), false, 0, 0); err != nil {
			return err
		}
		if err := root.Symlink(l.target, l.path); err != nil {
			return err
		}
		if numeric {
			if err := root.Lchown(l.path, l.uid, l.gid); err != nil {
				return err
			}
		}
	}
	// Directory modes last: a read-only directory would block the files inside it.
	paths := make([]string, 0, len(dirs))
	for p := range dirs {
		paths = append(paths, p)
	}
	sort.Slice(paths, func(i, j int) bool { return len(paths[i]) > len(paths[j]) })
	for _, p := range paths {
		if err := root.Chmod(p, dirs[p]); err != nil {
			return err
		}
	}
	return nil
}

// mkParents creates the missing directories of d, a path relative to root (0700). In numeric mode
// each one it creates is given the entry's uid/gid, so an archive that lists only files (made by
// another tool) does not leave a root-owned 0700 directory the container user cannot enter.
// Directories that already exist are left alone; an explicit directory entry in the archive still
// wins later.
func mkParents(root *os.Root, d string, numeric bool, uid, gid int) error {
	if d == "." {
		return nil
	}
	if !numeric {
		return root.MkdirAll(d, 0o700)
	}
	cur := ""
	for _, seg := range strings.Split(d, string(filepath.Separator)) {
		cur = filepath.Join(cur, seg)
		if _, err := root.Lstat(cur); err == nil {
			continue
		}
		if err := root.Mkdir(cur, 0o700); err != nil {
			return err
		}
		if err := root.Lchown(cur, uid, gid); err != nil {
			return err
		}
	}
	return nil
}

// safeName turns an archive entry name into a clean relative path, or refuses it.
func safeName(name string) (string, error) {
	if strings.ContainsRune(name, 0) || strings.HasPrefix(name, "/") || strings.HasPrefix(name, `\`) {
		return "", fmt.Errorf("nome não permitido no backup: %q", name)
	}
	for _, seg := range strings.Split(name, "/") {
		if seg == ".." {
			return "", fmt.Errorf("nome não permitido no backup: %q", name)
		}
	}
	rel := filepath.FromSlash(strings.TrimSuffix(name, "/"))
	if filepath.IsAbs(rel) || filepath.VolumeName(rel) != "" {
		return "", fmt.Errorf("nome não permitido no backup: %q", name)
	}
	if rel = filepath.Clean(rel); rel == "." {
		return "", nil
	}
	return rel, nil
}

// noLinks refuses rel when one of its components, the last included, already exists under root as
// a symbolic link. The os.Root alone stops a link that leaves the folder; this also stops the ones
// that stay inside, so an entry is always written where its name says.
func noLinks(root *os.Root, rel string) error {
	p := ""
	for _, seg := range strings.Split(filepath.ToSlash(rel), "/") {
		p = filepath.Join(p, seg)
		fi, err := root.Lstat(p)
		if os.IsNotExist(err) {
			return nil // nothing below a missing component exists either
		}
		if err != nil {
			return err
		}
		if fi.Mode()&fs.ModeSymlink != 0 {
			return fmt.Errorf("atalho no caminho do backup: %q", seg)
		}
	}
	return nil
}

// ChownTree gives dir and everything inside it to the named system user, without following links.
// An empty user does nothing (apps running as root).
func ChownTree(dir, username string) error {
	if username == "" {
		return nil
	}
	u, err := user.Lookup(username)
	if err != nil {
		return err
	}
	uid, _ := strconv.Atoi(u.Uid)
	gid, _ := strconv.Atoi(u.Gid)
	// The app may be running and swap a directory for a link during the walk: go through the same
	// os.Root walk as ChownTreeIDs so no path outside dir is ever chowned.
	return ChownTreeIDs(dir, uid, gid)
}

// ChownTreeIDs is ChownTree for a numeric uid:gid (the owner of a Docker image's user, which has
// no name on the host).
//
// The folder may be in use by a running container, whose root can swap a directory for a link
// between the walk and the chown: every lookup goes through an os.Root, which refuses a path that
// leaves dir, so a swapped link can never hand a file of the host to the container's user.
func ChownTreeIDs(dir string, uid, gid int) error {
	return chownIDs(dir, uid, gid, func(fs.FileInfo) bool { return true })
}

// ChownRootOwnedIDs gives uid:gid only the entries of dir that belong to root (0:0): what a restore
// extracted with the owners its archive recorded keeps them, and what an archive made without
// them (every entry 0:0) goes to the image user.
func ChownRootOwnedIDs(dir string, uid, gid int) error {
	return chownIDs(dir, uid, gid, rootOwned)
}

func chownIDs(dir string, uid, gid int, want func(fs.FileInfo) bool) error {
	if uid < 0 || gid < 0 {
		return errors.New("uid/gid inválido")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	return fs.WalkDir(root.FS(), ".", func(p string, _ fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		fi, err := root.Lstat(p)
		if err != nil {
			return err
		}
		if !want(fi) {
			return nil
		}
		return root.Lchown(p, uid, gid)
	})
}

// ---- backup files ----

// Info describes one backup file of a volume.
type Info struct {
	File   string
	Volume string
	Size   int64
	Time   time.Time
}

const stamp = "20060102-150405"

var fileRe = regexp.MustCompile(`^([a-z][a-z0-9-]{0,31})-([0-9]{8}-[0-9]{6})\.tar\.gz$`)

// FileName is the name of a backup of volume made at t.
func FileName(vol string, t time.Time) string { return vol + "-" + t.Format(stamp) + ".tar.gz" }

// ParseFile returns the volume a backup file name belongs to, or false if it is not a backup name.
func ParseFile(name string) (vol string, ok bool) {
	m := fileRe.FindStringSubmatch(name)
	if m == nil {
		return "", false
	}
	return m[1], true
}

// List returns the backups in dir, newest first.
func List(dir string) []Info {
	entries, _ := os.ReadDir(dir)
	var out []Info
	for _, en := range entries {
		vol, ok := ParseFile(en.Name())
		if !ok {
			continue
		}
		if fi, err := en.Info(); err == nil && fi.Mode().IsRegular() {
			out = append(out, Info{File: en.Name(), Volume: vol, Size: fi.Size(), Time: fi.ModTime()})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Time.After(out[j].Time) || (out[i].Time.Equal(out[j].Time) && out[i].File > out[j].File)
	})
	return out
}

// Prune keeps the newest keep backups of volume vol in dir and deletes the rest.
func Prune(dir, vol string, keep int) {
	n := 0
	for _, b := range List(dir) {
		if b.Volume != vol {
			continue
		}
		if n++; n > keep {
			_ = os.Remove(filepath.Join(dir, b.File))
		}
	}
}

// Newest returns the newest backup of vol, if any.
func Newest(dir, vol string) (Info, bool) {
	for _, b := range List(dir) {
		if b.Volume == vol {
			return b, true
		}
	}
	return Info{}, false
}
