package dbengine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/viniciusdev772/br_panel/internal/node"
)

type pgEngine struct{}

// pgLibDir holds one folder per installed PostgreSQL major (Debian/Ubuntu and PGDG layout); a
// variable only so the tests can point it at fake binaries (or at nothing, so that a PostgreSQL
// installed on the machine never stands in for their fake programs on PATH).
var pgLibDir = "/usr/lib/postgresql"

type pgBins struct{ dir string }

func (b pgBins) tool(n string) string { return filepath.Join(b.dir, n) }

func (e pgEngine) locate() (any, error) { return e.locateOn(localFinder{}) }

func (pgEngine) locateOn(f finder) (any, error) {
	var dirs []string
	if m := f.glob(pgLibDir + "/*/bin"); len(m) > 0 {
		sort.Slice(m, func(i, j int) bool { return versionKey(m[i]) > versionKey(m[j]) })
		dirs = m
	}
	for _, d := range dirs {
		b := pgBins{dir: d}
		if f.which(nil, b.tool("initdb")) != "" {
			return b, missingList(map[string]string{
				"postgres": f.which(nil, b.tool("postgres")), "initdb": f.which(nil, b.tool("initdb")),
				"psql": f.which(nil, b.tool("psql")), "pg_dump": f.which(nil, b.tool("pg_dump")), "pg_restore": f.which(nil, b.tool("pg_restore")),
			})
		}
	}
	// distributions that put the binaries in PATH (Fedora/Arch/Alpine)
	if p := f.which(nil, "initdb"); p != "" {
		b := pgBins{dir: filepath.Dir(p)}
		return b, missingList(map[string]string{"postgres": f.which([]string{b.dir}, "postgres"), "psql": f.which([]string{b.dir}, "psql"),
			"pg_dump": f.which([]string{b.dir}, "pg_dump"), "pg_restore": f.which([]string{b.dir}, "pg_restore")})
	}
	return pgBins{}, fmt.Errorf("faltam programas: initdb, postgres, psql, pg_dump, pg_restore")
}

// versionKey orders <pgLibDir>/<major>/bin paths numerically.
func versionKey(p string) int {
	parts := strings.Split(strings.TrimRight(p, "/"), "/")
	if n := len(parts); n >= 2 && parts[n-1] == "bin" {
		v, _ := strconv.Atoi(parts[n-2])
		return v
	}
	return 0
}

func (pgEngine) version(b any) string {
	out, err := runner{}.out(context.Background(), nil, b.(pgBins).tool("postgres"), "--version")
	if err != nil {
		return ""
	}
	return firstVersion(out)
}

func (pgEngine) restoreOffline() bool { return false }
func (pgEngine) backupExt() string    { return "sql.gz" }
func (pgEngine) extraUnit() []string {
	return []string{"KillSignal=SIGINT", "TimeoutStopSec=120", "LimitNOFILE=65536"}
}

func (pgEngine) init(ctx context.Context, r runner, inst Instance, b any, log io.Writer) error {
	pw := filepath.Join(inst.Dir, ".pwfile")
	if err := r.writeFile(pw, []byte(inst.Password+"\n"), 0o600); err != nil {
		return err
	}
	defer func() { _ = r.remove(pw) }()
	return r.run(ctx, log, true, []string{"LC_ALL=C.UTF-8"}, b.(pgBins).tool("initdb"),
		"-D", inst.DataDir(), "-U", inst.Username, "--pwfile="+pw, "-E", "UTF8",
		"--auth-local=scram-sha-256", "--auth-host=scram-sha-256", "--no-instructions")
}

const (
	pgHBAMarker  = "# brpanel: public access"
	pgHBAPrivate = "# brpanel: private network"
)

// configure keeps pg_hba.conf in sync with the public flag and, on another server, lets the
// private network (WireGuard) in.
func (pgEngine) configure(r runner, inst Instance, _ any) error {
	path := filepath.Join(inst.DataDir(), "pg_hba.conf")
	raw, err := r.readFile(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) { // before initdb
			return nil
		}
		return err
	}
	var kept []string
	for _, l := range strings.Split(string(raw), "\n") {
		if strings.Contains(l, pgHBAMarker) || strings.Contains(l, pgHBAPrivate) {
			continue
		}
		kept = append(kept, l)
	}
	out := strings.TrimRight(strings.Join(kept, "\n"), "\n") + "\n"
	if inst.BindIP != "" {
		out += "host all all " + node.WGNetwork.String() + " scram-sha-256 " + pgHBAPrivate + "\n"
	}
	if inst.Public {
		out += pgHBAPublicLines(inst)
	}
	if err := ensureTLS(r, inst); err != nil {
		return err
	}
	return r.writeFile(path, []byte(out), 0o600)
}

func (pgEngine) execStart(inst Instance, b any) string {
	cmd := fmt.Sprintf("%s -D %s -c listen_addresses=%s -c port=%d -c unix_socket_directories=%s -c max_connections=100%s",
		b.(pgBins).tool("postgres"), inst.DataDir(), strings.Join(inst.BindAddrs(), ","), inst.Port, inst.RunDir(), pgSSLArgs(inst))
	if libs := preloadLibs(inst); libs != "" { // pg_stat_statements: the library loads at start
		cmd += " -c shared_preload_libraries=" + libs
	}
	return cmd
}

func (pgEngine) env(inst Instance) []string {
	return []string{"PGPASSWORD=" + inst.Password, "PGCONNECT_TIMEOUT=10"}
}

func (e pgEngine) psql(ctx context.Context, r runner, inst Instance, b any, db string, args ...string) (string, error) {
	base := []string{"-h", inst.ConnHost(), "-p", strconv.Itoa(inst.Port), "-U", inst.Username, "-d", db, "-X", "-At", "-v", "ON_ERROR_STOP=1"}
	return r.out(ctx, e.env(inst), b.(pgBins).tool("psql"), append(base, args...)...)
}

func (e pgEngine) postStart(ctx context.Context, r runner, inst Instance, b any, log io.Writer) error {
	have, err := e.psql(ctx, r, inst, b, "postgres", "-c", "SELECT 1 FROM pg_database WHERE datname = '"+inst.DBName+"'")
	if err != nil {
		return err
	}
	if have == "1" {
		return nil
	}
	fmt.Fprintf(log, "$ psql -c CREATE DATABASE %s\n", inst.DBName)
	_, err = e.psql(ctx, r, inst, b, "postgres", "-c", `CREATE DATABASE "`+inst.DBName+`"`)
	return err
}

func (pgEngine) url(inst Instance, host string) string {
	return fmt.Sprintf("postgresql://%s:%s@%s:%d/%s", inst.Username, inst.Password, host, inst.Port, inst.DBName)
}

// backup takes every database of the server (alldbs.go) into one gzip psql script.
func (e pgEngine) backup(ctx context.Context, r runner, inst Instance, b any, dst string, log io.Writer) error {
	dbs, err := e.databases(ctx, r, inst, b, log)
	if err != nil {
		return err
	}
	args := []string{"-c", pgBackupScript, "sh", dst, b.(pgBins).tool("pg_dump"), inst.ConnHost(), strconv.Itoa(inst.Port), inst.Username}
	for _, db := range dbs {
		args = append(args, pgDBHeader(db), db)
	}
	fmt.Fprintf(log, "bancos no backup: %s\n", strings.Join(dbs, ", "))
	return r.run(ctx, log, false, e.env(inst), "/bin/sh", args...)
}

func (e pgEngine) restore(ctx context.Context, r runner, inst Instance, b any, src string, log io.Writer) error {
	if isPGCustomDump(src) { // made before backups took every database: one database, pg_restore
		// --clean/--if-exists replaces existing objects; errors on a few harmless objects are tolerated by pg_restore's exit code 1
		return r.run(ctx, log, false, e.env(inst), b.(pgBins).tool("pg_restore"),
			"-h", inst.ConnHost(), "-p", strconv.Itoa(inst.Port), "-U", inst.Username, "-d", inst.DBName,
			"--clean", "--if-exists", "--no-owner", "--exit-on-error", src)
	}
	args := append([]string{"-c", pgRestoreScript, "sh", src, b.(pgBins).tool("psql")}, pgPsqlRestoreArgs(inst.ConnHost(), inst.Port, inst.Username)...)
	return r.run(ctx, log, false, e.env(inst), "/bin/sh", args...)
}

func (e pgEngine) setPassword(ctx context.Context, r runner, inst Instance, b any, newPassword string) error {
	sql := fmt.Sprintf(`ALTER USER "%s" PASSWORD '%s'`, inst.Username, newPassword)
	// The new password goes on stdin, never in argv: /proc/<pid>/cmdline of a root process is
	// readable by every local account, including the apps'.
	_, err := r.outStdin(ctx, e.env(inst), strings.NewReader(sql+";\n"), b.(pgBins).tool("psql"),
		"-h", inst.ConnHost(), "-p", strconv.Itoa(inst.Port), "-U", inst.Username, "-d", "postgres", "-X", "-At", "-v", "ON_ERROR_STOP=1", "-f", "-")
	return err
}

const pgTablesSQL = `SELECT table_schema || '.' || table_name FROM information_schema.tables
		 WHERE table_schema NOT IN ('pg_catalog','information_schema') AND table_type = 'BASE TABLE' ORDER BY 1`

// tables lists the tables of the connection's database, then those of every other database of the
// server as "db/schema.table" (apps may pick theirs in code).
func (e pgEngine) tables(ctx context.Context, r runner, inst Instance, b any) ([]string, error) {
	out, err := e.psql(ctx, r, inst, b, inst.DBName, "-c", pgTablesSQL)
	if err != nil {
		return nil, err
	}
	items := splitLines(out)
	dbs, err := e.databases(ctx, r, inst, b, io.Discard)
	if err != nil {
		return nil, err
	}
	for _, db := range dbs[1:] {
		more, err := e.psql(ctx, r, inst, b, db, "-c", pgTablesSQL)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", db, err)
		}
		for _, t := range splitLines(more) {
			items = append(items, db+"/"+t)
		}
	}
	return items, nil
}

func splitLines(s string) []string {
	if strings.TrimSpace(s) == "" {
		return []string{}
	}
	return strings.Split(s, "\n")
}

func (e pgEngine) preview(ctx context.Context, r runner, inst Instance, b any, name string) (Preview, error) {
	db := inst.DBName
	if d, rest, other := strings.Cut(name, "/"); other { // "db/schema.table": another database
		if !dbNameRe.MatchString(d) {
			return Preview{}, fmt.Errorf("nome de tabela inválido")
		}
		db, name = d, rest
	}
	schema, table, ok := strings.Cut(name, ".")
	if !ok || !identRe.MatchString(schema) || !identRe.MatchString(table) {
		return Preview{}, fmt.Errorf("nome de tabela inválido")
	}
	qual := fmt.Sprintf(`"%s"."%s"`, schema, table)
	cols, err := e.psql(ctx, r, inst, b, db, "-c",
		fmt.Sprintf(`SELECT column_name FROM information_schema.columns WHERE table_schema='%s' AND table_name='%s' ORDER BY ordinal_position`, schema, table))
	if err != nil {
		return Preview{}, err
	}
	total, _ := e.psql(ctx, r, inst, b, db, "-c", "SELECT count(*) FROM "+qual)
	data, err := e.psql(ctx, r, inst, b, db, "-c",
		fmt.Sprintf(`SELECT COALESCE(json_agg(t), '[]'::json) FROM (SELECT * FROM %s LIMIT 50) t`, qual))
	if err != nil {
		return Preview{}, err
	}
	p := Preview{Columns: splitLines(cols), Total: -1}
	p.Total, _ = strconv.Atoi(total)
	var rows []map[string]any
	if err := json.Unmarshal([]byte(data), &rows); err != nil {
		return Preview{}, err
	}
	for _, row := range rows {
		line := make([]string, len(p.Columns))
		for i, c := range p.Columns {
			line[i] = cell(row[c])
		}
		p.Rows = append(p.Rows, line)
	}
	return p, nil
}

// cell renders a JSON value as a table cell.
func cell(v any) string {
	switch x := v.(type) {
	case nil:
		return "NULL"
	case string:
		return x
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	default:
		b, _ := json.Marshal(x)
		return string(b)
	}
}
