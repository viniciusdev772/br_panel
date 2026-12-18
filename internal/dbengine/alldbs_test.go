package dbengine

import (
	"bytes"
	"slices"
	"strings"
	"testing"
)

// The backup takes the connection's database first, then every other one the server listed; a name
// that could break out of the SQL header or read as an option is left out, with a warning.
func TestAllDatabasesKeepsSafeNamesOnly(t *testing.T) {
	var log bytes.Buffer
	listed := []string{"app", "openitch", "loja-2", " vendas ", "", `x"; DROP DATABASE app; --`, "a'b", "-Fc", "../etc", "com espaço", `a\b`, strings.Repeat("a", 70)}
	got := allDatabases("app", listed, &log)
	if !slices.Equal(got, []string{"app", "openitch", "loja-2", "vendas"}) {
		t.Errorf("bancos = %q", got)
	}
	for _, bad := range []string{`x\"; DROP DATABASE app; --`, "a'b", "-Fc", "../etc", "com espaço"} {
		if !strings.Contains(log.String(), bad) {
			t.Errorf("o banco %q deveria ser avisado no log:\n%s", bad, log.String())
		}
	}
	if got := allDatabases("app", nil, &log); !slices.Equal(got, []string{"app"}) {
		t.Errorf("sem lista, só o banco da conexão: %q", got)
	}
}

// The header recreates a missing database and connects to it before its dump.
func TestPGDBHeader(t *testing.T) {
	h := pgDBHeader("openitch")
	for _, want := range []string{
		"\\connect postgres\n",
		`SELECT 'CREATE DATABASE "openitch"' WHERE NOT EXISTS (SELECT FROM pg_catalog.pg_database WHERE datname = 'openitch')\gexec`,
		"\\connect \"openitch\"\n",
	} {
		if !strings.Contains(h, want) {
			t.Errorf("cabeçalho sem %q:\n%s", want, h)
		}
	}
	if strings.Contains(pgListDBs, "FROM pg_database") {
		t.Error("a listagem não pode parecer a sondagem do postStart")
	}
}

// --databases makes the dump create and USE each database, so the restore puts each one back.
func TestMySQLDumpArgsTakeEveryDatabase(t *testing.T) {
	got := strings.Join(mysqlDumpArgs([]string{"app", "loja"}), " ")
	if got != "--single-transaction --routines --triggers --databases app loja" {
		t.Errorf("args = %s", got)
	}
	if !strings.Contains(mysqlListDBs, "'mysql'") {
		t.Error("o banco mysql (contas) não pode entrar no backup")
	}
}

// The Data tab lists the tables of other databases as "db/table"; both parts are checked before
// they are quoted into SQL.
func TestMySQLTableNames(t *testing.T) {
	for in, want := range map[string]string{"clientes": "`clientes`", "loja/pedidos": "`loja`.`pedidos`"} {
		if got, ok := mysqlTable(in); !ok || got != want {
			t.Errorf("%q = %q %v", in, got, ok)
		}
	}
	for _, bad := range []string{"a`; DROP TABLE x; --", "loja/", "/x", "lo ja/x", "loja/x`y", "a/b/c", "../x", ""} {
		if _, ok := mysqlTable(bad); ok {
			t.Errorf("%q deveria ser recusado", bad)
		}
	}
}

// Backups made before every database went in are one pg_dump -Fc file: they keep pg_restore.
func TestIsPGCustomDump(t *testing.T) {
	if !isPGCustomDump("/x/20261030-153045.dump") || isPGCustomDump("/x/20261030-153045.sql.gz") {
		t.Error("formato do backup do PostgreSQL")
	}
}
