package deploy

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/viniciusdev772/br_panel/internal/docker"
)

// A compose release never reads the checkout after its deploy. The checkout (apps/<app>/src) is
// rewritten in place by every later deploy, even one the sanitizer refuses, while Docker resolves
// bind sources again at every container start and compose reads env files again at every command
// (reconcile, rollback, the restore of a failed deploy). A symbolic link committed later would
// then be followed for a release whose own checks passed. So, once the sanitizer accepted the
// file, the project files the model reads are copied into a folder of the release
// (compose/files-<seq>, owned by the panel), without following links, and the model points there.

// Caps of the copy: a repository must not fill the disk through it.
const (
	composeFilesMaxBytes   = 256 << 20
	composeFilesMaxEntries = 20000
)

type snapLimits struct {
	bytes   int64
	entries int
}

type snapStats struct {
	bytes   int64
	entries int
}

func (d *Deployer) composeFiles(app string, seq int) string {
	return filepath.Join(d.composeDir(app), fmt.Sprintf("files-%d", seq))
}

// snapshotComposeFiles copies every path of model that lies in the checkout src (bind sources,
// env files, secret and config files) to dest, keeping the layout relative to src, and rewrites
// the model to the copies. Paths elsewhere (the app's volume folders and file mounts, the folder
// of an inline file) are the panel's and stay. A path missing from the checkout still moves to
// dest, so it can never be created later in the checkout. A link anywhere in what is copied is
// an error, and so is a copy above the limits; dest is then removed.
func snapshotComposeFiles(model map[string]any, src, dest string, lim snapLimits) (snapStats, error) {
	if err := os.RemoveAll(dest); err != nil {
		return snapStats{}, err
	}
	relOf := func(p string) (string, bool) {
		if p == "" || !filepath.IsAbs(p) || !under(src, filepath.Clean(p)) {
			return "", false
		}
		rel, err := filepath.Rel(src, filepath.Clean(p))
		return rel, err == nil
	}
	var refs []string
	_ = docker.RewriteHostPaths(model, func(p string) (string, error) {
		if rel, ok := relOf(p); ok && !slices.Contains(refs, rel) {
			refs = append(refs, rel)
		}
		return p, nil
	})
	if len(refs) == 0 {
		return snapStats{}, nil
	}
	root, err := os.OpenRoot(src)
	if err != nil {
		return snapStats{}, err
	}
	defer root.Close()
	if err := os.MkdirAll(dest, 0o700); err != nil {
		return snapStats{}, err
	}
	c := &snapCopier{root: root, dest: dest, lim: lim}
	// Parents first: a path inside a folder already copied comes with it.
	sort.Slice(refs, func(i, j int) bool {
		if len(refs[i]) != len(refs[j]) {
			return len(refs[i]) < len(refs[j])
		}
		return refs[i] < refs[j]
	})
	sep := string(filepath.Separator)
	var done []string
	for _, rel := range refs {
		if slices.ContainsFunc(done, func(d string) bool { return d == "." || rel == d || strings.HasPrefix(rel, d+sep) }) {
			continue
		}
		if err := c.ref(rel); err != nil {
			_ = os.RemoveAll(dest)
			return snapStats{}, err
		}
		done = append(done, rel)
	}
	err = docker.RewriteHostPaths(model, func(p string) (string, error) {
		if rel, ok := relOf(p); ok {
			return filepath.Join(dest, rel), nil
		}
		return p, nil
	})
	if err != nil {
		_ = os.RemoveAll(dest)
		return snapStats{}, err
	}
	return c.stats, nil
}

// snapCopier copies from the checkout through an os.Root (nothing can leave it) and checks every
// entry with Lstat, so no link is followed: one is refused instead.
type snapCopier struct {
	root  *os.Root
	dest  string
	lim   snapLimits
	stats snapStats
}

func snapLinkErr(rel string) error {
	return fmt.Errorf("%q é um atalho (link simbólico): os arquivos do repositório que o compose monta ou lê (binds, env_file, secrets e configs) são copiados para a versão e não podem conter atalhos", filepath.ToSlash(rel))
}

// ref copies one referenced path: every component must be a real folder, the last one a folder or
// a regular file. Nothing there (or a file in the middle) means nothing to copy.
func (c *snapCopier) ref(rel string) error {
	if rel == "." {
		fi, err := c.root.Lstat(".")
		if err != nil {
			return err
		}
		return c.copy(".", fi)
	}
	segs := strings.Split(rel, string(filepath.Separator))
	cur := ""
	var fi fs.FileInfo
	for i, seg := range segs {
		cur = filepath.Join(cur, seg)
		var err error
		if fi, err = c.root.Lstat(cur); errors.Is(err, fs.ErrNotExist) {
			return nil
		} else if err != nil {
			return err
		}
		if fi.Mode()&fs.ModeSymlink != 0 {
			return snapLinkErr(cur)
		}
		if i < len(segs)-1 && !fi.IsDir() {
			return nil
		}
	}
	if err := os.MkdirAll(filepath.Dir(filepath.Join(c.dest, rel)), 0o700); err != nil {
		return err
	}
	return c.copy(rel, fi)
}

func (c *snapCopier) copy(rel string, fi fs.FileInfo) error {
	c.stats.entries++
	if c.stats.entries > c.lim.entries {
		return fmt.Errorf("os arquivos do repositório que o compose monta ou lê passam de %d itens: monte só as pastas necessárias", c.lim.entries)
	}
	dst := filepath.Join(c.dest, rel)
	switch {
	case fi.Mode()&fs.ModeSymlink != 0:
		return snapLinkErr(rel)
	case fi.IsDir():
		return c.copyDir(rel, dst, fi)
	case fi.Mode().IsRegular():
		return c.copyFile(rel, dst, fi)
	default:
		return fmt.Errorf("%q não é um arquivo comum nem uma pasta: o compose só pode montar ou ler arquivos e pastas do repositório", filepath.ToSlash(rel))
	}
}

func (c *snapCopier) copyDir(rel, dst string, fi fs.FileInfo) error {
	f, err := c.root.Open(rel)
	if err != nil {
		return err
	}
	defer f.Close()
	if st, err := f.Stat(); err != nil || !os.SameFile(fi, st) {
		return fmt.Errorf("%q mudou durante a cópia", filepath.ToSlash(rel))
	}
	names, err := f.Readdirnames(-1)
	if err != nil {
		return err
	}
	if rel != "." {
		if err := os.Mkdir(dst, 0o700); err != nil {
			return err
		}
	}
	sort.Strings(names)
	for _, n := range names {
		child := filepath.Join(rel, n)
		cfi, err := c.root.Lstat(child)
		if err != nil {
			return err
		}
		if err := c.copy(child, cfi); err != nil {
			return err
		}
	}
	return c.finish(dst, fi)
}

func (c *snapCopier) copyFile(rel, dst string, fi fs.FileInfo) error {
	c.stats.bytes += fi.Size()
	if c.stats.bytes > c.lim.bytes {
		return fmt.Errorf("os arquivos do repositório que o compose monta ou lê passam de %d MiB: monte só as pastas necessárias ou guarde dados grandes num volume", c.lim.bytes>>20)
	}
	in, err := c.root.Open(rel)
	if err != nil {
		return err
	}
	defer in.Close()
	if st, err := in.Stat(); err != nil || !os.SameFile(fi, st) {
		return fmt.Errorf("%q mudou durante a cópia", filepath.ToSlash(rel))
	}
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = io.CopyN(out, in, fi.Size())
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return c.finish(dst, fi)
}

// finish gives the copy the permission bits (no setuid, setgid or sticky) and, when the panel
// runs as root, the numeric owner of the original, so a container reads it as it read the
// checkout.
func (c *snapCopier) finish(dst string, fi fs.FileInfo) error {
	if uid, gid, ok := fileOwner(fi); ok && os.Geteuid() == 0 {
		if err := os.Lchown(dst, uid, gid); err != nil {
			return err
		}
	}
	return os.Chmod(dst, fi.Mode().Perm())
}

// composeFilesUsed lists the release folders (files-<n>) the model of release seq reads: a
// rollback release runs its target's model, so it reads the target's folder.
func (d *Deployer) composeFilesUsed(app string, seq int) []string {
	raw, err := os.ReadFile(d.composeModel(app, seq))
	if err != nil {
		return nil
	}
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil {
		return nil
	}
	cdir := d.composeDir(app)
	var out []string
	_ = docker.RewriteHostPaths(m, func(p string) (string, error) {
		rel, err := filepath.Rel(cdir, p)
		if err != nil || !strings.HasPrefix(rel, "files-") {
			return p, nil
		}
		first, _, _ := strings.Cut(rel, string(filepath.Separator))
		if dir := filepath.Join(cdir, first); !slices.Contains(out, dir) {
			out = append(out, dir)
		}
		return p, nil
	})
	return out
}
