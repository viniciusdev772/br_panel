package dbengine

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/viniciusdev772/br_panel/internal/node"
	"github.com/viniciusdev772/br_panel/internal/store"
)

// installedPG is the newest PostgreSQL major installed on this machine, for the tests that need a
// real server.
func installedPG(t *testing.T) string {
	t.Helper()
	m, _ := filepath.Glob(pgLibDir + "/*/bin/initdb")
	sort.Slice(m, func(i, j int) bool { return versionKey(filepath.Dir(m[i])) > versionKey(filepath.Dir(m[j])) })
	if len(m) == 0 {
		return ""
	}
	return filepath.Base(filepath.Dir(filepath.Dir(m[0])))
}

// fakePG points pgLibDir at a folder with fake programs for the given majors; every psql call is
// appended to the returned log file (one line per call, with the arguments).
func fakePG(t *testing.T, majors ...string) (dir, psqlLog string) {
	t.Helper()
	dir = t.TempDir()
	psqlLog = filepath.Join(t.TempDir(), "psql.log")
	for _, v := range majors {
		bin := filepath.Join(dir, v, "bin")
		if err := os.MkdirAll(bin, 0o755); err != nil {
			t.Fatal(err)
		}
		psql := "#!/bin/sh\necho \"$@\" >> '" + psqlLog + "'\ncase \"$*\" in *pg_database*) echo 1;; esac\ncat >/dev/null 2>&1 </dev/null\nexit 0\n"
		for _, n := range []string{"postgres", "initdb", "pg_dump", "pg_restore"} {
			if err := os.WriteFile(filepath.Join(bin, n), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(filepath.Join(bin, "psql"), []byte(psql), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	old := pgLibDir
	pgLibDir = dir
	t.Cleanup(func() { pgLibDir = old })
	return dir, psqlLog
}

func TestNormalizeVersion(t *testing.T) {
	for _, c := range []struct {
		k       Kind
		runtime string
		in      string
		want    string
		bad     bool
	}{
		{Postgres, "systemd", "", "18", false},
		{Postgres, "systemd", "17", "17", false},
		{Postgres, "systemd", "16", "16", false},
		{Postgres, "systemd", " 18 ", "18", false},
		{Postgres, "systemd", "13", "", true}, // out of support: not offered
		{Postgres, "systemd", "17; rm -rf /", "", true},
		{Postgres, "systemd", "../17", "", true},
		{Postgres, "systemd", "17 --privileged", "", true},
		{Postgres, "systemd", "$(id)", "", true},
		{Postgres, "docker", "", "18", false},
		{Postgres, "docker", "16.4", "16.4", false},
		{Postgres, "docker", "17; rm -rf /", "", true},
		{Postgres, "docker", "../17", "", true},
		{Postgres, "docker", "evil/image:1", "", true},
		{Redis, "systemd", "", "", false}, // valkey or redis is decided by what the server offers
		{Redis, "systemd", "valkey", "valkey", false},
		{Redis, "systemd", "redis", "redis", false},
		{Redis, "systemd", "7", "", true},
		{Redis, "systemd", "valkey; id", "", true},
		{Redis, "docker", "", "valkey", false},
		{MySQL, "systemd", "", "", false},
		{MySQL, "systemd", "11.8", "", true},
		{MySQL, "docker", "", "11.8", false},
		{MongoDB, "systemd", "8", "", true},
		{MongoDB, "docker", "", "8", false},
	} {
		got, err := NormalizeVersion(c.k, c.runtime, c.in)
		if (err != nil) != c.bad || got != c.want {
			t.Errorf("NormalizeVersion(%s, %s, %q) = %q, %v", c.k, c.runtime, c.in, got, err)
		}
	}
}

func TestVersionOptionsMarkTheDefault(t *testing.T) {
	now := time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)
	opts := VersionOptions(Postgres, "systemd", now)
	if len(opts) != len(node.PGMajors) || opts[0].Value != "18" || !opts[0].Default {
		t.Fatalf("opções: %+v", opts)
	}
	n := 0
	for _, o := range opts {
		if o.Default {
			n++
		}
		if o.Value == "14" && o.EOLState != "ended" {
			t.Errorf("14 já saiu de suporte: %+v", o)
		}
	}
	if n != 1 {
		t.Errorf("exatamente um padrão, vieram %d", n)
	}
	if r := VersionOptions(Redis, "systemd", now); len(r) != 2 || r[0].Value != VariantValkey || !r[0].Default || r[0].Label != "Redis (Valkey)" {
		t.Errorf("redis: %+v", r)
	}
	if len(VersionOptions(MySQL, "systemd", now)) != 0 || len(VersionOptions(MySQL, "docker", now)) == 0 {
		t.Error("MariaDB só tem escolha em contêiner")
	}
}

// Everything the panel can ask an agent to install must be on the agent's closed list.
func TestCatalogPackagesAreAllowedOnAgents(t *testing.T) {
	for _, v := range node.PGMajors {
		pk := packagesFor(Postgres, v)
		for _, x := range extensionList {
			if x.Package != "" {
				pk = append(pk, "postgresql-"+v+"-"+x.Package)
			}
		}
		for _, p := range pk {
			if err := node.PackagesOK([]string{p}); err != nil {
				t.Errorf("%s: %v", p, err)
			}
		}
	}
	for _, v := range []string{VariantValkey, VariantRedis} {
		if err := node.PackagesOK(packagesFor(Redis, v)); err != nil {
			t.Errorf("redis %s: %v", v, err)
		}
	}
	for _, v := range []string{"1; id", "../", "17 -oAPT"} {
		if node.PackagesOK(packagesFor(Postgres, v)) == nil {
			t.Errorf("%q não pode passar pela lista do agente", v)
		}
	}
}

func TestPostgresArgvPerVersion(t *testing.T) {
	dir, _ := fakePG(t, "16", "17", "18")
	e := pgEngine{}
	for _, v := range []string{"16", "17", "18"} {
		b, err := locateFor(e, localFinder{}, store.Database{Kind: "postgres", Version: v})
		if err != nil {
			t.Fatalf("%s: %v", v, err)
		}
		inst := Instance{Database: store.Database{Name: "pg", Kind: "postgres", Port: 5433, Version: v}, Dir: "/data/databases/pg"}
		start := e.execStart(inst, b)
		want := filepath.Join(dir, v, "bin", "postgres") + " -D /data/databases/pg/data "
		if !strings.HasPrefix(start, want) || strings.Contains(start, "shared_preload_libraries") {
			t.Errorf("%s: %q", v, start)
		}
		if got := b.(pgBins).tool("initdb"); got != filepath.Join(dir, v, "bin", "initdb") {
			t.Errorf("%s: initdb em %s", v, got)
		}
	}
	// A database without a recorded version keeps the old behaviour: the newest installed.
	b, err := locateFor(e, localFinder{}, store.Database{Kind: "postgres"})
	if err != nil || b.(pgBins).dir != filepath.Join(dir, "18", "bin") {
		t.Errorf("legado: %v %v", b, err)
	}
	// A version that is not installed is an error naming the missing programs, never another version.
	if _, err := locateFor(e, localFinder{}, store.Database{Kind: "postgres", Version: "15"}); err == nil || !strings.Contains(err.Error(), "faltam programas") {
		t.Errorf("15: %v", err)
	}
}

func TestPostgresLocateVersionRefusesMaliciousVersions(t *testing.T) {
	fakePG(t, "17")
	for _, v := range []string{"17; rm -rf /", "../17", "17/../17", "1 7", "$(id)", "17\n", "123", ""} {
		if _, err := (pgEngine{}).locateVersion(localFinder{}, v); err == nil {
			t.Errorf("%q deveria ser recusada", v)
		}
	}
}

func TestPreloadLibraryEntersTheCommandLine(t *testing.T) {
	fakePG(t, "17")
	b, _ := (pgEngine{}).locateVersion(localFinder{}, "17")
	inst := Instance{Database: store.Database{Name: "pg", Kind: "postgres", Port: 5433, Extensions: "pg_trgm,pg_stat_statements"}, Dir: "/d"}
	if s := (pgEngine{}).execStart(inst, b); !strings.HasSuffix(s, " -c shared_preload_libraries=pg_stat_statements") {
		t.Errorf("sem preload: %q", s)
	}
	inst.Extensions = "pg_trgm,pgvector"
	if s := (pgEngine{}).execStart(inst, b); strings.Contains(s, "preload") {
		t.Errorf("preload sem precisar: %q", s)
	}
}

func TestUnitCarriesLimitsAndPreload(t *testing.T) {
	m := newTestManager(t)
	fakePG(t, "17")
	b, _ := (pgEngine{}).locateVersion(localFinder{}, "17")
	inst := Instance{Database: store.Database{Name: "pg", Kind: "postgres", Port: 5433, Version: "17", Extensions: "pg_stat_statements", MemoryMB: 512, CPUPercent: 150}, Dir: filepath.Join(m.DBRoot(), "pg")}
	if err := m.writeUnit(inst, pgEngine{}, b); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(m.unitFile("pg"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"MemoryMax=512M", "MemoryHigh=460M", "CPUQuota=150%", "shared_preload_libraries=pg_stat_statements"} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("unit sem %q:\n%s", want, raw)
		}
	}
	inst.MemoryMB, inst.CPUPercent = 0, 0
	_ = m.writeUnit(inst, pgEngine{}, b)
	raw, _ = os.ReadFile(m.unitFile("pg"))
	if strings.Contains(string(raw), "MemoryMax") || strings.Contains(string(raw), "CPUQuota") {
		t.Errorf("sem limite não escreve limite:\n%s", raw)
	}
}

func TestLegacyPostgresVersionComesFromTheDataDirectory(t *testing.T) {
	m := newTestManager(t)
	fakePG(t, "16", "17")
	d := store.Database{Name: "velho", Kind: "postgres", Port: 5433, Username: "postgres", Password: "x", DBName: "app"}
	if err := m.Store.CreateDatabase(d); err != nil {
		t.Fatal(err)
	}
	data := filepath.Join(m.DBRoot(), "velho", "data")
	_ = os.MkdirAll(data, 0o700)
	_ = os.WriteFile(filepath.Join(data, "PG_VERSION"), []byte("16\n"), 0o600)
	inst, _, bins, err := m.get("velho")
	if err != nil {
		t.Fatal(err)
	}
	// 17 is installed too, but the data directory is a 16: it must never start with 17's programs.
	if inst.Version != "16" || !strings.Contains(bins.(pgBins).dir, "16") {
		t.Errorf("versão %q, programas %v", inst.Version, bins)
	}
	if got, _ := m.Store.GetDatabase("velho"); got.Version != "16" {
		t.Errorf("a versão descoberta deve ser guardada: %q", got.Version)
	}
}

func TestEOL(t *testing.T) {
	now := time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		k          Kind
		v          string
		date, want string
	}{
		{Postgres, "14", "2026-11-12", "ended"},
		{Postgres, "13", "2025-11-13", "ended"},
		{Postgres, "15.8", "2027-11-11", ""},
		{Postgres, "18", "2030-11-14", ""},
		{MySQL, "10.6", "2026-07-06", "ended"},
		{MySQL, "10.11.14-MariaDB", "2028-02-16", ""},
		{MySQL, "8.0.36", "2026-04-30", "ended"},
		{MySQL, "11.8", "2028-06-04", ""},
		{MongoDB, "6", "2025-07-31", "ended"},
		{MongoDB, "8", "2029-10-31", ""},
		{Redis, "7", "", ""},
		{Postgres, "", "", ""},
		{Postgres, "x", "", ""},
	} {
		got := EOLFor(c.k, c.v, now)
		if got.Date != c.date || got.State != c.want {
			t.Errorf("EOLFor(%s, %q) = %+v", c.k, c.v, got)
		}
	}
	if got := EOLFor(Postgres, "15", time.Date(2027, 7, 1, 0, 0, 0, 0, time.UTC)); got.State != "soon" {
		t.Errorf("a cinco meses do fim: %+v", got)
	}
	if got := EOLFor(Postgres, "14", time.Time{}); got.Date == "" || got.State != "" {
		t.Errorf("sem relógio só a data: %+v", got)
	}
}

func TestDescribeEngineWarnsAboutEndOfLife(t *testing.T) {
	m := newTestManager(t)
	now := time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)
	e := m.DescribeEngine(store.Database{Kind: "postgres", Runtime: "docker", Image: "postgres:14"}, now)
	if e.Version != "14" || e.State != "ended" || e.Date != "2026-11-12" || e.Label != "PostgreSQL" {
		t.Errorf("%+v", e)
	}
	e = m.DescribeEngine(store.Database{Kind: "redis", Runtime: "docker", Image: "valkey/valkey:8-alpine", Version: "valkey"}, now)
	if e.Label != "Redis (Valkey)" || e.Version != "8" || e.State != "" {
		t.Errorf("%+v", e)
	}
	e = m.DescribeEngine(store.Database{Kind: "mysql", Runtime: "docker", Image: "mariadb:10.6"}, now)
	if e.State != "ended" {
		t.Errorf("%+v", e)
	}
	// the JSON the screens read is flat
	raw, _ := json.Marshal(m.DescribeEngine(store.Database{Kind: "postgres", Runtime: "docker", Image: "postgres:14"}, now))
	if !strings.Contains(string(raw), `"eol":"ended"`) || !strings.Contains(string(raw), `"eol_date":"2026-11-12"`) {
		t.Errorf("json: %s", raw)
	}
}

func TestImageVersion(t *testing.T) {
	for in, want := range map[string]string{
		"postgres:17": "17", "redis:7-alpine": "7", "valkey/valkey:8-alpine": "8", "mariadb:11.8": "11.8", "registry:5000/x": "", "postgres": "", "pgvector/pgvector:pg17": "17", "postgis/postgis:18-3.6": "18",
	} {
		if got := imageVersion(in); got != want {
			t.Errorf("imageVersion(%q) = %q, queria %q", in, got, want)
		}
	}
}

func TestConsoleCommandUsesValkeyCLI(t *testing.T) {
	m := newTestManager(t)
	for _, d := range []store.Database{{Kind: "redis", Version: "valkey"}, {Kind: "redis", Image: "valkey/valkey:8-alpine"}} {
		if got := m.ConsoleCommand(d); !strings.HasPrefix(got, "valkey-cli -u ") {
			t.Errorf("%+v: %s", d, got)
		}
	}
}

func TestValkeyVariantOnlyForValkeyImages(t *testing.T) {
	k := dockerKinds[Redis]
	if got := valkeyVariant(k, Instance{Database: store.Database{Kind: "redis", Image: "redis:7-alpine"}}); got.bins.(redisBins).cli != "redis-cli" {
		t.Error("imagem redis não muda")
	}
	got := valkeyVariant(k, Instance{Database: store.Database{Kind: "redis", Image: "valkey/valkey:8-alpine"}})
	if got.bins.(redisBins).cli != "valkey-cli" || got.cmd(Instance{})[0] != "valkey-server" || got.runAs != "valkey" {
		t.Errorf("%+v", got)
	}
	if k.runAs != "redis" {
		t.Error("o mapa original não pode mudar")
	}
}
