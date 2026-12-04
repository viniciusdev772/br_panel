package server

import (
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/viniciusdev772/br_panel/internal/store"
)

func TestAPIAppDetail(t *testing.T) {
	s, h := newTestServer(t)
	c := setup(t, s, h, nil)
	app := store.App{
		Name: "loja", Repo: "https://github.com/example/loja", Branch: "main", Port: 3100, Domain: "loja.example.com",
		Replicas: 1, Env: "DATABASE_URL=${{pg.DATABASE_URL}}\nSEGREDO=valor-super-secreto-123\n# comentario\nMODO=prod",
	}
	if err := s.store.Create(app); err != nil {
		t.Fatal(err)
	}
	if err := s.store.CreateDatabase(store.Database{Name: "pg", Kind: "postgres", Port: 5432, Status: store.DBReady, BackupSchedule: "off"}); err != nil {
		t.Fatal(err)
	}

	for _, p := range []string{"/api/v1/apps/loja", "/api/v1/apps/loja/secrets"} {
		if w := doJSON(h, "GET", p, nil, ""); w.Code != http.StatusUnauthorized && w.Code != http.StatusSeeOther {
			t.Fatalf("%s sem sessão: %d", p, w.Code)
		}
	}
	if w := doJSON(h, "GET", "/api/v1/apps/nao-existe", nil, "", c); w.Code != http.StatusNotFound {
		t.Fatalf("app inexistente: %d", w.Code)
	}

	w := doJSON(h, "GET", "/api/v1/apps/loja", nil, "", c)
	if w.Code != http.StatusOK {
		t.Fatalf("detalhe: %d %s", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), "valor-super-secreto-123") {
		t.Fatalf("o detalhe não pode trazer o valor das variáveis: %s", w.Body.String())
	}
	var d struct {
		Name    string   `json:"name"`
		Address string   `json:"address"`
		EnvKeys []string `json:"env_keys"`
		Env     string   `json:"env"`
		DBVars  []struct {
			DB   string   `json:"db"`
			Refs []string `json:"refs"`
		} `json:"db_vars"`
		Mounts, Tasks, Releases, Access []json.RawMessage
	}
	if err := json.Unmarshal(w.Body.Bytes(), &d); err != nil {
		t.Fatal(err)
	}
	if d.Name != "loja" || d.Env != "" || strings.Join(d.EnvKeys, ",") != "DATABASE_URL,SEGREDO,MODO" {
		t.Fatalf("detalhe: %+v", d)
	}
	if d.Address != "http://loja.example.com" { // no certificate in the test
		t.Fatalf("endereço: %q", d.Address)
	}
	if len(d.DBVars) != 1 || d.DBVars[0].DB != "pg" || len(d.DBVars[0].Refs) == 0 {
		t.Fatalf("variáveis do banco: %+v", d.DBVars)
	}
	for _, k := range []string{`"mounts":[]`, `"tasks":[]`, `"releases":[]`, `"access":[`, `"site_domains":[]`, `"volume_backups":[]`} {
		if !strings.Contains(w.Body.String(), k) {
			t.Errorf("faltou %s na resposta (listas vazias devem ser [], não null)", k)
		}
	}

	w = doJSON(h, "GET", "/api/v1/apps/loja/secrets", nil, "", c)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "valor-super-secreto-123") {
		t.Fatalf("secrets: %d %s", w.Code, w.Body.String())
	}
	if w.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("secrets não pode ser guardado em cache: %q", w.Header().Get("Cache-Control"))
	}
}

// The Settings tab edits the container and the Files tab says where each folder really is: the
// detail carries both, and never the inline Dockerfile or a secret value.
func TestAPIAppDetailDockerAndMountPaths(t *testing.T) {
	s, h := newTestServer(t)
	c := setup(t, s, h, nil)
	app := store.App{Name: "api", Runtime: store.RuntimeDocker, Repo: "https://github.com/example/api", Branch: "main", Port: 3200, Replicas: 1,
		Docker: store.DockerSpec{Source: "dockerfile", Dockerfile: "apps/api/Dockerfile", Context: ".", ContainerPort: 3000, HealthPath: "/up",
			ReadOnly: true, CapAdd: []string{"NET_RAW"}, User: "1000", DockerfileInline: "FROM segredo-inline"}}
	if err := s.store.Create(app); err != nil {
		t.Fatal(err)
	}
	if _, err := s.store.AddMount(store.Mount{App: "api", Name: "site", Kind: store.MountVolume, Target: "/home/node/zapleads-site"}); err != nil {
		t.Fatal(err)
	}
	w := doJSON(h, "GET", "/api/v1/apps/api", nil, "", c)
	if w.Code != http.StatusOK {
		t.Fatalf("detalhe: %d %s", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), "segredo-inline") {
		t.Fatal("o Dockerfile colado não sai no detalhe")
	}
	var d struct {
		Dockerfile    string `json:"dockerfile"`
		DockerContext string `json:"docker_context"`
		Docker        struct {
			HealthPath string   `json:"health_path"`
			Hardening  string   `json:"hardening"`
			CapAdd     []string `json:"cap_add"`
			ReadOnly   bool     `json:"read_only"`
			User       string   `json:"user"`
			Inline     bool     `json:"dockerfile_inline"`
		} `json:"docker"`
		Mounts []struct {
			Host, Env, Target string
		} `json:"mounts"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &d); err != nil {
		t.Fatal(err)
	}
	if d.Dockerfile != "apps/api/Dockerfile" || d.DockerContext != "." || d.Docker.HealthPath != "/up" || d.Docker.Hardening != "standard" ||
		len(d.Docker.CapAdd) != 1 || !d.Docker.ReadOnly || d.Docker.User != "1000" || !d.Docker.Inline {
		t.Errorf("contêiner: %+v", d)
	}
	if len(d.Mounts) != 1 || d.Mounts[0].Host != s.dep.Paths.VolumeDir("api", "site") || d.Mounts[0].Env != "VOLUME_SITE" {
		t.Errorf("pastas: %+v", d.Mounts)
	}
}

// The list the overview polls never carries the variables; one app, asked by name, still does
// (the CLI's `apps env` reads it there).
func TestAPIAppsListHasNoEnvValues(t *testing.T) {
	s, h := newTestServer(t)
	c := setup(t, s, h, nil)
	if err := s.store.Create(store.App{Name: "loja", Repo: "https://github.com/example/loja", Branch: "main", StartCmd: "x", Port: 3100, Replicas: 1,
		Env: "API_KEY=valor-secreto-123"}); err != nil {
		t.Fatal(err)
	}
	w := do(h, "GET", "/api/apps", nil, c)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"loja"`) {
		t.Fatalf("lista: %d %s", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), "valor-secreto-123") {
		t.Fatal("a lista de apps não pode levar os valores das variáveis")
	}
	if w := do(h, "GET", "/api/apps/loja", nil, c); !strings.Contains(w.Body.String(), "valor-secreto-123") {
		t.Fatalf("o app pedido pelo nome leva as variáveis (apps env da CLI): %s", w.Body.String())
	}
}

// The kind of GET /databases/install/status names a log file: a path in it must not be read.
func TestInstallStatusRefusesPathInKind(t *testing.T) {
	s, h := newTestServer(t)
	c := setup(t, s, h, nil)
	// <data>/segredo.log would be reached by kind=x/../../segredo
	if err := os.WriteFile(filepath.Join(s.cfg.DataDir, "segredo.log"), []byte("LINHA-DE-OUTRO-LOG"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"x/../../segredo", "../segredo", "postgres/../../segredo", "oracle", ""} {
		w := do(h, "GET", "/databases/install/status?kind="+url.QueryEscape(kind), nil, c)
		if w.Code != http.StatusNotFound || strings.Contains(w.Body.String(), "LINHA-DE-OUTRO-LOG") {
			t.Errorf("kind=%q: %d %s", kind, w.Code, w.Body.String())
		}
	}
	if w := do(h, "GET", "/databases/install/status?kind=postgres", nil, c); w.Code != http.StatusOK {
		t.Fatalf("um tipo conhecido responde: %d %s", w.Code, w.Body.String())
	}
}
