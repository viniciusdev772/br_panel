package dbengine

import (
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// Backup, restore and password change of MariaDB and MongoDB containers. The host engines write
// their dump to a path or read it from one; here the dump program runs in the container and its
// stdout/stdin are streamed through the exec connection, so the files stay owned by the panel and
// nothing depends on which user the exec runs as. Secrets travel in the exec environment (MYSQL_PWD)
// or in a 0600 file of the run folder (mongo --config), never in argv.

// execCapture runs a program in the container with its stdout written to out.
func execCapture(ctx context.Context, ct *containerRunner, env []string, stdin io.Reader, out io.Writer, log io.Writer, name string, args ...string) error {
	fmt.Fprintf(log, "$ %s %s\n", filepath.Base(name), strings.Join(args, " "))
	code, err := ct.exec(ctx, env, stdin, out, log, name, args...)
	if err != nil {
		return fmt.Errorf("%s: %w", filepath.Base(name), err)
	}
	if code != 0 {
		return fmt.Errorf("%s: terminou com código %d", filepath.Base(name), code)
	}
	return nil
}

// dumpFile creates dst (0600) and returns it; gz wraps it in a gzip writer.
type dumpFile struct {
	f  *os.File
	zw *gzip.Writer
}

func newDumpFile(dst string, gz bool) (*dumpFile, error) {
	f, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return nil, err
	}
	d := &dumpFile{f: f}
	if gz {
		d.zw = gzip.NewWriter(f)
	}
	return d, nil
}

func (d *dumpFile) Write(p []byte) (int, error) {
	if d.zw != nil {
		return d.zw.Write(p)
	}
	return d.f.Write(p)
}

func (d *dumpFile) Close() error {
	if d.zw != nil {
		if err := d.zw.Close(); err != nil {
			d.f.Close()
			return err
		}
	}
	return d.f.Close()
}

// toFile runs the dump program and streams its stdout into dst; the file is removed on failure.
func toFile(ctx context.Context, ct *containerRunner, env []string, dst string, gz bool, log io.Writer, name string, args ...string) error {
	d, err := newDumpFile(dst, gz)
	if err != nil {
		return err
	}
	err = execCapture(ctx, ct, env, nil, d, log, name, args...)
	if cerr := d.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(dst)
	}
	return err
}

// ---- MariaDB ----

func mysqlDockerBackup(ctx context.Context, ct *containerRunner, inst Instance, dst string, log io.Writer) error {
	e := mysqlEngine{}
	listed, err := ct.out(ctx, e.env(inst), nil, "mariadb", e.clientArgs(inst, "-B", "-N", "--raw", "-e", mysqlListDBs)...)
	if err != nil {
		return fmt.Errorf("listar os bancos: %w", err)
	}
	dbs := allDatabases(inst.DBName, splitLines(listed), log)
	return toFile(ctx, ct, e.env(inst), dst, true, log, "mariadb-dump", e.clientArgs(inst, mysqlDumpArgs(dbs)...)...)
}

func mysqlDockerRestore(ctx context.Context, ct *containerRunner, inst Instance, src string, log io.Writer) error {
	in, err := gunzipOpen(src)
	if err != nil {
		return err
	}
	defer in.Close()
	e := mysqlEngine{}
	return execCapture(ctx, ct, e.env(inst), in, log, log, "mariadb", e.clientArgs(inst, inst.DBName)...)
}

// sqlString quotes s as a SQL string literal.
func sqlString(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

// mysqlDockerSetPassword changes the password of the admin account for every host it exists on
// (the image creates root@localhost and root@%; the exec client connects over the loopback, which
// matches the first). The statement goes on stdin: an exec's command line is visible in
// `docker inspect` and in /proc of the container.
func mysqlDockerSetPassword(ctx context.Context, ct *containerRunner, inst Instance, pw string) error {
	e := mysqlEngine{}
	user := sqlString(inst.Username)
	sql := fmt.Sprintf("ALTER USER %[1]s@'%%' IDENTIFIED BY %[2]s;\nALTER USER IF EXISTS %[1]s@'localhost' IDENTIFIED BY %[2]s;\nFLUSH PRIVILEGES;\n", user, sqlString(pw))
	_, err := ct.out(ctx, e.env(inst), strings.NewReader(sql), "mariadb", e.clientArgs(inst)...)
	return err
}

// ---- MongoDB ----

// mongoRestoreExcludes keeps the restore from replacing the accounts and the server version: the
// dump holds every database (configFile), admin.system.users included, and putting an old one back
// with --drop would lock the panel out.
var mongoRestoreExcludes = []string{"--nsExclude=admin.system.users", "--nsExclude=admin.system.roles", "--nsExclude=admin.system.version"}

func mongoDockerBackup(ctx context.Context, ct *containerRunner, inst Instance, dst string, log io.Writer) error {
	cfg, cleanup, err := mongoEngine{}.configFile(ctx, runner{ct: ct}, inst)
	if err != nil {
		return err
	}
	defer cleanup()
	// --archive without a path writes to stdout; --gzip compresses the archive itself.
	return toFile(ctx, ct, nil, dst, false, log, "mongodump", "--config="+cfg, "--archive", "--gzip")
}

func mongoDockerRestore(ctx context.Context, ct *containerRunner, inst Instance, src string, log io.Writer) error {
	cfg, cleanup, err := mongoEngine{}.configFile(ctx, runner{ct: ct}, inst)
	if err != nil {
		return err
	}
	defer cleanup()
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	args := append([]string{"--config=" + cfg, "--archive", "--gzip", "--drop"}, mongoRestoreExcludes...)
	return execCapture(ctx, ct, nil, in, log, log, "mongorestore", args...)
}
