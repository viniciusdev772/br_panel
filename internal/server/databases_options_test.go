package server

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/viniciusdev772/br_panel/internal/cli"
	"github.com/viniciusdev772/br_panel/internal/docker/dockertest"
	"github.com/viniciusdev772/br_panel/internal/store"
)

func waitDBFree(t *testing.T, s *Server, name string) {
	t.Helper()
	for end := time.Now().Add(15 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if s.dbm.Busy(name) == "" {
			return
		}
	}
	t.Fatalf("%s continua ocupado: %s", name, s.dbm.Busy(name))
}

func createPG(t *testing.T) (*Server, http.Handler, *http.Cookie, string) {
	t.Helper()
	s, h, c, _ := dbDockerServer(t)
	csrf := csrfOf(t, h, "/", c)
	form := url.Values{"csrf": {csrf}, "kind": {"postgres"}, "name": {"pg"}, "runtime": {"docker"}}
	if w := do(h, "POST", "/databases", form, c); w.Code != http.StatusSeeOther {
		t.Fatalf("criar: %d %s", w.Code, w.Body.String())
	}
	waitDBReady(t, s, "pg")
	return s, h, c, csrf
}

func TestDatabaseOptionRoutesNeedSessionAndCSRF(t *testing.T) {
	s, h, c, csrf := createPG(t)
	for _, p := range []struct {
		path string
		form url.Values
	}{
		{"/databases/pg/extensions", url.Values{"extension": {"citext"}}},
		{"/databases/pg/limits", url.Values{"memory_mb": {"512"}}},
	} {
		if w := do(h, "POST", p.path, p.form); w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/login" {
			t.Errorf("%s sem sessão: %d %s", p.path, w.Code, w.Header().Get("Location"))
		}
		if w := do(h, "POST", p.path, p.form, c); w.Code != http.StatusForbidden {
			t.Errorf("%s sem CSRF: %d", p.path, w.Code)
		}
		if w := do(h, "GET", p.path, nil, c); w.Code == http.StatusOK || w.Code == http.StatusSeeOther {
			t.Errorf("GET %s não pode mudar nada: %d", p.path, w.Code)
		}
	}
	if d, _ := s.store.GetDatabase("pg"); d.Extensions != "" || d.MemoryMB != 0 {
		t.Errorf("nada devia ter mudado: %+v", d)
	}

	post := func(path string, v url.Values) *httpRec {
		v.Set("csrf", csrf)
		w := do(h, "POST", path, v, c)
		return &httpRec{w.Code, w.Header().Get("Location")}
	}
	// malicious or wrong input is a "Falha" redirect, never applied
	for _, ext := range []string{"citext; DROP DATABASE app", "../../etc/passwd", "vector", "", "$(id)"} {
		if r := post("/databases/pg/extensions", url.Values{"extension": {ext}}); r.code != http.StatusSeeOther || !strings.Contains(r.loc, "Falha") {
			t.Errorf("extensão %q: %+v", ext, r)
		}
	}
	for _, v := range []url.Values{{"memory_mb": {"abc"}}, {"memory_mb": {"31"}}, {"cpu_percent": {"4"}}, {"cpu_percent": {"9999999"}}, {"memory_mb": {"-5"}}, {"memory_mb": {"1; id"}}} {
		if r := post("/databases/pg/limits", v); !strings.Contains(r.loc, "Falha") {
			t.Errorf("limites %v: %+v", v, r)
		}
	}
	if d, _ := s.store.GetDatabase("pg"); d.Extensions != "" || d.MemoryMB != 0 || d.CPUPercent != 0 {
		t.Fatalf("entrada inválida foi gravada: %+v", d)
	}
	// the node cannot be changed through these forms either
	if r := post("/databases/pg/limits", url.Values{"memory_mb": {"512"}, "node": {"outro"}}); !strings.Contains(r.loc, "Falha") {
		t.Errorf("node: %+v", r)
	}

	// the good paths
	if r := post("/databases/pg/extensions", url.Values{"extension": {"citext"}}); strings.Contains(r.loc, "Falha") || r.code != http.StatusSeeOther {
		t.Fatalf("extensão: %+v", r)
	}
	waitDBFree(t, s, "pg")
	if d, _ := s.store.GetDatabase("pg"); d.Extensions != "citext" {
		t.Errorf("extensões: %q", d.Extensions)
	}
	if r := post("/databases/pg/limits", url.Values{"memory_mb": {"512"}, "cpu_percent": {"150"}}); strings.Contains(r.loc, "Falha") || !strings.Contains(r.loc, "reiniciar") {
		t.Fatalf("limites: %+v", r)
	}
	waitDBFree(t, s, "pg")
	if d, _ := s.store.GetDatabase("pg"); d.MemoryMB != 512 || d.CPUPercent != 150 {
		t.Errorf("limites: %+v", d)
	}
	// the JSON layer turns the same redirect into a result
	w := doJSON(h, "POST", "/databases/pg/limits", url.Values{"memory_mb": {"1"}}, csrf, c)
	if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "memória") {
		t.Errorf("JSON: %d %s", w.Code, w.Body.String())
	}
}

func fakePGImage() dockertest.ImageSpec {
	return dockertest.ImageSpec{User: "999:999", ExposedPorts: []string{"5432/tcp"}, Healthcheck: []string{"CMD-SHELL", "true"}, Cmd: []string{"postgres"}}
}

type httpRec struct {
	code int
	loc  string
}

func TestDatabaseDetailShowsVersionEOLExtensionsAndLimits(t *testing.T) {
	s, h, c, csrf := createPG(t)
	do(h, "POST", "/databases/pg/extensions", url.Values{"csrf": {csrf}, "extension": {"hstore"}}, c)
	waitDBFree(t, s, "pg")
	do(h, "POST", "/databases/pg/limits", url.Values{"csrf": {csrf}, "memory_mb": {"256"}}, c)
	waitDBFree(t, s, "pg")

	var out dbDetail
	if w := doJSON(h, "GET", "/api/v1/databases/pg", nil, "", c); w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &out) != nil {
		t.Fatalf("detalhe: %d %s", w.Code, w.Body.String())
	}
	if out.EngineVersion != "18" || out.EngineLabel != "PostgreSQL" || out.EOLDate != "2030-11-14" || out.EOLState != "" {
		t.Errorf("motor: %+v", out)
	}
	if len(out.Extensions) != 1 || out.Extensions[0] != "hstore" || out.MemoryMB != 256 || len(out.ExtensionsAvailable) < 7 {
		t.Errorf("extensões/limites: %+v", out)
	}

	// a database on a version past its end of life carries the warning, in both reads
	if err := s.store.CreateDatabase(store.Database{Name: "velho", Kind: "postgres", Port: 5499, Username: "postgres", Password: "x", DBName: "app", Runtime: store.RuntimeDocker, Image: "postgres:14", Version: "14"}); err != nil {
		t.Fatal(err)
	}
	if w := doJSON(h, "GET", "/api/v1/databases/velho", nil, "", c); !strings.Contains(w.Body.String(), `"eol":"ended"`) || !strings.Contains(w.Body.String(), `"eol_date":"2026-11-12"`) {
		t.Errorf("detalhe do 14: %s", w.Body.String())
	}
	var list []cli.DBInfo
	if err := json.Unmarshal(do(h, "GET", "/api/databases", nil, c).Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	for _, d := range list {
		switch d.Name {
		case "velho":
			if d.EOL != "ended" || d.EOLDate != "2026-11-12" || d.Version != "PostgreSQL 14" {
				t.Errorf("lista do 14: %+v", d)
			}
		case "pg":
			if d.EOL != "" || d.MemoryMB != 256 || len(d.Extensions) != 1 {
				t.Errorf("lista do 18: %+v", d)
			}
		}
	}
}

func TestDatabaseKindsListVersionsAndExtensions(t *testing.T) {
	_, h, c, _ := dbDockerServer(t)
	var out kindsResponse
	if err := json.Unmarshal(do(h, "GET", "/api/v1/database-kinds", nil, c).Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	for _, k := range out.Kinds {
		switch k.Kind {
		case "postgres":
			if len(k.Versions) != 5 || k.Versions[0].Value != "18" || !k.Versions[0].Default || len(k.DockerVersions) != 5 || len(k.Extensions) != 7 {
				t.Errorf("postgres: %+v", k)
			}
			if k.Versions[4].Value != "14" || k.Versions[4].EOL != "ended" {
				t.Errorf("o 14 deve avisar fim de vida: %+v", k.Versions[4])
			}
		case "redis":
			if len(k.Versions) != 2 || k.Versions[0].Value != "valkey" || !k.Versions[0].Default {
				t.Errorf("redis: %+v", k)
			}
		case "mysql":
			if len(k.Versions) != 0 || len(k.DockerVersions) == 0 {
				t.Errorf("mysql: %+v", k)
			}
		}
	}
}

func TestCreateFormTakesVersionAndExtensions(t *testing.T) {
	s, h, c, fake := dbDockerServer(t)
	fake.AddImage("pgvector/pgvector:pg17", fakePGImage())
	csrf := csrfOf(t, h, "/", c)
	bad := url.Values{"csrf": {csrf}, "kind": {"postgres"}, "name": {"pg"}, "runtime": {"docker"}, "version": {"17; rm -rf /"}}
	if w := do(h, "POST", "/databases", bad, c); w.Code != http.StatusUnprocessableEntity {
		t.Errorf("versão maliciosa: %d", w.Code)
	}
	bad = url.Values{"csrf": {csrf}, "kind": {"postgres"}, "name": {"pg"}, "extensions": {"pgvector,postgis"}, "runtime": {"docker"}}
	if w := do(h, "POST", "/databases", bad, c); w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "uma só") {
		t.Errorf("pgvector + postgis em Docker: %d %s", w.Code, w.Body.String())
	}
	bad = url.Values{"csrf": {csrf}, "kind": {"postgres"}, "name": {"pg"}, "extensions": {"pgvector; id"}, "runtime": {"docker"}}
	if w := do(h, "POST", "/databases", bad, c); w.Code != http.StatusUnprocessableEntity {
		t.Errorf("extensão maliciosa: %d", w.Code)
	}
	if len(s.store.ListDatabases()) != 0 {
		t.Fatal("nada devia ser criado")
	}
	ok := url.Values{"csrf": {csrf}, "kind": {"postgres"}, "name": {"pg"}, "runtime": {"docker"}, "version": {"17"}, "extensions": {"pgvector", "pg_trgm"}}
	if w := do(h, "POST", "/databases", ok, c); w.Code != http.StatusSeeOther {
		t.Fatalf("criar: %d %s", w.Code, w.Body.String())
	}
	waitDBReady(t, s, "pg")
	if d, _ := s.store.GetDatabase("pg"); d.Image != "pgvector/pgvector:pg17" || d.Version != "17" || d.Extensions != "pgvector,pg_trgm" {
		t.Errorf("%+v", d)
	}
}

func TestCLIVersionExtensionsAndLimits(t *testing.T) {
	s, _, _, fake := dbDockerServer(t)
	fake.AddImage("pgvector/pgvector:pg18", fakePGImage())
	code, out, errs := runCLI(t, s, "", "dbs", "create", "--kind", "postgres", "--name", "pg", "--runtime", "docker", "--extensions", "pgvector")
	if code != 0 {
		t.Fatalf("criar: %d %s%s", code, out, errs)
	}
	waitDBReady(t, s, "pg")
	if code, _, errs := runCLI(t, s, "", "dbs", "create", "--kind", "postgres", "--name", "xx", "--runtime", "docker", "--version", "17;id"); code == 0 || !strings.Contains(errs, "versão inválida") {
		t.Errorf("versão maliciosa: %d %s", code, errs)
	}
	if code, _, errs := runCLI(t, s, "", "dbs", "extension", "pg", "pgvector; id"); code == 0 || !strings.Contains(errs, "desconhecida") {
		t.Errorf("extensão maliciosa: %d %s", code, errs)
	}
	if code, out, errs := runCLI(t, s, "", "dbs", "extension", "pg", "hstore"); code != 0 {
		t.Fatalf("extensão: %d %s%s", code, out, errs)
	}
	waitDBFree(t, s, "pg")
	if code, _, errs := runCLI(t, s, "", "dbs", "limits", "pg"); code != 2 || !strings.Contains(errs, "--memory-mb") {
		t.Errorf("sem flags: %d %s", code, errs)
	}
	if code, _, errs := runCLI(t, s, "", "dbs", "limits", "pg", "--memory-mb", "10"); code == 0 || !strings.Contains(errs, "memória") {
		t.Errorf("pouca memória: %d %s", code, errs)
	}
	if code, out, errs := runCLI(t, s, "", "dbs", "limits", "pg", "--memory-mb", "512"); code != 0 {
		t.Fatalf("limites: %d %s%s", code, out, errs)
	}
	waitDBFree(t, s, "pg")
	// a second call changes only what it names
	if code, out, errs := runCLI(t, s, "", "dbs", "limits", "pg", "--cpu-percent", "100"); code != 0 {
		t.Fatalf("limites 2: %d %s%s", code, out, errs)
	}
	waitDBFree(t, s, "pg")
	d, _ := s.store.GetDatabase("pg")
	if d.MemoryMB != 512 || d.CPUPercent != 100 || d.Extensions != "pgvector,hstore" {
		t.Errorf("%+v", d)
	}
	_, show, _ := runCLI(t, s, "", "dbs", "show", "pg")
	for _, want := range []string{"PostgreSQL 18", "pgvector, hstore", "memória 512 MB, CPU 100%"} {
		if !strings.Contains(show, want) {
			t.Errorf("dbs show sem %q:\n%s", want, show)
		}
	}
}
