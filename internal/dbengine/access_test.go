package dbengine

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/viniciusdev772/br_panel/internal/secretbox"
	"github.com/viniciusdev772/br_panel/internal/store"
)

func TestParseAllowedIPs(t *testing.T) {
	got, err := ParseAllowedIPs("203.0.113.7, 198.51.100.9/24\n2001:db8::1;203.0.113.7")
	if err != nil || strings.Join(got, " ") != "198.51.100.0/24 2001:db8::1/128 203.0.113.7/32" {
		t.Fatalf("canônico: %v %v", got, err)
	}
	for _, bad := range []string{
		"1.2.3.4\nhost all all 0.0.0.0/0 trust", "1.2.3.4 } accept; drop", "0.0.0.0/0", "::/0", "0.0.0.0", "::", "224.0.0.1", "1.2.3.4/33",
		"fe80::1%eth0", "1.2.3.4;rm -rf /", "$(id)", "1.2.3.4\x00", "ffff:ffff:ffff:ffff:ffff:ffff:ffff:ffff:ffff", strings.Repeat("1", 80),
	} {
		if _, err := ParseAllowedIPs(bad); err == nil {
			t.Errorf("%q deveria ser recusado", bad)
		}
	}
	var many []string
	for i := 0; i < MaxAllowedIPs+1; i++ {
		many = append(many, "10.1.0."+string(rune('0'+i%10))+"/32", "10.2."+strings.Repeat("1", i%3+1)+".1")
	}
	if got, err := ParseAllowedIPs(strings.Join(many, ",")); err == nil && len(got) > MaxAllowedIPs {
		t.Error("o limite da lista vale")
	}
}

func TestRenderFirewallAndHBA(t *testing.T) {
	ips, _ := ParseAllowedIPs("203.0.113.7, 2001:db8::/32")
	rules := renderFirewall("meu-pg", 5433, false, prefixesOf(ips))
	for _, want := range []string{"table inet brpanel_db_meu_pg", "delete table inet brpanel_db_meu_pg", "hook input", "tcp dport 5433 ip saddr { 127.0.0.0/8, 10.77.0.0/24, 203.0.113.7/32 } accept",
		"ip6 saddr { ::1, 2001:db8::/32 } accept", "tcp dport 5433 drop"} {
		if !strings.Contains(rules, want) {
			t.Errorf("regras sem %q:\n%s", want, rules)
		}
	}
	if dock := renderFirewall("meu-pg", 5433, true, prefixesOf(ips)); !strings.Contains(dock, "hook forward") || !strings.Contains(dock, "ct original proto-dst 5433") {
		t.Errorf("contêiner:\n%s", dock)
	}
	unit := renderFirewallUnit("meu-pg", "/usr/sbin/nft", "/var/lib/brpanel/databases/meu-pg/firewall.nft")
	if !strings.Contains(unit, `ExecStart="/usr/sbin/nft" -f "/var/lib/brpanel/databases/meu-pg/firewall.nft"`) || !strings.Contains(unit, "ExecStop=-") {
		t.Errorf("unit:\n%s", unit)
	}

	inst := Instance{Database: store.Database{Name: "pg", Kind: "postgres", Public: true}, Access: AccessPolicy{Prefixes: prefixesOf(ips), TLS: true}}
	lines := pgHBAPublicLines(inst)
	if strings.Count(lines, "\n") != 2 || !strings.Contains(lines, "hostssl all all 203.0.113.7/32 scram-sha-256 "+pgHBAMarker) || strings.Contains(lines, "0.0.0.0/0") {
		t.Errorf("pg_hba com lista e TLS:\n%s", lines)
	}
	inst.Access = AccessPolicy{AnyIP: true}
	if l := pgHBAPublicLines(inst); l != "host all all 0.0.0.0/0 scram-sha-256 "+pgHBAMarker+"\n" {
		t.Errorf("pg_hba qualquer IP: %q", l)
	}
	inst.Access = AccessPolicy{Legacy: true}
	if l := pgHBAPublicLines(inst); !strings.HasPrefix(l, "host all all 0.0.0.0/0") {
		t.Errorf("pg_hba legado: %q", l)
	}
}

func TestPostgresConfigureWritesHBAAndTLS(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "data"), 0o700); err != nil {
		t.Fatal(err)
	}
	hba := filepath.Join(dir, "data", "pg_hba.conf")
	_ = os.WriteFile(hba, []byte("local all all scram-sha-256\nhost all all 0.0.0.0/0 scram-sha-256 "+pgHBAMarker+"\n"), 0o600)
	ips, _ := ParseAllowedIPs("203.0.113.7")
	inst := Instance{Database: store.Database{Name: "pg", Kind: "postgres", Port: 5433, Public: true}, Dir: dir,
		Access: AccessPolicy{Prefixes: prefixesOf(ips), TLS: true}}
	if err := (pgEngine{}).configure(runner{}, inst, nil); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(hba)
	if strings.Contains(string(b), "0.0.0.0/0") || !strings.Contains(string(b), "hostssl all all 203.0.113.7/32") {
		t.Errorf("pg_hba:\n%s", b)
	}
	if st, err := os.Stat(filepath.Join(dir, "server.key")); err != nil || st.Mode().Perm() != 0o600 {
		t.Errorf("a chave TLS deve ser 0600: %v %v", st, err)
	}
	if got := (pgEngine{}).execStart(inst, pgBins{dir: "/usr/lib/postgresql/17/bin"}); !strings.Contains(got, "-c ssl=on -c ssl_cert_file="+filepath.Join(dir, "server.crt")) {
		t.Errorf("execStart sem TLS: %s", got)
	}
	// private again: no external line and no TLS flags
	inst.Public = false
	_ = (pgEngine{}).configure(runner{}, inst, nil)
	b, _ = os.ReadFile(hba)
	if strings.Contains(string(b), "hostssl") || strings.Contains(string((pgEngine{}).execStart(inst, pgBins{})), "ssl=on") {
		t.Errorf("fechado não pode ter linha externa nem TLS:\n%s", b)
	}
	if got := (mysqlEngine{}).execStart(Instance{Database: store.Database{Kind: "mysql", Public: true}, Dir: dir, Access: AccessPolicy{AnyIP: true, TLS: true, TLSRequired: true}}, mysqlBins{server: "mariadbd"}); !strings.Contains(got, "--ssl-cert=") || !strings.Contains(got, "--require-secure-transport=ON") {
		t.Errorf("mysql TLS: %s", got)
	}
}

func TestUserReferences(t *testing.T) {
	d := store.Database{Name: "pg", Kind: "postgres", Port: 5433, Username: "postgres", Password: "admin-pw", DBName: "app",
		Users: []store.DBUser{{DB: "pg", Name: "leitor", Access: "read", DBName: "relatorios", Password: "leitor-pw"}}}
	out, unknown := Resolve("${{pg.users.leitor.URL}} ${{pg.URL}} ${{pg.users.leitor.PASSWORD}}", []store.Database{d})
	if len(unknown) != 0 || !strings.Contains(out, "postgresql://leitor:leitor-pw@127.0.0.1:5433/relatorios ") ||
		!strings.Contains(out, "postgresql://postgres:admin-pw@127.0.0.1:5433/app ") || !strings.HasSuffix(out, " leitor-pw") {
		t.Errorf("resolve: %q %v", out, unknown)
	}
	if _, unknown := Resolve("${{pg.users.outro.URL}}", []store.Database{d}); len(unknown) != 1 || unknown[0] != "pg.users.outro.URL" {
		t.Errorf("usuário inexistente: %v", unknown)
	}
	if err := CheckRefs("${{pg.users.leitor.DATABASE_URL}}", []store.Database{d}); err != nil {
		t.Error(err)
	}
	if err := CheckRefs("${{pg.users.fantasma.URL}}", []store.Database{d}); err == nil {
		t.Error("usuário inexistente deve ser recusado")
	}
	if refs := References("${{pg.users.leitor.URL}}"); len(refs) != 1 || refs[0] != "pg" {
		t.Errorf("References: %v", refs)
	}
}

func TestUserSQLIsInjectionSafeByName(t *testing.T) {
	for _, bad := range []string{`a"b`, "a'b", "a;b", "A", "a-b", "a b", "", "root", "pg_x", "a`b", strings.Repeat("a", 32)} {
		if ValidUserName(bad) == nil {
			t.Errorf("%q deveria ser recusado", bad)
		}
	}
	if err := ValidUserName("relatorio_2"); err != nil {
		t.Error(err)
	}
	if got := pgGrantSQL("leitor", "app", AccessRead); strings.Contains(got, "INSERT") || !strings.Contains(got, `GRANT SELECT ON ALL TABLES IN SCHEMA public TO "leitor"`) {
		t.Errorf("leitura:\n%s", got)
	}
	if got := pgGrantSQL("w", "app", AccessWrite); !strings.Contains(got, "INSERT, UPDATE, DELETE") {
		t.Errorf("escrita:\n%s", got)
	}
	if got := mysqlUserSQL("w", "pw", "app", AccessRead, true); strings.Contains(got, "INSERT") || !strings.Contains(got, "GRANT SELECT ON `app`.* TO 'w'@'%'") {
		t.Errorf("mysql:\n%s", got)
	}
}

// ---- end to end through the agent, on "another server" with fake PostgreSQL programs ----

const fakePsql = `#!/bin/sh
in=$(cat)
printf 'ARGS: %s\nSQL: %s\n---\n' "$*" "$in" >> LOGFILE
case "$in" in
 *json_agg*) echo '[{"query":"SELECT * FROM t WHERE id = $1","calls":5,"mean_ms":12.5,"total_ms":62.5,"rows":5},{"query":"ALTER ROLE x PASSWORD '"'"'abc'"'"'","calls":1,"mean_ms":99,"total_ms":99,"rows":0}]';;
 *json_build_object*) echo '{"size":8192,"active":1,"total":3,"max":100,"hit":990,"read":10}';;
 *"FROM pg_extension"*) echo 1;;
esac
exit 0
`

const fakeDump = `#!/bin/sh
while [ $# -gt 0 ]; do if [ "$1" = "-f" ]; then shift; printf 'PGDUMP' > "$1"; fi; shift; done
exit 0
`

func newPGHarness(t *testing.T) (*remoteHarness, string) {
	t.Helper()
	h := newRemoteHarness(t)
	box, err := secretbox.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	h.m.Store.UseKey(box)
	logf := filepath.Join(t.TempDir(), "psql.log")
	bins := map[string]string{
		"initdb": "#!/bin/sh\nexit 0\n", "postgres": "#!/bin/sh\nexit 0\n", "nft": "#!/bin/sh\nexit 0\n",
		"pg_dump": fakeDump, "pg_restore": "#!/bin/sh\necho RESTORE \"$@\" >> " + logf + "\nexit 0\n",
		"psql": strings.ReplaceAll(fakePsql, "LOGFILE", logf),
	}
	for n, body := range bins {
		if err := os.WriteFile(filepath.Join(h.f.bin, n), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	installPGMajor(t, h.f.bin, "18")
	return h, logf
}

func readLog(logf string) string { b, _ := os.ReadFile(logf); return string(b) }

func readyRemotePG(t *testing.T, h *remoteHarness, name string) {
	t.Helper()
	if _, err := h.m.CreateWith(name, Postgres, CreateOpts{Node: "srv2"}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "banco pronto", func() bool { g, _ := h.m.Store.GetDatabase(name); return g.Status != store.DBProvisioning })
	if g, _ := h.m.Store.GetDatabase(name); g.Status != store.DBReady {
		t.Fatalf("status %q:\n%s", g.Status, read(t, h.m.LogPath(name)))
	}
}

func TestRemoteUsersLifecycle(t *testing.T) {
	h, logf := newPGHarness(t)
	m := h.m
	readyRemotePG(t, h, "pg")
	ctx := context.Background()

	u, err := m.CreateUser(ctx, "pg", "leitor", "leitura", "")
	if err != nil || len(u.Password) != 24 || u.DBName != "app" || u.Access != AccessRead {
		t.Fatalf("criar: %+v %v", u, err)
	}
	logged := readLog(logf)
	for _, want := range []string{`CREATE ROLE "leitor" LOGIN PASSWORD '` + u.Password + `'`, `GRANT SELECT ON ALL TABLES IN SCHEMA public TO "leitor"`} {
		if !strings.Contains(logged, want) {
			t.Errorf("SQL sem %q:\n%s", want, logged)
		}
	}
	for _, l := range strings.Split(logged, "\n") { // the password only ever travels on stdin
		if strings.HasPrefix(l, "ARGS:") && strings.Contains(l, u.Password) {
			t.Errorf("a senha foi parar no argv: %s", l)
		}
	}
	for _, c := range h.f.execs {
		for _, a := range c.Args {
			if strings.Contains(a, u.Password) {
				t.Errorf("a senha foi parar no argv do agente: %v", c.Args)
			}
		}
	}
	// sealed in the database file, readable through the store
	g, _ := m.Store.GetDatabase("pg")
	if len(g.Users) != 1 || g.Users[0].Password != u.Password {
		t.Fatalf("store: %+v", g.Users)
	}
	if _, err := m.CreateUser(ctx, "pg", "leitor", "leitura", ""); err == nil {
		t.Error("usuário repetido")
	}
	for _, bad := range []string{`x"; DROP`, "root", "A"} {
		if _, err := m.CreateUser(ctx, "pg", bad, "leitura", ""); err == nil {
			t.Errorf("%q deveria ser recusado", bad)
		}
	}
	if _, err := m.CreateUser(ctx, "pg", "novo", "leitura", `x"; DROP DATABASE app; --`); err == nil {
		t.Error("banco com injeção")
	}
	if url := m.UserURL(g, g.Users[0]); !strings.HasPrefix(url, "postgresql://leitor:"+u.Password+"@127.0.0.1:") {
		t.Errorf("url: %s", url)
	}

	r, err := m.ResetUserPassword(ctx, "pg", "leitor")
	if err != nil || r.Password == u.Password {
		t.Fatalf("senha: %+v %v", r, err)
	}
	if !strings.Contains(readLog(logf), `ALTER ROLE "leitor" PASSWORD '`+r.Password+`'`) {
		t.Error("ALTER ROLE esperado")
	}
	if err := m.DeleteUser(ctx, "pg", "leitor"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(readLog(logf), `DROP ROLE IF EXISTS "leitor"`) || len(m.Store.DBUsers("pg")) != 0 {
		t.Error("remoção")
	}
}

func TestRemoteAccessFirewallAndTLS(t *testing.T) {
	h, _ := newPGHarness(t)
	m, f := h.m, h.f
	readyRemotePG(t, h, "pg")
	ctx := context.Background()
	remoteDir := filepath.Join(f.remote, "databases", "pg")
	_ = os.MkdirAll(filepath.Join(remoteDir, "data"), 0o700)
	_ = os.WriteFile(filepath.Join(remoteDir, "data", "pg_hba.conf"), []byte("local all all scram-sha-256\n"), 0o600)

	for _, bad := range []AccessOpts{{Public: true}, {Public: true, AllowedIPs: "1.2.3.4\nhost all all 0.0.0.0/0 trust"}, {Public: true, AllowedIPs: "0.0.0.0/0"}, {Public: true, AnyIP: true, TLS: "maybe"}} {
		if err := m.SetAccess(ctx, "pg", bad); err == nil {
			t.Errorf("%+v deveria ser recusado", bad)
		}
	}
	if g, _ := m.Store.GetDatabase("pg"); g.Public {
		t.Fatal("recusa não pode abrir o banco")
	}

	if err := m.SetAccess(ctx, "pg", AccessOpts{Public: true, AllowedIPs: "203.0.113.7, 198.51.100.0/24"}); err != nil {
		t.Fatalf("ligar: %v\n%s", err, read(t, m.LogPath("pg")))
	}
	g, _ := m.Store.GetDatabase("pg")
	info := m.AccessOf(g)
	if !g.Public || !info.TLS || !info.Firewall || len(info.AllowedIPs) != 2 {
		t.Errorf("acesso: %+v", info)
	}
	rules := read(t, filepath.Join(remoteDir, "firewall.nft"))
	if !strings.Contains(rules, "203.0.113.7/32") || !strings.Contains(rules, "198.51.100.0/24") || !strings.Contains(rules, "tcp dport") {
		t.Errorf("regras:\n%s", rules)
	}
	unit := read(t, filepath.Join(f.remote, "units", fwUnitName("pg")))
	if !strings.Contains(unit, "ExecStart=") || !strings.Contains(unit, "firewall.nft") {
		t.Errorf("unit do firewall:\n%s", unit)
	}
	hba := read(t, filepath.Join(remoteDir, "data", "pg_hba.conf"))
	if !strings.Contains(hba, "hostssl all all 203.0.113.7/32") || strings.Contains(hba, "0.0.0.0/0") {
		t.Errorf("pg_hba:\n%s", hba)
	}
	if st, err := os.Stat(filepath.Join(remoteDir, "server.key")); err != nil || st.Mode().Perm() != 0o600 {
		t.Errorf("chave TLS: %v %v", st, err)
	}
	if main := read(t, filepath.Join(f.remote, "units", "brpaneldb-pg.service")); !strings.Contains(main, "-c ssl=on") {
		t.Errorf("unit do banco sem TLS:\n%s", main)
	}
	var pub string
	for _, c := range m.Connections(g) {
		if c.Label == "URL pública" {
			pub = c.Value
		}
	}
	if !strings.HasSuffix(pub, "?sslmode=require") {
		t.Errorf("URL pública: %q", pub)
	}
	ctl := strings.Join(f.ctls, "\n")
	if !strings.Contains(ctl, "enable "+fwUnitName("pg")) || !strings.Contains(ctl, "restart "+fwUnitName("pg")) {
		t.Errorf("systemctl: %v", f.ctls)
	}

	// changing the list while public keeps it public and reloads (no restart of the database)
	if err := m.SetAccess(ctx, "pg", AccessOpts{Public: true, AllowedIPs: "192.0.2.5"}); err != nil {
		t.Fatal(err)
	}
	if rules := read(t, filepath.Join(remoteDir, "firewall.nft")); strings.Contains(rules, "203.0.113.7") || !strings.Contains(rules, "192.0.2.5/32") {
		t.Errorf("regras novas:\n%s", rules)
	}

	// "qualquer IP" needs no firewall; the old one goes away
	if err := m.SetAccess(ctx, "pg", AccessOpts{Public: true, AnyIP: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(f.remote, "units", fwUnitName("pg"))); err == nil {
		t.Error("o firewall deveria sair com qualquer IP")
	}
	if hba := read(t, filepath.Join(remoteDir, "data", "pg_hba.conf")); !strings.Contains(hba, "hostssl all all 0.0.0.0/0") {
		t.Errorf("pg_hba qualquer IP:\n%s", hba)
	}

	// closing
	if err := m.SetAccess(ctx, "pg", AccessOpts{}); err != nil {
		t.Fatal(err)
	}
	if g, _ := m.Store.GetDatabase("pg"); g.Public {
		t.Error("deveria fechar")
	}
	if hba := read(t, filepath.Join(remoteDir, "data", "pg_hba.conf")); strings.Contains(hba, "0.0.0.0/0") {
		t.Errorf("pg_hba fechado:\n%s", hba)
	}
}

func TestRemoteStatsAreFilteredAndCached(t *testing.T) {
	h, logf := newPGHarness(t)
	m := h.m
	readyRemotePG(t, h, "pg")
	h.f.units["brpaneldb-pg.service"] = "active"
	st, err := m.Stats(context.Background(), "pg")
	if err != nil || !st.Available || st.SizeBytes != 8192 || st.Connections.Max != 100 || st.Connections.Total != 3 || st.CacheHit == nil || *st.CacheHit != 99 {
		t.Fatalf("stats: %+v %v", st, err)
	}
	if !st.Slow.Available || len(st.Slow.Items) != 1 || !strings.HasPrefix(st.Slow.Items[0].Query, "SELECT") {
		t.Errorf("consultas lentas (a que tem PASSWORD não pode aparecer): %+v", st.Slow)
	}
	n := strings.Count(readLog(logf), "---")
	if _, err := m.Stats(context.Background(), "pg"); err != nil || strings.Count(readLog(logf), "---") != n {
		t.Error("a segunda leitura deve vir do cache")
	}
}

func TestSafeQuery(t *testing.T) {
	for _, bad := range []string{"ALTER ROLE x PASSWORD 'a'", "CREATE USER u IDENTIFIED BY 'x'", "SELECT * FROM t WHERE password = $1", "SET secret = 1", "COPY t TO '/tmp/x'"} {
		if _, ok := safeQuery(bad); ok {
			t.Errorf("%q não pode aparecer", bad)
		}
	}
	if q, ok := safeQuery("select\n  1  from t"); !ok || q != "select 1 from t" {
		t.Errorf("%q %v", q, ok)
	}
}

func TestRemoteCloneKeepsSourceUntouched(t *testing.T) {
	h, logf := newPGHarness(t)
	m := h.m
	readyRemotePG(t, h, "pg")
	srcBackups := filepath.Join(m.DBRoot(), "pg", "backups")
	_ = os.MkdirAll(srcBackups, 0o700)
	before, _ := os.ReadDir(srcBackups)

	for _, bad := range []string{"../../etc/passwd", "../20261030-153045.dump", "x/20261030-153045.dump", "20261030-153045.dump"} {
		if _, err := m.Clone("pg", "copia", bad); err == nil {
			t.Errorf("arquivo %q deveria ser recusado", bad)
		}
	}
	for _, name := range []string{"pg", "../x", "a;b", ""} {
		if _, err := m.Clone("pg", name, ""); err == nil {
			t.Errorf("nome %q deveria ser recusado", name)
		}
	}
	if len(m.Store.ListDatabases()) != 1 {
		t.Fatal("as recusas não podem criar banco")
	}

	nd, err := m.Clone("pg", "copia", "")
	if err != nil || nd.Node != "srv2" || nd.Kind != "postgres" {
		t.Fatalf("clonar: %+v %v", nd, err)
	}
	// A fresh backup holds every database as a psql script: the restore runs it through psql, which
	// creates the missing databases and connects to each one.
	waitFor(t, "restauração", func() bool { return strings.Contains(readLog(logf), `\connect "app"`) && m.Busy("copia") == "" })
	if got := m.Backups("copia"); len(got) != 1 || !strings.HasSuffix(got[0].File, ".sql.gz") {
		t.Errorf("o banco novo recebe o arquivo: %v", got)
	}
	after, _ := os.ReadDir(srcBackups)
	if len(after) != len(before) {
		t.Errorf("a origem não pode ganhar nem perder backups: %d -> %d", len(before), len(after))
	}
	if !strings.Contains(readLog(logf), "-d postgres") || !strings.Contains(readLog(logf), "ON_ERROR_STOP=1") {
		t.Errorf("restore no banco novo:\n%s", readLog(logf))
	}

	// from an existing backup of the source, made before backups took every database (pg_restore)
	file := "20261030-153045.dump"
	_ = os.WriteFile(filepath.Join(srcBackups, file), []byte("PGDUMP"), 0o600)
	n := strings.Count(readLog(logf), "RESTORE")
	if _, err := m.Clone("pg", "copia2", file); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "segunda restauração", func() bool { return strings.Count(readLog(logf), "RESTORE") > n })
	if _, ok := m.BackupPath("copia2", file); !ok {
		t.Error("o arquivo escolhido deve estar no banco novo")
	}
	if _, ok := m.BackupPath("pg", file); !ok {
		t.Error("o backup da origem tem de continuar lá")
	}
	_ = time.Now
}
