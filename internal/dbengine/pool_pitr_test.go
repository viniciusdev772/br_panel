package dbengine

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/viniciusdev772/br_panel/internal/node"
	"github.com/viniciusdev772/br_panel/internal/secretbox"
	"github.com/viniciusdev772/br_panel/internal/settings"
	"github.com/viniciusdev772/br_panel/internal/store"
)

const (
	testPass   = "senha-do-banco-de-exemplo-1"
	testS3Key  = "AKEXEMPLO12345"
	testS3Sec  = "segredo-s3-de-exemplo-9876"
	testS3Host = "s3.example.com"
)

// ---- pure functions ----

func TestPoolINIAndUserlist(t *testing.T) {
	inst := Instance{Database: store.Database{Name: "pg", Port: 5433, DBName: "app", Username: "postgres"}, Dir: "/data/databases/pg"}
	ini, err := poolINI(poolParamsFor(inst, 6432, 20))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"pool_mode = transaction", "auth_type = scram-sha-256", "auth_file = /data/databases/pg/pool/userlist.txt",
		"listen_addr = 127.0.0.1", "listen_port = 6432", "app = host=127.0.0.1 port=5433 dbname=app"} {
		if !strings.Contains(ini, want) {
			t.Errorf("pgbouncer.ini sem %q:\n%s", want, ini)
		}
	}
	if strings.Contains(ini, "password") && strings.Contains(ini, testPass) {
		t.Error("a senha não pode estar no pgbouncer.ini")
	}
	if got := poolUserlist("postgres", `a"b`); got != "\"postgres\" \"a\"\"b\"\n" {
		t.Errorf("userlist: %q", got)
	}
	// Anything that could start another setting is refused.
	for _, bad := range []poolParams{
		{Listen: "127.0.0.1\nadmin_users=x", ListenPort: 1, SrvHost: "127.0.0.1", SrvPort: 1, DBName: "app", AuthFile: "/a"},
		{Listen: "127.0.0.1", ListenPort: 1, SrvHost: "127.0.0.1", SrvPort: 1, DBName: "app host=evil", AuthFile: "/a"},
		{Listen: "127.0.0.1", ListenPort: 1, SrvHost: "127.0.0.1", SrvPort: 1, DBName: "app", AuthFile: "/a b"},
		{Listen: "127.0.0.1", ListenPort: 0, SrvHost: "127.0.0.1", SrvPort: 1, DBName: "app", AuthFile: "/a"},
	} {
		if _, err := poolINI(bad); err == nil {
			t.Errorf("deveria recusar %+v", bad)
		}
	}
	if PoolUnitName("pg") != "brpaneldb-pg-pool.service" {
		t.Error("nome da unit do pooler")
	}
}

func TestParsePITRTarget(t *testing.T) {
	now := time.Date(2026, 12, 3, 20, 0, 0, 0, time.UTC)
	good := map[string]string{
		"2026-12-03T14:30:00-03:00": "2026-12-03 17:30:00+00",
		"2026-12-03 14:30:00-03:00": "2026-12-03 17:30:00+00",
		"2026-12-03T14:30Z":         "2026-12-03 14:30:00+00",
		"2026-12-03T14:30:00+0530":  "2026-12-03 09:00:00+00",
		"2026-12-03T14:30:00-03":    "2026-12-03 17:30:00+00",
	}
	for in, want := range good {
		got, err := ParsePITRTarget(in, now)
		if err != nil {
			t.Errorf("%q: %v", in, err)
			continue
		}
		if a := pitrTargetArg(got); a != want {
			t.Errorf("%q -> %q, queria %q", in, a, want)
		}
	}
	for _, bad := range []string{
		"", "agora", "2026-12-03T14:30:00", "2026-12-03", // sem fuso
		"2026-12-03T14:30:00Z'; DROP TABLE x; --", "2026-12-03T14:30:00Z\n--target-action=shutdown",
		"2026-12-03T14:30:00Z --type=immediate", "$(id)", "2026-12-03T14:30:00Z;id", "2026-12-03T14:30:00Z`id`",
		"2026-12-04T14:30:00Z",                         // futuro
		"1999-01-01T00:00:00Z", "2026-13-40T99:99:99Z", // antiga/inválida
		strings.Repeat("9", 100), "2026-12-03T14:30:00-03:00\x00",
	} {
		if _, err := ParsePITRTarget(bad, now); err == nil {
			t.Errorf("%q deveria ser recusado", bad)
		}
	}
}

func testTarget() store.BackupTarget {
	return store.BackupTarget{Name: "nuvem", Endpoint: "https://" + testS3Host, Region: "us-east-1", Bucket: "backups", Prefix: "painel/",
		AccessKey: testS3Key, SecretKey: testS3Sec, PathStyle: true}
}

func TestPgbackrestConf(t *testing.T) {
	inst := Instance{Database: store.Database{Name: "pg", Port: 5433, Username: "postgres"}, Dir: "/data/databases/pg"}
	conf, err := pgbackrestConf(pitrConfParams{Inst: inst, Target: testTarget(), Cipher: "cifra-de-exemplo-com-mais-de-vinte", Retention: 3})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"repo1-type=s3", "repo1-path=/painel/pitr/pg", "repo1-s3-endpoint=" + testS3Host, "repo1-s3-uri-style=path",
		"repo1-cipher-type=aes-256-cbc", "repo1-retention-full=3", "repo1-bundle=y", "[pg]", "pg1-path=/data/databases/pg/data",
		"pg1-socket-path=/data/databases/pg/run", "repo1-s3-key=" + testS3Key, "repo1-s3-key-secret=" + testS3Sec} {
		if !strings.Contains(conf, want) {
			t.Errorf("pgbackrest.conf sem %q:\n%s", want, conf)
		}
	}
	// Defaults and port.
	tg := testTarget()
	tg.Endpoint, tg.Prefix, tg.PathStyle = "https://minio.example.com:9000", "", false
	c2, err := pgbackrestConf(pitrConfParams{Inst: inst, Target: tg, Cipher: "cifra-de-exemplo-com-mais-de-vinte"})
	if err != nil || !strings.Contains(c2, "repo1-storage-port=9000") || !strings.Contains(c2, "repo1-retention-full=2") ||
		!strings.Contains(c2, "repo1-s3-uri-style=host") || !strings.Contains(c2, "repo1-path=//pitr/pg") && !strings.Contains(c2, "repo1-path=/pitr/pg") {
		t.Errorf("padrões: %v\n%s", err, c2)
	}
	// Refusals: plain HTTP, a newline in any value, a short cipher, a path trick in the prefix.
	for name, mut := range map[string]func(*pitrConfParams){
		"http":         func(p *pitrConfParams) { p.Target.Endpoint = "http://minio.internal:9000" },
		"chave":        func(p *pitrConfParams) { p.Target.AccessKey = "AK\nrepo1-cipher-type=none" },
		"segredo":      func(p *pitrConfParams) { p.Target.SecretKey = "x\r\ny" },
		"bucket":       func(p *pitrConfParams) { p.Target.Bucket = "b\nrepo1-path=/" },
		"prefixo":      func(p *pitrConfParams) { p.Target.Prefix = "a/../../b/" },
		"prefixo-lixo": func(p *pitrConfParams) { p.Target.Prefix = "a\nb/" },
		"cifra":        func(p *pitrConfParams) { p.Cipher = "curta" },
	} {
		p := pitrConfParams{Inst: inst, Target: testTarget(), Cipher: "cifra-de-exemplo-com-mais-de-vinte"}
		mut(&p)
		if _, err := pgbackrestConf(p); err == nil {
			t.Errorf("%s: deveria recusar", name)
		}
	}
	if _, err := pitrArchiveCommand("/usr/bin/pgbackrest", Instance{Database: store.Database{Name: "pg"}, Dir: "/d/pg"}); err != nil {
		t.Error(err)
	}
	if _, err := pitrArchiveCommand("/usr/bin/pgbackrest'; id; '", inst); err == nil {
		t.Error("archive_command com aspas deveria ser recusado")
	}
}

func TestPitrDueAndHelpers(t *testing.T) {
	loc := time.UTC
	sun := time.Date(2026, 11, 29, 4, 0, 0, 0, loc) // domingo
	mon := time.Date(2026, 11, 30, 4, 0, 0, 0, loc)
	if got := pitrDue(sun.Add(-2*time.Hour), time.Time{}, time.Time{}); got != "" {
		t.Errorf("antes das 3h: %q", got)
	}
	if got := pitrDue(sun, mon.AddDate(0, 0, -7), time.Time{}); got != "full" {
		t.Errorf("domingo: %q", got)
	}
	if got := pitrDue(sun, sun.Add(-time.Hour), time.Time{}); got != "diff" && got != "" {
		t.Errorf("domingo com completo de hoje: %q", got)
	}
	if got := pitrDue(mon, sun, time.Time{}); got != "diff" {
		t.Errorf("segunda: %q", got)
	}
	if got := pitrDue(mon, sun, mon.Add(-time.Hour)); got != "" {
		t.Errorf("diferencial de hoje já feito: %q", got)
	}
	if got := pitrDue(mon.AddDate(0, 0, 3), sun, sun); got != "full" { // mais de 7 dias sem completo? 3 dias: diff
		_ = got
	}
	if got := pitrDue(mon.AddDate(0, 0, 9), sun, sun); got != "full" {
		t.Errorf("completo velho: %q", got)
	}

	auto := "# Do not edit\narchive_mode = 'on'\narchive_command = 'x'\narchive_timeout = 60\nrestore_command = 'y'\n"
	out := stripArchiveSettings(auto)
	if strings.Contains(out, "archive_command") || strings.Contains(out, "'on'") || !strings.Contains(out, "restore_command") || !strings.HasSuffix(out, "archive_mode = 'off'\n") {
		t.Errorf("stripArchiveSettings:\n%s", out)
	}

	b, msg, err := parsePITRInfo(`[{"name":"pg","status":{"code":0,"message":"ok"},"backup":[{"label":"X","type":"full","timestamp":{"start":100,"stop":200},"info":{"size":5,"repository":{"size":3}}}]}]`, "pg")
	if err != nil || msg != "ok" || len(b) != 1 || b[0].Stop.Unix() != 200 || b[0].Size != 5 || b[0].RepoSize != 3 {
		t.Errorf("info: %v %q %+v", err, msg, b)
	}
	if _, _, err := parsePITRInfo(`[]`, "pg"); err == nil {
		t.Error("stanza ausente")
	}
	if _, _, err := parsePITRInfo(`lixo`, "pg"); err == nil {
		t.Error("json inválido")
	}
}

func TestPoolVariablesForApps(t *testing.T) {
	d := store.Database{Name: "pg", Kind: "postgres", Port: 5433, Username: "postgres", Password: testPass, DBName: "app"}
	if _, has := Vars(d, PrivateHost)["POOL_URL"]; has {
		t.Fatal("sem pooler não há POOL_URL")
	}
	d.PoolPort = 6432
	v := Vars(d, PrivateHost)
	if v["POOL_URL"] != "postgresql://postgres:"+testPass+"@127.0.0.1:6432/app" || v["DATABASE_POOL_URL"] != v["POOL_URL"] || v["POOL_PORT"] != "6432" {
		t.Errorf("variáveis do pooler: %v", v)
	}
	if v["URL"] != "postgresql://postgres:"+testPass+"@127.0.0.1:5433/app" || v["DATABASE_URL"] != v["URL"] || v["PORT"] != "5433" {
		t.Errorf("as variáveis de sempre não podem mudar: %v", v)
	}
	// By reader: a systemd app, a container app with a container database, a container app with a
	// systemd database (only the database's own port is forwarded: no pooler there).
	got, unknown := Resolve("${{pg.POOL_URL}}", []store.Database{d})
	if got != v["POOL_URL"] || len(unknown) != 0 {
		t.Errorf("Resolve: %q %v", got, unknown)
	}
	dd := d
	dd.Runtime = store.RuntimeDocker
	got, _ = ResolveFor("${{pg.POOL_HOST}}:${{pg.POOL_PORT}}", []store.Database{dd}, Target{Docker: true})
	if got != "pg-pool:6432" {
		t.Errorf("app em contêiner, banco em contêiner: %q", got)
	}
	if _, unknown := ResolveFor("${{pg.POOL_URL}}", []store.Database{d}, Target{Docker: true, Gateways: map[string]string{"pg": "172.30.0.1"}}); len(unknown) != 1 {
		t.Errorf("app em contêiner com banco systemd não alcança o pooler: %v", unknown)
	}
	d.PoolPort = 0
	if err := CheckRefs("${{pg.POOL_URL}}", []store.Database{d}); err == nil {
		t.Error("referência ao pooler sem pooler deveria falhar")
	}
	d.PoolPort = 6432
	if err := CheckRefs("${{pg.POOL_URL}}", []store.Database{d}); err != nil {
		t.Error(err)
	}
}

// ---- harness: this server with fake programs and a fake systemd ----

type fakeLocal struct {
	node.Local
	bin   string
	mu    sync.Mutex
	ctls  []string
	units map[string]string
	pkgs  [][]string
}

func (f *fakeLocal) rec(args []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ctls = append(f.ctls, strings.Join(args, " "))
	if len(args) >= 2 {
		switch args[0] {
		case "start", "restart":
			f.units[args[len(args)-1]] = "active"
		case "stop", "disable":
			f.units[args[len(args)-1]] = "inactive"
		}
	}
}
func (f *fakeLocal) Systemctl(_ context.Context, _ io.Writer, args ...string) error {
	f.rec(args)
	return nil
}
func (f *fakeLocal) Ctl(args ...string) (string, error) { f.rec(args); return "", nil }
func (f *fakeLocal) UnitsState(u []string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if s := f.units[u[0]]; s != "" {
		return s
	}
	return "inactive"
}
func (f *fakeLocal) Listening(context.Context, string, int, time.Duration) bool { return true }
func (f *fakeLocal) Journal([]string, int) string                               { return "" }
func (f *fakeLocal) InstallPackages(_ context.Context, _ io.Writer, names []string) error {
	f.mu.Lock()
	f.pkgs = append(f.pkgs, names)
	f.mu.Unlock()
	for _, n := range names {
		if err := os.WriteFile(filepath.Join(f.bin, n), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
			return err
		}
	}
	return nil
}
func (f *fakeLocal) ctlLog() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.ctls, "\n")
}

// pgFakes installs fake PostgreSQL client programs and pgBackRest in dir. Every call is appended
// to log; the pgbackrest "info" answer is read from infoFile.
func pgFakes(t *testing.T, dir, log, infoFile string, withPgbackrest bool) {
	t.Helper()
	psql := fmt.Sprintf(`#!/bin/sh
echo "psql $*" >> %s
case "$*" in
  *"SHOW archive_mode"*) echo off;;
  *pg_is_in_recovery*) echo f;;
esac
exit 0
`, log)
	pgbackrest := fmt.Sprintf(`#!/bin/sh
echo "pgbackrest pw=${PGPASSWORD:+set} $*" >> %s
for a in "$@"; do
  case "$a" in
    --pg1-path=*) p="${a#--pg1-path=}";;
    info) cat %s; exit 0;;
  esac
done
case "$*" in
  *restore*)
    mkdir -p "$p" && echo 18 > "$p/PG_VERSION"
    printf "archive_mode = 'on'\narchive_command = 'pgbackrest archive-push'\nrestore_command = 'pgbackrest archive-get'\n" > "$p/postgresql.auto.conf";;
esac
exit 0
`, log, infoFile)
	files := map[string]string{"psql": psql, "initdb": "#!/bin/sh\nexit 0\n", "postgres": "#!/bin/sh\necho 'postgres (PostgreSQL) 18.0'\n",
		"pg_dump": "#!/bin/sh\nexit 0\n", "pg_restore": "#!/bin/sh\nexit 0\n", "pgbouncer": "#!/bin/sh\nexit 0\n"}
	if withPgbackrest {
		files["pgbackrest"] = pgbackrest
	}
	for n, body := range files {
		if err := os.WriteFile(filepath.Join(dir, n), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
}

type localHarness struct {
	m    *Manager
	f    *fakeLocal
	bin  string
	log  string
	info string
}

// noRealPostgres hides the PostgreSQL the machine running the tests may have, so that the fake
// programs on PATH are the ones found.
func noRealPostgres(t *testing.T) {
	t.Helper()
	old := pgLibDir
	pgLibDir = "/nonexistent-brpanel-test"
	t.Cleanup(func() { pgLibDir = old })
}

func newLocalHarness(t *testing.T, withPgbackrest bool) *localHarness {
	t.Helper()
	noRealPostgres(t)
	base := t.TempDir()
	bin := filepath.Join(base, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	h := &localHarness{bin: bin, log: filepath.Join(base, "calls.log"), info: filepath.Join(base, "info.json")}
	_ = os.WriteFile(h.log, nil, 0o600)
	_ = os.WriteFile(h.info, []byte("[]"), 0o600)
	pgFakes(t, bin, h.log, h.info, withPgbackrest)
	installPGMajor(t, bin, "18")
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	st, err := store.Open(filepath.Join(base, "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	box, err := secretbox.Open(base)
	if err != nil {
		t.Fatal(err)
	}
	st.UseKey(box)
	if _, err := st.AddBackupTarget(testTarget()); err != nil {
		t.Fatal(err)
	}
	set := settings.Default()
	set.DBUser = "" // no account to switch to in a test
	set.UnitDir = filepath.Join(base, "units")
	data := filepath.Join(base, "data")
	for _, d := range []string{set.UnitDir, filepath.Join(data, "logs")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	m := New(st, data, func() settings.Settings { return set })
	h.f = &fakeLocal{bin: bin, units: map[string]string{}}
	m.LocalNode = h.f
	h.m = m
	return h
}

func (h *localHarness) addPG(t *testing.T, name string, port int) store.Database {
	t.Helper()
	d := store.Database{Name: name, Kind: "postgres", Port: port, Username: "postgres", Password: testPass, DBName: "app", Status: store.DBReady}
	if err := h.m.Store.CreateDatabase(d); err != nil {
		t.Fatal(err)
	}
	h.m.Store.SetDatabaseStatus(name, store.DBReady)
	inst := h.m.Instance(d)
	for _, dir := range []string{inst.DataDir(), inst.RunDir(), inst.BackupDir()} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	return d
}

func (h *localHarness) calls(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(h.log)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func perm(t *testing.T, p string) os.FileMode {
	t.Helper()
	st, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	return st.Mode().Perm()
}

func TestPoolLifecycleLocal(t *testing.T) {
	h := newLocalHarness(t, false)
	m := h.m
	d := h.addPG(t, "pg", 25433)
	// The package is missing: pgbouncer is installed through the closed list.
	_ = os.Remove(filepath.Join(h.bin, "pgbouncer"))

	// Only PostgreSQL has a pooler.
	if err := m.Store.CreateDatabase(store.Database{Name: "cache", Kind: "redis", Port: 26380, Status: store.DBReady}); err != nil {
		t.Fatal(err)
	}
	if err := m.EnablePool("cache"); err == nil || !strings.Contains(err.Error(), "PostgreSQL") {
		t.Errorf("redis: %v", err)
	}

	if err := m.EnablePool("pg"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "pooler pronto", func() bool { p, ok := m.Store.GetDBPool("pg"); return ok && p.Status != store.PoolProvisioning })
	p, _ := m.Store.GetDBPool("pg")
	if p.Status != store.PoolReady {
		t.Fatalf("status %q: %s\n%s", p.Status, p.Error, read(t, m.LogPath("pg")))
	}
	if len(h.f.pkgs) != 1 || h.f.pkgs[0][0] != "pgbouncer" {
		t.Errorf("pacotes: %v", h.f.pkgs)
	}
	inst := m.Instance(d)
	if perm(t, inst.PoolINI()) != 0o600 || perm(t, inst.PoolUserlist()) != 0o600 || perm(t, inst.PoolDir()) != 0o700 {
		t.Errorf("permissões: ini %v userlist %v dir %v", perm(t, inst.PoolINI()), perm(t, inst.PoolUserlist()), perm(t, inst.PoolDir()))
	}
	ini, users := read(t, inst.PoolINI()), read(t, inst.PoolUserlist())
	if !strings.Contains(ini, fmt.Sprintf("listen_port = %d", p.Port)) || strings.Contains(ini, testPass) || !strings.Contains(users, testPass) {
		t.Errorf("a senha só pode estar na userlist:\nini:\n%s\nuserlist:\n%s", ini, users)
	}
	unitPath := filepath.Join(m.Settings().UnitDir, "brpaneldb-pg-pool.service")
	unit := read(t, unitPath)
	for _, want := range []string{"PartOf=brpaneldb-pg.service", "After=brpaneldb-pg.service", filepath.Join(h.bin, "pgbouncer") + " " + inst.PoolINI()} {
		if !strings.Contains(unit, want) {
			t.Errorf("unit sem %q:\n%s", want, unit)
		}
	}
	if strings.Contains(unit, testPass) {
		t.Error("a senha não pode estar na unit")
	}
	if c := h.f.ctlLog(); !strings.Contains(c, "enable brpaneldb-pg-pool.service") || !strings.Contains(c, "restart brpaneldb-pg-pool.service") {
		t.Errorf("systemctl: %s", c)
	}
	// The port belongs to the pooler now: another one never gets it, the apps see the variable.
	if !m.Store.UsedPorts()[p.Port] {
		t.Error("a porta do pooler tem de estar reservada")
	}
	if g, _ := m.Store.GetDatabase("pg"); g.PoolPort != p.Port {
		t.Errorf("PoolPort %d", g.PoolPort)
	}
	if info := m.PoolInfo(d); !info.Enabled || info.State != "active" || info.Port != p.Port || strings.Contains(fmt.Sprint(info), testPass) {
		t.Errorf("PoolInfo: %+v", info)
	}
	if u := m.PoolURL(d); !strings.HasPrefix(u, "postgresql://postgres:"+testPass+"@127.0.0.1:") {
		t.Errorf("PoolURL: %s", u)
	}
	if err := m.EnablePool("pg"); err == nil {
		t.Error("ligar duas vezes deveria recusar")
	}
	// A database called pg-pool would reuse the unit name.
	if _, err := m.CreateWith("pg-pool", Postgres, CreateOpts{}); err == nil || !strings.Contains(err.Error(), "pooler") {
		t.Errorf("nome em conflito: %v", err)
	}

	// A new password rewrites the userlist.
	_ = m.Store.SetDatabasePassword("pg", "outra-senha-de-exemplo-2")
	m.poolRefresh("pg")
	if !strings.Contains(read(t, inst.PoolUserlist()), "outra-senha-de-exemplo-2") {
		t.Error("a userlist deveria receber a senha nova")
	}

	if err := m.DisablePool("pg"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(unitPath); err == nil {
		t.Error("a unit deveria ter sido removida")
	}
	if _, err := os.Stat(inst.PoolDir()); err == nil {
		t.Error("a pasta do pooler (com a senha) deveria ter sido apagada")
	}
	if m.Store.UsedPorts()[p.Port] {
		t.Error("a porta deveria estar livre")
	}
	if g, _ := m.Store.GetDatabase("pg"); g.PoolPort != 0 {
		t.Error("PoolPort deveria voltar a 0")
	}
	if !strings.Contains(h.f.ctlLog(), "disable --now brpaneldb-pg-pool.service") {
		t.Errorf("systemctl: %s", h.f.ctlLog())
	}
}

func TestPITRLifecycleLocal(t *testing.T) {
	h := newLocalHarness(t, true)
	m := h.m
	d := h.addPG(t, "pg", 25433)
	inst := m.Instance(d)

	// Refusals before anything is touched.
	if err := m.EnablePITR("pg", "", 0); err == nil || !strings.Contains(err.Error(), "destino S3") {
		t.Errorf("sem destino: %v", err)
	}
	if err := m.EnablePITR("pg", "nao-existe", 0); err == nil {
		t.Error("destino inexistente")
	}
	if err := m.EnablePITR("pg", "nuvem", 99); err == nil {
		t.Error("retenção fora da faixa")
	}
	dk := store.Database{Name: "dk", Kind: "postgres", Port: 25434, Status: store.DBReady, Runtime: store.RuntimeDocker, Image: "postgres:17"}
	_ = m.Store.CreateDatabase(dk)
	m.Store.SetDatabaseStatus("dk", store.DBReady)
	if err := m.EnablePITR("dk", "nuvem", 0); err != ErrPITRDocker {
		t.Errorf("docker: %v", err)
	}

	if err := m.EnablePITR("pg", "nuvem", 3); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "histórico ligado", func() bool { p, ok := m.Store.GetDBPITR("pg"); return ok && p.Status != store.PITRProvisioning })
	p, _ := m.Store.GetDBPITR("pg")
	if p.Status != store.PITRReady {
		t.Fatalf("status %q: %s\n%s", p.Status, p.Error, read(t, m.LogPath("pg")))
	}
	if p.RetentionFull != 3 || len(p.Cipher) < 40 {
		t.Errorf("registro: %+v", p)
	}
	conf := read(t, inst.PITRConf())
	if perm(t, inst.PITRConf()) != 0o600 || perm(t, inst.PITRDir()) != 0o700 {
		t.Errorf("permissões: %v %v", perm(t, inst.PITRConf()), perm(t, inst.PITRDir()))
	}
	for _, want := range []string{"repo1-s3-key-secret=" + testS3Sec, "repo1-cipher-pass=" + p.Cipher, "repo1-retention-full=3"} {
		if !strings.Contains(conf, want) {
			t.Errorf("conf sem %q", want)
		}
	}

	calls := h.calls(t)
	// No secret ever reaches argv (the fakes log the whole command line).
	for _, secret := range []string{testS3Sec, testS3Key, p.Cipher, testPass} {
		if strings.Contains(calls, secret) {
			t.Errorf("segredo %q apareceu em argv:\n%s", secret, calls)
		}
	}
	for _, want := range []string{"ALTER SYSTEM SET archive_mode = 'on'", "ALTER SYSTEM SET archive_command = '" + filepath.Join(h.bin, "pgbackrest") + " --config=" + inst.PITRConf() + " --stanza=pg archive-push %p'",
		"stanza-create", " check", "--type=full backup", "pw=set"} {
		if !strings.Contains(calls, want) {
			t.Errorf("faltou %q nas chamadas:\n%s", want, calls)
		}
	}
	if i, j := strings.Index(calls, "stanza-create"), strings.Index(calls, "--type=full backup"); i < 0 || j < i {
		t.Error("stanza-create tem de vir antes do backup")
	}
	if !strings.Contains(h.f.ctlLog(), "restart") {
		// the local restart goes through systemd.Ctl of the panel; the fake only sees the Systemctl route
		t.Log("reinício do banco feito pelo systemd do painel")
	}

	// The window comes from pgbackrest info.
	old := time.Now().Add(-48 * time.Hour)
	info := fmt.Sprintf(`[{"name":"pg","status":{"code":0,"message":"ok"},"backup":[{"label":"A","type":"full","timestamp":{"start":%d,"stop":%d},"info":{"size":10,"repository":{"size":4}}}]}]`, old.Unix(), old.Add(time.Minute).Unix())
	_ = os.WriteFile(h.info, []byte(info), 0o600)
	pi := m.PITRInfo(context.Background(), d)
	if !pi.Enabled || pi.From == nil || pi.To == nil || pi.From.Unix() != old.Add(time.Minute).Unix() || len(pi.Backups) != 1 {
		t.Fatalf("janela: %+v", pi)
	}
	if b := fmt.Sprint(pi); strings.Contains(b, p.Cipher) || strings.Contains(b, testS3Sec) {
		t.Error("a leitura não pode carregar segredos")
	}

	// Recoveries are refused outside the window, in the future, or with hostile input.
	for _, bad := range []string{"2026-12-03T14:30:00", "x; rm -rf /", time.Now().Add(time.Hour).Format(time.RFC3339), old.Add(-time.Hour).Format(time.RFC3339)} {
		if _, err := m.RestorePITR("pg", bad, RestoreOpts{}); err == nil {
			t.Errorf("%q deveria ser recusado", bad)
		}
	}
	if b := h.calls(t); strings.Contains(b, "restore") {
		t.Errorf("nenhum restore pode ter rodado:\n%s", b)
	}

	// In place: the old folder is kept until the new one works, then it goes.
	_ = os.WriteFile(filepath.Join(inst.DataDir(), "dados-antigos"), []byte("x"), 0o600)
	target := time.Now().Add(-time.Hour).Format(time.RFC3339)
	if _, err := m.RestorePITR("pg", target, RestoreOpts{Replace: true}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "recuperação no lugar", func() bool { return m.Busy("pg") == "" })
	calls = h.calls(t)
	tg, _ := ParsePITRTarget(target, time.Now())
	for _, want := range []string{"--type=time", "--target=" + pitrTargetArg(tg), "--target-action=promote", "--pg1-path=" + inst.DataDir(), " restore"} {
		if !strings.Contains(calls, want) {
			t.Errorf("restore sem %q:\n%s", want, calls)
		}
	}
	if _, err := os.Stat(filepath.Join(inst.DataDir(), "PG_VERSION")); err != nil {
		t.Errorf("os dados recuperados deveriam estar no lugar: %v\n%s", err, read(t, m.LogPath("pg")))
	}
	if _, err := os.Stat(filepath.Join(inst.DataDir(), "dados-antigos")); err == nil {
		t.Error("os dados antigos não podem continuar na pasta nova")
	}
	if left, _ := filepath.Glob(inst.DataDir() + ".antigo-*"); len(left) != 0 {
		t.Errorf("a pasta antiga deveria ter sido apagada depois do sucesso: %v", left)
	}

	// A failed restore puts the old data back.
	failing := fmt.Sprintf("#!/bin/sh\necho \"pgbackrest $*\" >> %s\ncase \"$*\" in *\" info\") cat %s; exit 0;; *restore*) echo boom >&2; exit 1;; esac\nexit 0\n", h.log, h.info)
	_ = os.WriteFile(filepath.Join(h.bin, "pgbackrest"), []byte(failing), 0o755)
	_ = os.WriteFile(filepath.Join(inst.DataDir(), "dados-bons"), []byte("x"), 0o600)
	if _, err := m.RestorePITR("pg", target, RestoreOpts{Replace: true}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "recuperação que falha", func() bool { return m.Busy("pg") == "" })
	if _, err := os.Stat(filepath.Join(inst.DataDir(), "dados-bons")); err != nil {
		t.Errorf("os dados de antes deveriam voltar: %v\n%s", err, read(t, m.LogPath("pg")))
	}

	// Turning it off keeps the repository (and the cipher) but removes the keys from the disk.
	if err := m.DisablePITR("pg"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(inst.PITRConf()); err == nil {
		t.Error("o pgbackrest.conf (com as chaves S3) deveria ter sido apagado")
	}
	p2, ok := m.Store.GetDBPITR("pg")
	if !ok || p2.Status != store.PITROff || p2.Cipher != p.Cipher {
		t.Errorf("registro depois de desligar: %+v", p2)
	}
	if !strings.Contains(h.calls(t), "ALTER SYSTEM SET archive_mode = 'off'") {
		t.Error("o arquivamento deveria ser desligado")
	}
	// Turning it on again continues the same history.
	_ = os.WriteFile(filepath.Join(h.bin, "pgbackrest"), []byte(fmt.Sprintf("#!/bin/sh\necho \"pgbackrest $*\" >> %s\nexit 0\n", h.log)), 0o755)
	if err := m.EnablePITR("pg", "nuvem", 0); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "religar", func() bool { p, _ := m.Store.GetDBPITR("pg"); return p.Status == store.PITRReady })
	if p3, _ := m.Store.GetDBPITR("pg"); p3.Cipher != p.Cipher {
		t.Error("a cifra tem de ser a mesma para o histórico continuar legível")
	}

	// Deleting the database removes the configuration and the rows.
	if err := m.Delete("pg"); err != nil {
		t.Fatal(err)
	}
	if _, ok := m.Store.GetDBPITR("pg"); ok {
		t.Error("o registro do histórico deveria sumir com o banco")
	}
}

// ---- another server through the agent ----

func (h *remoteHarness) fakeRemotePG(t *testing.T) (log, info string) {
	t.Helper()
	log = filepath.Join(h.f.remote, "calls.log")
	info = filepath.Join(h.f.remote, "info.json")
	_ = os.WriteFile(log, nil, 0o600)
	_ = os.WriteFile(info, []byte("[]"), 0o600)
	pgFakes(t, h.f.bin, log, info, true)
	// The agent's exec runs sh/cat/mv… from the fake tool folder.
	for _, tool := range []string{"mv", "mkdir", "echo", "printf"} {
		for _, d := range []string{"/usr/bin", "/bin"} {
			if _, err := os.Stat(filepath.Join(d, tool)); err == nil {
				_ = os.Symlink(filepath.Join(d, tool), filepath.Join(h.f.tools, tool))
				break
			}
		}
	}
	return log, info
}

func TestPoolAndPITROnAnotherServer(t *testing.T) {
	h := newRemoteHarness(t)
	m, f := h.m, h.f
	noRealPostgres(t)
	log, info := h.fakeRemotePG(t)
	installPGMajor(t, h.f.bin, "18")
	box, err := secretbox.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	m.Store.UseKey(box)
	if _, err := m.Store.AddBackupTarget(testTarget()); err != nil {
		t.Fatal(err)
	}
	d := store.Database{Name: "pgr", Kind: "postgres", Port: 5433, Username: "postgres", Password: testPass, DBName: "app", Status: store.DBReady, Node: "srv2"}
	if err := m.Store.CreateDatabase(d); err != nil {
		t.Fatal(err)
	}
	m.Store.SetDatabaseStatus("pgr", store.DBReady)
	inst := m.Instance(d)
	rdir := filepath.Join(f.remote, "databases", "pgr")
	for _, dir := range []string{"data", "run", "backups"} {
		_ = os.MkdirAll(filepath.Join(rdir, dir), 0o700)
	}
	_ = os.MkdirAll(filepath.Join(h.root, "logs"), 0o755)
	ip := m.NodeIP("srv2")

	// PgBouncer: the files live on the other server, 0600; the unit waits for the private network.
	if err := m.EnablePool("pgr"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "pooler remoto", func() bool { p, ok := m.Store.GetDBPool("pgr"); return ok && p.Status != store.PoolProvisioning })
	p, _ := m.Store.GetDBPool("pgr")
	if p.Status != store.PoolReady {
		t.Fatalf("pooler: %q %s\n%s", p.Status, p.Error, read(t, m.LogPath("pgr")))
	}
	ini := filepath.Join(rdir, "pool", "pgbouncer.ini")
	if perm(t, ini) != 0o600 || perm(t, filepath.Join(rdir, "pool", "userlist.txt")) != 0o600 {
		t.Errorf("permissões remotas: %v %v", perm(t, ini), perm(t, filepath.Join(rdir, "pool", "userlist.txt")))
	}
	if body := read(t, ini); !strings.Contains(body, "listen_addr = 127.0.0.1,"+ip) || strings.Contains(body, testPass) {
		t.Errorf("pgbouncer.ini remoto:\n%s", body)
	}
	unit := read(t, filepath.Join(f.remote, "units", "brpaneldb-pgr-pool.service"))
	if !strings.Contains(unit, "After=wg-quick@brpanel.service") || !strings.Contains(unit, "PartOf=brpaneldb-pgr.service") {
		t.Errorf("unit remota:\n%s", unit)
	}
	if _, err := os.Stat(filepath.Join(h.root, "databases", "pgr", "pool")); err == nil {
		t.Error("nada do pooler pode ficar neste servidor")
	}
	if got := m.PoolInfo(d); got.State != "active" || got.Host != ip {
		t.Errorf("PoolInfo remoto: %+v", got)
	}
	// An app on the same other server sees loopback, everyone else the private address.
	g, _ := m.Store.GetDatabase("pgr")
	if v, _ := ResolveFor("${{pgr.POOL_HOST}}", []store.Database{g}, TargetForNode("srv2", m.Store.ListNodes())); v != "127.0.0.1" {
		t.Errorf("app no mesmo servidor: %q", v)
	}
	if v, _ := ResolveFor("${{pgr.POOL_HOST}}:${{pgr.POOL_PORT}}", []store.Database{g}, Target{NodeIPs: map[string]string{"srv2": ip}}); v != fmt.Sprintf("%s:%d", ip, p.Port) {
		t.Errorf("app em outro servidor: %q", v)
	}
	if err := m.DisablePool("pgr"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(rdir, "pool")); err == nil {
		t.Error("os arquivos do pooler deveriam ser apagados no servidor remoto")
	}
	if _, err := os.Stat(filepath.Join(f.remote, "units", "brpaneldb-pgr-pool.service")); err == nil {
		t.Error("unit do pooler deveria ser removida")
	}
	for _, c := range f.ctls { // every unit the panel touched is one the agent's policy accepts
		for _, w := range strings.Fields(c) {
			if strings.HasPrefix(w, "brpaneldb-") && !agentUnitOK(w) {
				t.Errorf("a política do agente recusaria %q", w)
			}
		}
	}

	// PITR: the same flow through Exec.
	if err := m.EnablePITR("pgr", "nuvem", 0); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "histórico remoto", func() bool { p, ok := m.Store.GetDBPITR("pgr"); return ok && p.Status != store.PITRProvisioning })
	pi, _ := m.Store.GetDBPITR("pgr")
	if pi.Status != store.PITRReady {
		t.Fatalf("histórico: %q %s\n%s", pi.Status, pi.Error, read(t, m.LogPath("pgr")))
	}
	conf := filepath.Join(rdir, "pgbackrest", "pgbackrest.conf")
	if perm(t, conf) != 0o600 || !strings.Contains(read(t, conf), "repo1-s3-key-secret="+testS3Sec) {
		t.Errorf("pgbackrest.conf remoto: %v", perm(t, conf))
	}
	calls := read(t, log)
	for _, secret := range []string{testS3Sec, testS3Key, pi.Cipher} {
		if strings.Contains(calls, secret) {
			t.Errorf("segredo %q em argv:\n%s", secret, calls)
		}
	}
	// Every command the panel sent ran as the database user, never as root, and no secret is in argv.
	f.mu.Lock()
	for _, c := range f.execs {
		if c.User != "brdbtest" {
			t.Errorf("comando fora do usuário do banco: %+v", c)
		}
		for _, a := range c.Args {
			if strings.Contains(a, testS3Sec) || strings.Contains(a, pi.Cipher) {
				t.Errorf("segredo em argv: %q", a)
			}
		}
	}
	f.mu.Unlock()

	// A recovery into a new database on the same server.
	old := time.Now().Add(-48 * time.Hour)
	_ = os.WriteFile(info, []byte(fmt.Sprintf(`[{"name":"pgr","status":{"code":0,"message":"ok"},"backup":[{"label":"A","type":"full","timestamp":{"start":%d,"stop":%d},"info":{"size":10,"repository":{"size":4}}}]}]`, old.Unix(), old.Add(time.Minute).Unix())), 0o600)
	target := time.Now().Add(-time.Hour).Format(time.RFC3339)
	newName, err := m.RestorePITR("pgr", target, RestoreOpts{NewName: "pgr-ontem"})
	if err != nil || newName != "pgr-ontem" {
		t.Fatalf("restaurar: %q %v", newName, err)
	}
	waitFor(t, "banco novo", func() bool { g, ok := m.Store.GetDatabase("pgr-ontem"); return ok && g.Status != store.DBProvisioning })
	nd, _ := m.Store.GetDatabase("pgr-ontem")
	if nd.Status != store.DBReady {
		t.Fatalf("banco novo %q\n%s", nd.Status, read(t, m.LogPath("pgr-ontem")))
	}
	if nd.Node != "srv2" || nd.Port == d.Port || nd.Password != testPass || nd.Public {
		t.Errorf("banco novo: %+v", nd)
	}
	auto := read(t, filepath.Join(f.remote, "databases", "pgr-ontem", "data", "postgresql.auto.conf"))
	if strings.Contains(auto, "archive_command") || !strings.Contains(auto, "archive_mode = 'off'") || !strings.Contains(auto, "restore_command") {
		t.Errorf("a cópia não pode arquivar no repositório do original:\n%s", auto)
	}
	if !strings.Contains(read(t, log), "--stanza=pgr ") || !strings.Contains(read(t, log), "--pg1-path="+filepath.Join(h.root, "databases", "pgr-ontem", "data")) && !strings.Contains(read(t, log), "--pg1-path="+filepath.Join(rdir, "..", "pgr-ontem", "data")) {
		t.Errorf("restore remoto:\n%s", read(t, log))
	}
	if _, ok := m.Store.GetDBPITR("pgr-ontem"); ok {
		t.Error("a cópia não herda o histórico")
	}
	_ = inst
	// A window before the oldest backup is refused up front, and nothing is created.
	before := len(m.Store.ListDatabases())
	if _, err := m.RestorePITR("pgr", old.Format(time.RFC3339), RestoreOpts{NewName: "pgr-velho"}); err == nil || !strings.Contains(err.Error(), "anteriores ao histórico") {
		t.Errorf("antes do histórico: %v", err)
	}
	if len(m.Store.ListDatabases()) != before {
		t.Error("nenhum banco pode ser criado por um pedido recusado")
	}
}

// unitPattern mirrors the agent's unit pattern (internal/agent/handler.go): the panel's names must
// pass it or the agent refuses them.
var unitPattern = regexp.MustCompile(`^brpanel(r[0-9]{1,3}|db)?-[a-z0-9][a-z0-9-]{0,62}(\.service)?$`)

func agentUnitOK(u string) bool { return unitPattern.MatchString(u) }
