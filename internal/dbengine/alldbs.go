package dbengine

import (
	"context"
	"fmt"
	"io"
	"os"
	"regexp"
	"strconv"
	"strings"
)

// Backups cover every user database of the server, not only the one in the connection string:
// apps often choose their database in code, and the panel itself gives a database user a database
// of its own (roles.go). The dump used to name the connection's database and left the others out.
// The names come from the server, so they are checked before they reach an argument list or SQL.

// dbNameRe accepts the database names a backup passes on: no quotes, backslashes, spaces or a
// leading "-", so a name is safe inside "…" and '…' in SQL and never reads as an option.
var dbNameRe = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_$-]{0,62}$`)

// allDatabases is main followed by the other databases the server listed. A name that could not
// be passed on safely is left out with a warning in the backup's log, never silently.
func allDatabases(main string, listed []string, log io.Writer) []string {
	out := []string{main}
	for _, n := range listed {
		n = strings.TrimSpace(n)
		if n == "" || n == main {
			continue
		}
		if !dbNameRe.MatchString(n) {
			fmt.Fprintf(log, "AVISO: o banco %q ficou fora do backup: o nome tem caracteres que o painel não repassa com segurança\n", n)
			continue
		}
		out = append(out, n)
	}
	return out
}

// ---- PostgreSQL ----

// pgListDBs lists the databases a backup takes. Written with pg_catalog. so that it never matches
// the probes of postStart ("FROM pg_database").
const pgListDBs = `SELECT datname FROM pg_catalog.pg_database WHERE datallowconn AND NOT datistemplate ORDER BY 1`

// databases lists the server's databases, the connection's one first.
func (e pgEngine) databases(ctx context.Context, r runner, inst Instance, b any, log io.Writer) ([]string, error) {
	out, err := e.psql(ctx, r, inst, b, "postgres", "-c", pgListDBs)
	if err != nil {
		return nil, fmt.Errorf("listar os bancos: %w", err)
	}
	return allDatabases(inst.DBName, splitLines(out), log), nil
}

// pgDBHeader precedes the dump of one database in a backup (psql script): it creates the database
// when it is missing and connects to it, so one file restores them all. The dumps themselves are
// pg_dump --clean --if-exists, which replaces the objects as pg_restore --clean did.
func pgDBHeader(db string) string {
	return fmt.Sprintf("\\connect postgres\nSELECT 'CREATE DATABASE \"%[1]s\"' WHERE NOT EXISTS (SELECT FROM pg_catalog.pg_database WHERE datname = '%[1]s')\\gexec\n\\connect \"%[1]s\"\n", db)
}

// pgDumpFlags are the pg_dump options of every database in a backup (plain SQL).
var pgDumpFlags = []string{"--clean", "--if-exists", "--no-owner"}

// pgBackupScript writes the backup of a systemd PostgreSQL (this server or another one): for each
// (header, database) pair it appends the header and the plain dump, then compresses. Every value
// is a positional argument, never part of the script; set -e stops at the first failing pg_dump.
const pgBackupScript = `set -e; umask 077
o=$1; d=$2; h=$3; p=$4; u=$5; shift 5
trap 'rm -f -- "$o.part"' EXIT
: > "$o.part"
while [ $# -gt 1 ]; do
  printf '%s' "$1" >> "$o.part"
  "$d" -h "$h" -p "$p" -U "$u" --clean --if-exists --no-owner "$2" >> "$o.part"
  shift 2
done
gzip -c -- "$o.part" > "$o"`

// pgRestoreScript checks the whole archive first (a cut file must not run half a restore), then
// feeds it to the client in "$@"; the pipeline's status is the client's.
const pgRestoreScript = `set -e; f=$1; shift; gzip -t -- "$f"; gzip -dc -- "$f" | "$@"`

// pgPsqlRestoreArgs are the psql options that run a backup: from the maintenance database, stop at
// the first error.
func pgPsqlRestoreArgs(host string, port int, user string) []string {
	return []string{"-h", host, "-p", strconv.Itoa(port), "-U", user, "-d", "postgres", "-X", "-q", "-v", "ON_ERROR_STOP=1"}
}

// isPGCustomDump reports a backup made before every database went into it: one pg_dump -Fc file.
func isPGCustomDump(file string) bool { return strings.HasSuffix(file, ".dump") }

// pgDockerBackup streams one pg_dump per database out of the container into dst (gzip), each
// after its header. The password travels in the exec environment.
func pgDockerBackup(ctx context.Context, ct *containerRunner, inst Instance, dbs []string, dst string, log io.Writer) error {
	f, err := newDumpFile(dst, true)
	if err != nil {
		return err
	}
	for _, db := range dbs {
		if _, err = io.WriteString(f, pgDBHeader(db)); err != nil {
			break
		}
		args := append([]string{"-h", "127.0.0.1", "-p", strconv.Itoa(inst.Port), "-U", inst.Username}, pgDumpFlags...)
		if err = execCapture(ctx, ct, pgEngine{}.env(inst), nil, f, log, "pg_dump", append(args, db)...); err != nil {
			break
		}
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(dst)
	}
	return err
}

// pgDockerRestore runs a backup (gzip SQL) through psql in the container, reading it from stdin.
func pgDockerRestore(ctx context.Context, ct *containerRunner, inst Instance, src string, log io.Writer) error {
	in, err := gunzipOpen(src)
	if err != nil {
		return err
	}
	defer in.Close()
	return execCapture(ctx, ct, pgEngine{}.env(inst), in, log, log, "psql", pgPsqlRestoreArgs("127.0.0.1", inst.Port, inst.Username)...)
}

// ---- MariaDB / MySQL ----

// mysqlListDBs lists the user databases; the server's own schemas stay out (mysql holds the
// accounts, and restoring it would replace the panel's password).
const mysqlListDBs = `SELECT schema_name FROM information_schema.schemata WHERE schema_name NOT IN ('information_schema','mysql','performance_schema','sys') ORDER BY 1`

// mysqlDumpArgs dumps every listed database. --databases writes CREATE DATABASE IF NOT EXISTS and
// USE before each one, so the restore puts each back in its own database (older one-database dumps
// still go to the database of the connection, which the client keeps as its default).
func mysqlDumpArgs(dbs []string) []string {
	return append([]string{"--single-transaction", "--routines", "--triggers", "--databases"}, dbs...)
}
