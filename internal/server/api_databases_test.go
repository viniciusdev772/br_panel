package server

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/viniciusdev772/br_panel/internal/store"
)

func TestAPIDatabaseReadsNeedSession(t *testing.T) {
	s, h := newTestServer(t)
	c := setup(t, s, h, nil)
	if err := s.store.CreateDatabase(store.Database{Name: "pg", Kind: "postgres", Port: 5433, Username: "postgres", Password: "senha-de-exemplo-123", DBName: "app", Status: store.DBReady}); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"/api/v1/database-kinds", "/api/v1/databases/pg", "/api/v1/databases/pg/secrets"} {
		if w := doJSON(h, "GET", p, nil, ""); w.Code == http.StatusOK || strings.Contains(w.Body.String(), "senha-de-exemplo") {
			t.Errorf("%s sem sessão: %d %s", p, w.Code, w.Body.String())
		}
		if w := doJSON(h, "GET", p, nil, "", c); w.Code != http.StatusOK {
			t.Errorf("%s com sessão: %d %s", p, w.Code, w.Body.String())
		}
	}
	if w := doJSON(h, "GET", "/api/v1/databases/nao-existe", nil, "", c); w.Code != http.StatusNotFound {
		t.Errorf("banco inexistente: %d", w.Code)
	}
}

func TestAPIDatabaseDetailHasNoSecrets(t *testing.T) {
	s, h := newTestServer(t)
	c := setup(t, s, h, nil)
	const pw = "senha-de-exemplo-123"
	if err := s.store.CreateDatabase(store.Database{Name: "pg", Kind: "postgres", Port: 5433, Username: "app", Password: pw, DBName: "appdb", Status: store.DBReady}); err != nil {
		t.Fatal(err)
	}
	if err := s.store.SetDatabaseSchedule("pg", "daily"); err != nil {
		t.Fatal(err)
	}
	if err := s.store.Create(store.App{Name: "loja", Repo: "https://github.com/octo/loja", Branch: "main", StartCmd: "x", Env: "DATABASE_URL=${{pg.DATABASE_URL}}"}); err != nil {
		t.Fatal(err)
	}

	w := doJSON(h, "GET", "/api/v1/databases/pg", nil, "", c)
	if strings.Contains(w.Body.String(), pw) {
		t.Fatalf("a senha vazou no detalhe: %s", w.Body.String())
	}
	var d dbDetail
	if err := json.Unmarshal(w.Body.Bytes(), &d); err != nil {
		t.Fatal(err)
	}
	if d.Name != "pg" || d.Label != "PostgreSQL" || d.Schedule != "daily" || d.Username != "app" || d.Database != "appdb" || d.Port != 5433 {
		t.Errorf("detalhe: %+v", d)
	}
	if len(d.UsedBy) != 1 || d.UsedBy[0] != "loja" {
		t.Errorf("usado por: %v", d.UsedBy)
	}
	if len(d.Refs) == 0 || !strings.HasPrefix(d.Refs[0], "${{pg.") {
		t.Errorf("referências: %v", d.Refs)
	}
	secret := 0
	for _, cn := range d.Connections {
		if cn.Secret {
			secret++
			if cn.Value != "" {
				t.Errorf("conexão secreta com valor: %+v", cn)
			}
		}
	}
	if secret == 0 {
		t.Error("deveria listar ao menos a senha como conexão secreta")
	}

	w = doJSON(h, "GET", "/api/v1/databases/pg/secrets", nil, "", c)
	if cc := w.Header().Get("Cache-Control"); cc != "no-store" {
		t.Errorf("Cache-Control %q", cc)
	}
	var sec dbSecrets
	if err := json.Unmarshal(w.Body.Bytes(), &sec); err != nil {
		t.Fatal(err)
	}
	if sec.Password != pw || sec.Console == "" || len(sec.Connections) == 0 || !strings.Contains(sec.Connections[0].Value, "postgres") {
		t.Errorf("segredos: %+v", sec)
	}
}

func TestAPIDatabaseKinds(t *testing.T) {
	s, h := newTestServer(t)
	c := setup(t, s, h, nil)
	if err := s.store.CreateDatabase(store.Database{Name: "postgres", Kind: "postgres", Port: 5433, Username: "u", Password: "p", DBName: "d", Status: store.DBReady}); err != nil {
		t.Fatal(err)
	}
	w := doJSON(h, "GET", "/api/v1/database-kinds", nil, "", c)
	var out kindsResponse
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Kinds) < 4 {
		t.Fatalf("tipos: %+v", out.Kinds)
	}
	for _, k := range out.Kinds {
		if k.Kind == "postgres" {
			if !k.Recommended || k.SuggestedName != "postgres-2" || !k.Docker {
				t.Errorf("postgres: %+v", k)
			}
		} else if k.Recommended {
			t.Errorf("só o PostgreSQL é recomendado: %+v", k)
		}
	}
}
