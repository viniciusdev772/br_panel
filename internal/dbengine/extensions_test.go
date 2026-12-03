package dbengine

import (
	"os"
	"strings"
	"testing"

	"github.com/viniciusdev772/br_panel/internal/docker/dockertest"
	"github.com/viniciusdev772/br_panel/internal/store"
)

func TestParseExtensions(t *testing.T) {
	got, err := ParseExtensions([]string{"pg_trgm, pgvector", "pgvector", ""})
	if err != nil || strings.Join(got, ",") != "pgvector,pg_trgm" {
		t.Fatalf("%v %v", got, err)
	}
	for _, bad := range []string{"vector", "pgvector; DROP DATABASE app", "../../etc/passwd", "pg_trgm' --", "uuid_ossp", "$(id)", "PGVECTOR", "plpython3u", "pg_trgm\x00"} {
		if _, err := ParseExtensions([]string{bad}); err == nil {
			t.Errorf("%q deveria ser recusada", bad)
		}
	}
	if got, err := ParseExtensions(nil); err != nil || len(got) != 0 {
		t.Errorf("vazio: %v %v", got, err)
	}
}

func TestExtensionImages(t *testing.T) {
	for _, c := range []struct {
		version string
		exts    []string
		want    string
		bad     string
	}{
		{"17", nil, "", ""},
		{"17", []string{"pg_trgm", "citext"}, "", ""},
		{"17", []string{"pgvector"}, "pgvector/pgvector:pg17", ""},
		{"16", []string{"pgvector", "pg_trgm"}, "pgvector/pgvector:pg16", ""},
		{"16", []string{"postgis"}, "postgis/postgis:16-3.5", ""},
		{"18", []string{"postgis"}, "postgis/postgis:18-3.6", ""},
		{"17", []string{"pgvector", "postgis"}, "", "uma só"},
		{"16.4", []string{"pgvector"}, "", "versão principal"},
		{"17; id", []string{"postgis"}, "", "versão principal"},
	} {
		got, err := extensionImage(c.version, c.exts)
		if c.bad != "" {
			if err == nil || !strings.Contains(err.Error(), c.bad) {
				t.Errorf("%s %v: %v", c.version, c.exts, err)
			}
			continue
		}
		if err != nil || got != c.want {
			t.Errorf("%s %v = %q, %v", c.version, c.exts, got, err)
		}
	}
}

func (f dockerFix) addPG(image string) {
	f.dk.AddImage(image, dockertest.ImageSpec{User: "999:999", ExposedPorts: []string{"5432/tcp"}, Healthcheck: []string{"CMD-SHELL", "true"}, Cmd: []string{"postgres"}})
}

func (f dockerFix) sawExec(substr string) bool {
	for _, e := range f.execLog() {
		if strings.Contains(strings.Join(e.Cmd, " "), substr) {
			return true
		}
	}
	return false
}

func TestDockerVersionPicksTheTag(t *testing.T) {
	f := newDockerFix(t)
	f.addPG("postgres:16")
	d, err := f.m.CreateWith("pg16", Postgres, CreateOpts{Runtime: store.RuntimeDocker, Version: "16"})
	if err != nil {
		t.Fatal(err)
	}
	f.waitStatus(t, "pg16", store.DBReady)
	got, _ := f.m.Store.GetDatabase("pg16")
	if d.Image != "postgres:16" || got.Image != "postgres:16" || got.Version != "16" {
		t.Errorf("image %q version %q", got.Image, got.Version)
	}
	// the default is the newest supported one, and it is recorded
	f.waitIdle(t, "pg16")
	d2, err := f.m.CreateWith("pgnovo", Postgres, CreateOpts{Runtime: store.RuntimeDocker})
	if err != nil || d2.Image != "postgres:18" || d2.Version != "18" {
		t.Errorf("padrão: %+v %v", d2, err)
	}
	f.waitStatus(t, "pgnovo", store.DBReady)
	for _, v := range []string{"17; rm -rf /", "../17", "17 --privileged"} {
		if _, err := f.m.CreateWith("pgmau", Postgres, CreateOpts{Runtime: store.RuntimeDocker, Version: v}); err == nil {
			t.Errorf("versão %q aceita", v)
		}
	}
	if _, ok := f.m.Store.GetDatabase("pgmau"); ok {
		t.Error("banco criado com versão inválida")
	}
}

func TestDockerExtensionImageAndCreateExtension(t *testing.T) {
	f := newDockerFix(t)
	f.addPG("pgvector/pgvector:pg18")
	if _, err := f.m.CreateWith("vec", Postgres, CreateOpts{Runtime: store.RuntimeDocker, Extensions: []string{"pgvector", "pg_trgm"}}); err != nil {
		t.Fatal(err)
	}
	f.waitStatus(t, "vec", store.DBReady)
	got, _ := f.m.Store.GetDatabase("vec")
	if got.Image != "pgvector/pgvector:pg18" || got.Extensions != "pgvector,pg_trgm" {
		t.Fatalf("%+v", got)
	}
	if !f.sawExec(`CREATE EXTENSION IF NOT EXISTS "vector"`) || !f.sawExec(`CREATE EXTENSION IF NOT EXISTS "pg_trgm"`) {
		t.Errorf("CREATE EXTENSION não rodou: %v", f.execLog())
	}
	// both packaged extensions cannot share one image: refused before anything is created
	if _, err := f.m.CreateWith("dupla", Postgres, CreateOpts{Runtime: store.RuntimeDocker, Extensions: []string{"pgvector", "postgis"}}); err == nil || !strings.Contains(err.Error(), "uma só") {
		t.Errorf("pgvector + postgis em Docker: %v", err)
	}
	if _, ok := f.m.Store.GetDatabase("dupla"); ok {
		t.Error("registro criado")
	}
	if _, err := f.m.CreateWith("mau", Postgres, CreateOpts{Runtime: store.RuntimeDocker, Extensions: []string{"pgvector; DROP"}}); err == nil {
		t.Error("extensão fora da lista")
	}
	if _, err := f.m.CreateWith("cache", Redis, CreateOpts{Runtime: store.RuntimeDocker, Extensions: []string{"pgvector"}}); err == nil || !strings.Contains(err.Error(), "PostgreSQL") {
		t.Errorf("extensão fora do PostgreSQL: %v", err)
	}
}

func TestEnableExtensionDocker(t *testing.T) {
	f := newDockerFix(t)
	f.create(t, "pg1", Postgres)
	f.waitIdle(t, "pg1")

	// contrib: just CREATE EXTENSION, no restart
	note, err := f.m.EnableExtension("pg1", "citext")
	if err != nil || note != "" {
		t.Fatalf("citext: %q %v", note, err)
	}
	f.waitIdle(t, "pg1")
	if !f.sawExec(`CREATE EXTENSION IF NOT EXISTS "citext"`) {
		t.Errorf("exec: %v", f.execLog())
	}
	if d, _ := f.m.Store.GetDatabase("pg1"); d.Extensions != "citext" {
		t.Errorf("lista: %q", d.Extensions)
	}
	// already on
	if note, err := f.m.EnableExtension("pg1", "citext"); err != nil || !strings.Contains(note, "já está") {
		t.Errorf("repetida: %q %v", note, err)
	}
	// a packaged one on an image that lacks it: refused with the way out
	if _, err := f.m.EnableExtension("pg1", "pgvector"); err == nil || !strings.Contains(err.Error(), "crie um banco novo") {
		t.Errorf("pgvector na imagem comum: %v", err)
	}
	// pg_stat_statements: the container is recreated with the library preloaded
	before := len(f.dk.CallsTo("POST /containers/create"))
	note, err = f.m.EnableExtension("pg1", "pg_stat_statements")
	if err != nil || !strings.Contains(note, "reiniciar") {
		t.Fatalf("pg_stat_statements: %q %v", note, err)
	}
	f.waitIdle(t, "pg1")
	if len(f.dk.CallsTo("POST /containers/create")) != before+1 {
		t.Error("o contêiner devia ter sido recriado")
	}
	if !strings.Contains(string(f.dk.CallsTo("POST /containers/create")[before].Body), "shared_preload_libraries=pg_stat_statements") {
		t.Errorf("sem preload: %s", f.dk.CallsTo("POST /containers/create")[before].Body)
	}
	if d, _ := f.m.Store.GetDatabase("pg1"); d.Extensions != "citext,pg_stat_statements" {
		t.Errorf("lista: %q", d.Extensions)
	}
	if !f.sawExec(`CREATE EXTENSION IF NOT EXISTS "pg_stat_statements"`) {
		t.Error("CREATE EXTENSION de pg_stat_statements não rodou")
	}
}

func TestEnableExtensionRefusals(t *testing.T) {
	f := newDockerFix(t)
	f.create(t, "pg1", Postgres)
	f.create(t, "cache", Redis)
	f.waitIdle(t, "pg1")
	calls := len(f.execLog())
	for _, id := range []string{"pg_trgm; DROP DATABASE app", "../../etc", "vector", "", "citext' OR '1'='1", "pgvector\n"} {
		if _, err := f.m.EnableExtension("pg1", id); err == nil || !strings.Contains(err.Error(), "desconhecida") {
			t.Errorf("%q: %v", id, err)
		}
	}
	if _, err := f.m.EnableExtension("cache", "citext"); err == nil || !strings.Contains(err.Error(), "PostgreSQL") {
		t.Errorf("redis: %v", err)
	}
	if _, err := f.m.EnableExtension("nao-existe", "citext"); err == nil {
		t.Error("banco inexistente")
	}
	if len(f.execLog()) != calls {
		t.Errorf("nada devia rodar: %v", f.execLog()[calls:])
	}
}

func TestSetLimitsDocker(t *testing.T) {
	f := newDockerFix(t)
	f.create(t, "pg1", Postgres)
	f.waitIdle(t, "pg1")
	for _, c := range [][2]int{{31, 0}, {2000000, 0}, {-1, 0}, {0, 4}, {0, 6401}, {0, -5}} {
		if err := f.m.SetLimits("pg1", c[0], c[1]); err == nil {
			t.Errorf("limites %v aceitos", c)
		}
	}
	if d, _ := f.m.Store.GetDatabase("pg1"); d.MemoryMB != 0 || d.CPUPercent != 0 {
		t.Fatalf("limite inválido foi gravado: %+v", d)
	}
	if err := f.m.SetLimits("pg1", 512, 150); err != nil {
		t.Fatal(err)
	}
	f.waitIdle(t, "pg1")
	hc, _ := f.createBody(t)["HostConfig"].(map[string]any)
	if hc["Memory"].(float64) != float64(512<<20) || hc["NanoCpus"].(float64) != 1.5e9 {
		t.Errorf("HostConfig: %v", hc)
	}
	if d, _ := f.m.Store.GetDatabase("pg1"); d.MemoryMB != 512 || d.CPUPercent != 150 {
		t.Errorf("registro: %+v", d)
	}
	// back to no limit
	if err := f.m.SetLimits("pg1", 0, 0); err != nil {
		t.Fatal(err)
	}
	f.waitIdle(t, "pg1")
	hc, _ = f.createBody(t)["HostConfig"].(map[string]any)
	if _, has := hc["Memory"]; has {
		t.Errorf("sem limite não manda Memory: %v", hc)
	}
	if err := f.m.SetLimits("nao-existe", 512, 0); err == nil {
		t.Error("banco inexistente")
	}
}

func TestSetLimitsRevertsWhenTheRestartFails(t *testing.T) {
	f := newDockerFix(t)
	f.create(t, "pg1", Postgres)
	f.waitIdle(t, "pg1")
	f.dk.FailNext("POST /containers/create", 500, "sem espaço") // the container cannot be recreated
	if err := f.m.SetLimits("pg1", 256, 0); err != nil {
		t.Fatal(err)
	}
	f.waitIdle(t, "pg1")
	if d, _ := f.m.Store.GetDatabase("pg1"); d.MemoryMB != 0 {
		t.Errorf("o registro tem de voltar ao que roda de verdade: %+v", d)
	}
	if log, _ := os.ReadFile(f.m.LogPath("pg1")); !strings.Contains(string(log), "FALHOU") {
		t.Errorf("log: %s", log)
	}
}
