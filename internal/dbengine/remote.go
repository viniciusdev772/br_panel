package dbengine

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/viniciusdev772/br_panel/internal/node"
)

// A database on another server (docs/adr/0010) is provisioned and operated through that server's
// agent, with the same engines as a local one. The agent never gets a generic "run as root":
//
//   - root work goes through typed routes (EnsureUser, MkdirAll, systemctl on brpaneldb-* units,
//     the unit file under the unit folder, InstallPackages with an allow-list);
//   - everything else (initdb, config files, psql, pg_dump…) is Exec as the database user, in the
//     database's folder, which the agent's policy already limits to a non-root account inside the
//     panel's folders;
//   - secrets travel on stdin (Cmd.Stdin), in the environment of the command or in 0600 files
//     owned by the database user, never in argv.
//
// Backups are always files on the panel's server: the dump is made on the remote server, pulled
// and erased there, so listing, downloading, S3 upload and restore work as for a local database.

// remotePath is the PATH of remote commands: the agent never leaks its own environment.
const remotePath = "PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"

// pushChunk is how much of a file one request carries (node.MaxStdin leaves room for base64).
const pushChunk = 4 << 20

// lookTimeout bounds the small lookups (which, glob) on another server.
const lookTimeout = 30 * time.Second

// finder looks for programs and files on the server the engine will run on.
type finder interface {
	which(extra []string, names ...string) string
	glob(pattern string) []string
}

// localFinder looks on this server.
type localFinder struct{}

func (localFinder) which(extra []string, names ...string) string { return which(extra, names...) }
func (localFinder) glob(pattern string) []string {
	m, _ := filepath.Glob(pattern)
	return m
}

// remoteCmd is a command of the runner on its server.
func (r runner) remoteCmd(env []string, stdin []byte, name string, args ...string) node.Cmd {
	e := append([]string{remotePath, "HOME=" + r.rdir, "LANG=C"}, env...)
	return node.Cmd{Name: name, Args: args, Dir: r.rdir, Env: e, User: r.runUser, Stdin: stdin}
}

// quietSh runs "$@" and shows its standard error only when it fails, so that a warning never ends
// up in the output a caller parses (the local runner keeps the two apart).
const quietSh = `e=$(mktemp) || exit 1; "$@" 2>"$e"; s=$?; if [ "$s" -ne 0 ]; then cat "$e"; fi; rm -f "$e"; exit "$s"`

func (r runner) remoteOut(ctx context.Context, env []string, stdin io.Reader, name string, args ...string) (string, error) {
	var in []byte
	if stdin != nil {
		b, err := io.ReadAll(io.LimitReader(stdin, node.MaxStdin+1))
		if err != nil {
			return "", err
		}
		if len(b) > node.MaxStdin {
			return "", errors.New("entrada grande demais para outro servidor")
		}
		in = b
	}
	var out bytes.Buffer
	err := r.rn.Exec(ctx, r.remoteCmd(env, in, "/bin/sh", append([]string{"-c", quietSh, "sh", name}, args...)...), &out)
	if err != nil {
		msg := strings.TrimSpace(out.String())
		if msg == "" {
			msg = err.Error()
		}
		return "", errors.New(msg)
	}
	return strings.TrimSpace(out.String()), nil
}

// sh runs a fixed script with positional arguments (never interpolated into it).
func (r runner) sh(ctx context.Context, stdin []byte, script string, args ...string) (string, error) {
	var out bytes.Buffer
	err := r.rn.Exec(ctx, r.remoteCmd(nil, stdin, "/bin/sh", append([]string{"-c", script, "sh"}, args...)...), &out)
	return strings.TrimSpace(out.String()), err
}

// which implements finder on the remote server.
func (r runner) which(extra []string, names ...string) string {
	const script = `x=$1; shift; for n in "$@"; do p=$(command -v "$n") && { echo "$p"; exit 0; }; for d in $x; do [ -x "$d/$n" ] && [ ! -d "$d/$n" ] && { echo "$d/$n"; exit 0; }; done; done; exit 1`
	ctx, cancel := context.WithTimeout(context.Background(), lookTimeout)
	defer cancel()
	out, err := r.sh(ctx, nil, script, append([]string{strings.Join(extra, " ")}, names...)...)
	if err != nil {
		return ""
	}
	return out
}

// glob implements finder on the remote server (the patterns are constants of the engines).
func (r runner) glob(pattern string) []string {
	ctx, cancel := context.WithTimeout(context.Background(), lookTimeout)
	defer cancel()
	out, err := r.sh(ctx, nil, `for f in $1; do [ -e "$f" ] && echo "$f"; done; exit 0`, pattern)
	if err != nil || out == "" {
		return nil
	}
	return strings.Split(out, "\n")
}

// ---- files, on this server or the remote one ----

// writeFile writes data at path, readable by the database user only (or by mode).
func (r runner) writeFile(path string, data []byte, mode os.FileMode) error {
	if r.rn == nil {
		root, rel, ok, err := r.rooted(path)
		if err != nil {
			return err
		}
		if !ok {
			return writeOwned(path, data, mode, r.runUser)
		}
		defer root.Close()
		return replaceIn(root, rel, bytes.NewReader(data), mode, chownFile(r.runUser))
	}
	if len(data) > node.MaxStdin {
		return errors.New("arquivo grande demais para outro servidor")
	}
	out, err := r.sh(context.Background(), data, `umask 077; cat > "$1" && chmod "$2" "$1"`, path, fmt.Sprintf("%04o", mode.Perm()))
	if err != nil {
		return fmt.Errorf("gravar %s: %w: %s", filepath.Base(path), err, out)
	}
	return nil
}

// readFile reads a (small) file; a missing one satisfies errors.Is(err, fs.ErrNotExist).
func (r runner) readFile(path string) ([]byte, error) {
	if r.rn == nil {
		root, rel, ok, err := r.rooted(path)
		if err != nil {
			return nil, err
		}
		if !ok {
			return os.ReadFile(path)
		}
		defer root.Close()
		return readIn(root, rel)
	}
	if !r.rn.Exists(path) {
		return nil, fs.ErrNotExist
	}
	var out bytes.Buffer
	if err := r.rn.Exec(context.Background(), r.remoteCmd(nil, nil, "cat", "--", path), &out); err != nil {
		return nil, fmt.Errorf("ler %s: %w", filepath.Base(path), err)
	}
	return out.Bytes(), nil
}

// remove deletes a file; a missing one is not an error.
func (r runner) remove(path string) error {
	if r.rn == nil {
		root, rel, ok, err := r.rooted(path)
		switch {
		case ok && errIsNotExist(err): // the database's folder itself is gone
			return nil
		case err != nil:
			return err
		case ok:
			defer root.Close()
			err = root.Remove(rel)
		default:
			err = os.Remove(path)
		}
		if err != nil && !errIsNotExist(err) {
			return err
		}
		return nil
	}
	_, err := r.sh(context.Background(), nil, `rm -f -- "$1"`, path)
	return err
}

// removeAll deletes a folder tree.
func (r runner) removeAll(path string) error {
	if r.rn == nil {
		root, rel, ok, err := r.rooted(path)
		switch {
		case ok && errIsNotExist(err):
			return nil
		case err != nil:
			return err
		case ok:
			defer root.Close()
			return root.RemoveAll(rel)
		}
		return os.RemoveAll(path)
	}
	_, err := r.sh(context.Background(), nil, `rm -rf -- "$1"`, path)
	return err
}

// copyFile copies src to dst (0600, owned by the database user).
func (r runner) copyFile(src, dst string) error {
	if r.rn == nil {
		in, err := os.Open(src)
		if err != nil {
			return err
		}
		defer in.Close()
		root, rel, ok, err := r.rooted(dst)
		if err != nil {
			return err
		}
		if !ok {
			raw, err := io.ReadAll(in)
			if err != nil {
				return err
			}
			return writeOwned(dst, raw, 0o600, r.runUser)
		}
		defer root.Close()
		return replaceIn(root, rel, in, 0o600, chownFile(r.runUser))
	}
	out, err := r.sh(context.Background(), nil, `umask 077; cp -- "$1" "$2" && chmod 600 "$2"`, src, dst)
	if err != nil {
		return fmt.Errorf("copiar %s: %w: %s", filepath.Base(src), err, out)
	}
	return nil
}

// dirEmpty tells whether a folder has no entries.
func (r runner) dirEmpty(dir string) (bool, error) {
	if r.rn == nil {
		return dirEmpty(dir)
	}
	out, err := r.sh(context.Background(), nil, `ls -A -- "$1"`, dir)
	return out == "", err
}

// gzipFile compresses src into dst.
func (r runner) gzipFile(ctx context.Context, src, dst string) error {
	if r.rn == nil {
		f, err := os.Open(src)
		if err != nil {
			return err
		}
		defer f.Close()
		return gzipTo(f, dst)
	}
	out, err := r.sh(ctx, nil, `umask 077; gzip -c -- "$1" > "$2"`, src, dst)
	if err != nil {
		return fmt.Errorf("gzip: %w: %s", err, out)
	}
	return nil
}

// ---- moving backups between the servers ----

// pull copies the remote file path into the same path on this server and erases the remote one.
func (r runner) pull(ctx context.Context, path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	err = r.rn.Exec(ctx, r.remoteCmd(nil, nil, "cat", "--", path), f)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(path)
		return fmt.Errorf("baixar o backup do servidor %s: %w", r.rn.Name(), err)
	}
	return r.remove(path)
}

// push copies the file at path on this server to the same path on the remote one, in chunks.
func (r runner) push(ctx context.Context, path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	buf := make([]byte, pushChunk)
	first := true
	for {
		n, rerr := io.ReadFull(f, buf)
		if n == 0 && !first {
			break
		}
		script := `umask 077; cat >> "$1"`
		if first {
			script = `umask 077; cat > "$1"`
		}
		var out bytes.Buffer
		if err := r.rn.Exec(ctx, r.remoteCmd(nil, buf[:n], "/bin/sh", "-c", script, "sh", path), &out); err != nil {
			return fmt.Errorf("enviar o backup ao servidor %s: %w", r.rn.Name(), err)
		}
		first = false
		if rerr != nil { // short or empty read: that was the last piece
			break
		}
	}
	return nil
}

// remoteOps drives a database on another server: the engines' client logic runs there through
// the runner, and the backup files stay on this server.
type remoteOps struct {
	hostOps
}

func (o remoteOps) backup(ctx context.Context, inst Instance, dst string, log io.Writer) error {
	defer func() { _ = o.r.remove(dst) }() // the remote copy is only a stop on the way
	if err := o.hostOps.backup(ctx, inst, dst, log); err != nil {
		return err
	}
	return o.r.pull(ctx, dst)
}

func (o remoteOps) restore(ctx context.Context, inst Instance, src string, log io.Writer) error {
	if err := o.r.push(ctx, src); err != nil {
		return err
	}
	defer func() { _ = o.r.remove(src) }()
	return o.hostOps.restore(ctx, inst, src, log)
}
