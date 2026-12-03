package server

import (
	"encoding/json"
	"net/http"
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
