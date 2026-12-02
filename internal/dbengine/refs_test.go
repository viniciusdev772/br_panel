package dbengine

import (
	"fmt"
	"strings"
	"testing"

	"github.com/viniciusdev772/br_panel/internal/store"
)

var testDBs = []store.Database{
	{Name: "pg", Kind: "postgres", Port: 5433, Username: "postgres", Password: "s3cr3t", DBName: "app"},
	{Name: "cache", Kind: "redis", Port: 6380, Username: "default", Password: "r3d1s"},
	{Name: "docs", Kind: "mongodb", Port: 27018, Username: "admin", Password: "m0ng0", DBName: "app"},
	{Name: "my", Kind: "mysql", Port: 3307, Username: "root", Password: "my5ql", DBName: "app"},
}

func TestVarsAndURLs(t *testing.T) {
	want := map[string]string{
		"pg.DATABASE_URL":  "postgresql://postgres:s3cr3t@127.0.0.1:5433/app",
		"pg.URL":           "postgresql://postgres:s3cr3t@127.0.0.1:5433/app",
		"pg.PORT":          "5433",
		"pg.PASSWORD":      "s3cr3t",
		"cache.REDIS_URL":  "redis://default:r3d1s@127.0.0.1:6380",
		"docs.MONGO_URL":   "mongodb://admin:m0ng0@127.0.0.1:27018/app?authSource=admin",
		"docs.MONGODB_URI": "mongodb://admin:m0ng0@127.0.0.1:27018/app?authSource=admin",
		"my.DATABASE_URL":  "mysql://root:my5ql@127.0.0.1:3307/app",
		"my.DATABASE":      "app",
	}
	for ref, exp := range want {
		got, unknown := Resolve("${{"+ref+"}}", testDBs)
		if got != exp || len(unknown) != 0 {
			t.Errorf("%s => %q (desconhecidas %v), esperado %q", ref, got, unknown, exp)
		}
	}
	// whitespace inside the braces is accepted; surrounding text is kept
	if got, _ := Resolve("a=${{ pg.HOST }}:${{pg.PORT}}", testDBs); got != "a=127.0.0.1:5433" {
		t.Errorf("%q", got)
	}
}

func TestResolveUnknown(t *testing.T) {
	out, unknown := Resolve("X=${{nope.URL}} Y=${{pg.NOPE}}", testDBs)
	if out != "X=${{nope.URL}} Y=${{pg.NOPE}}" || len(unknown) != 2 {
		t.Errorf("%q %v", out, unknown)
	}
	if err := CheckRefs("A=${{nope.URL}}", testDBs); err == nil || !strings.Contains(err.Error(), "nope.URL") {
		t.Errorf("%v", err)
	}
	if CheckRefs("A=1\nB=${{pg.URL}}", testDBs) != nil {
		t.Error("referência válida")
	}
}

func TestReferencesAndVarNames(t *testing.T) {
	refs := References("A=${{pg.URL}}\nB=${{cache.REDIS_URL}}\nC=${{pg.PORT}}")
	if len(refs) != 2 || refs[0] != "pg" || refs[1] != "cache" {
		t.Errorf("%v", refs)
	}
	names := VarNames(testDBs[0])
	if names[0] != "URL" || len(names) < 6 {
		t.Errorf("%v", names)
	}
}

func TestGeneratePassword(t *testing.T) {
	a, b := GeneratePassword(), GeneratePassword()
	if len(a) != 24 || a == b {
		t.Errorf("%q %q", a, b)
	}
	for _, c := range a {
		if !strings.ContainsRune(alnum, c) {
			t.Errorf("caractere inesperado %q", c)
		}
	}
}

// ResolveFor: the address a database has depends on who reads it (design 3.12).
func TestResolveForRuntimes(t *testing.T) {
	type tc struct {
		kind              Kind
		ref               string
		hostApp, dockerDB string // want for: any app on a systemd DB / docker app on a docker DB
		dockerOnSystemd   string // docker app on a systemd DB (gateway 10.250.0.1)
	}
	port := map[Kind]int{Postgres: 5433, MySQL: 3307, MongoDB: 27018, Redis: 6380}
	std := map[Kind]int{Postgres: 5432, MySQL: 3306, MongoDB: 27017, Redis: 6379}
	for _, k := range []Kind{Postgres, MySQL, MongoDB, Redis} {
		sys := store.Database{Name: "db", Kind: string(k), Port: port[k], Username: "u", Password: "p", DBName: "app"}
		ctr := sys
		ctr.Runtime = store.RuntimeDocker
		gw := Target{Docker: true, Gateways: map[string]string{"db": "10.250.0.1"}}

		for _, v := range []string{"HOST", "PORT", "URL"} {
			ref := "${{db." + v + "}}"
			// host process: loopback and the managed port, whatever the database runtime
			wantSys, _ := Resolve(ref, []store.Database{sys})
			wantCtr, _ := Resolve(ref, []store.Database{ctr})
			if wantSys != wantCtr || (v == "HOST" && wantSys != "127.0.0.1") || (v == "PORT" && wantSys != itoa(port[k])) {
				t.Errorf("%s %s: app no host = %q / %q", k, v, wantSys, wantCtr)
			}
			// container app, container database: its name and the engine's own port
			got, unk := ResolveFor(ref, []store.Database{ctr}, Target{Docker: true})
			if len(unk) != 0 || (v == "HOST" && got != "db") || (v == "PORT" && got != itoa(std[k])) ||
				(v == "URL" && !strings.Contains(got, "@db:"+itoa(std[k]))) {
				t.Errorf("%s %s: contêiner->contêiner = %q %v", k, v, got, unk)
			}
			// container app, systemd database: the gateway of its host network and the managed port
			got, unk = ResolveFor(ref, []store.Database{sys}, gw)
			if len(unk) != 0 || (v == "HOST" && got != "10.250.0.1") || (v == "PORT" && got != itoa(port[k])) ||
				(v == "URL" && !strings.Contains(got, "@10.250.0.1:"+itoa(port[k]))) {
				t.Errorf("%s %s: contêiner->systemd = %q %v", k, v, got, unk)
			}
		}
	}
	// a systemd app never gets a docker name even with a Docker target table around
	if got, _ := ResolveFor("${{db.HOST}}", []store.Database{{Name: "db", Kind: "redis", Port: 6380, Runtime: store.RuntimeDocker}}, Target{}); got != "127.0.0.1" {
		t.Errorf("app systemd -> %q", got)
	}
}

func itoa(n int) string { return fmt.Sprint(n) }

func TestResolveForWithoutGatewayIsUnknown(t *testing.T) {
	sys := store.Database{Name: "pg", Kind: "postgres", Port: 5433}
	out, unk := ResolveFor("U=${{pg.URL}}", []store.Database{sys}, Target{Docker: true})
	if out != "U=${{pg.URL}}" || len(unk) != 1 || unk[0] != "pg.URL" {
		t.Errorf("%q %v", out, unk)
	}
}

func TestResolveIsResolveForZeroTarget(t *testing.T) {
	v := "${{pg.URL}} ${{cache.REDIS_URL}} ${{nope.X}}"
	a, ua := Resolve(v, testDBs)
	b, ub := ResolveFor(v, testDBs, Target{})
	if a != b || strings.Join(ua, ",") != strings.Join(ub, ",") {
		t.Errorf("%q vs %q", a, b)
	}
}

func TestVarsAtKeepsCredentials(t *testing.T) {
	v := VarsAt(testDBs[0], "10.250.0.1", 5433)
	if v["HOST"] != "10.250.0.1" || v["URL"] != "postgresql://postgres:s3cr3t@10.250.0.1:5433/app" || v["PASSWORD"] != "s3cr3t" {
		t.Errorf("%v", v)
	}
}
