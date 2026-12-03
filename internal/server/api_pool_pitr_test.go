package server

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/viniciusdev772/br_panel/internal/store"
)

func pgServer(t *testing.T) (*Server, http.Handler, *http.Cookie, string) {
	t.Helper()
	s, h := newTestServer(t)
	c := setup(t, s, h, nil)
	if err := s.store.CreateDatabase(store.Database{Name: "pg", Kind: "postgres", Port: 5433, Username: "postgres", Password: "senha-de-exemplo-123456", DBName: "app"}); err != nil {
		t.Fatal(err)
	}
	s.store.SetDatabaseStatus("pg", store.DBReady)
	return s, h, c, csrfOf(t, h, "/", c)
}

func TestPoolAndPITRRoutesNeedSessionAndCSRF(t *testing.T) {
	_, h, c, csrf := pgServer(t)
	for _, p := range []string{"/databases/pg/pool", "/databases/pg/pitr", "/databases/pg/pitr/restore"} {
		form := url.Values{"enabled": {"on"}, "target": {"2026-12-03T14:30:00-03:00"}}
		if w := do(h, "POST", p, form); w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/login" {
			t.Errorf("%s sem sessão: %d %s", p, w.Code, w.Header().Get("Location"))
		}
		if w := do(h, "POST", p, form, c); w.Code != http.StatusForbidden {
			t.Errorf("%s sem CSRF: %d", p, w.Code)
		}
		if w := do(h, "GET", p, nil, c); w.Code == http.StatusOK {
			t.Errorf("GET %s não pode mudar nada nem responder como ação: %d", p, w.Code)
		}
	}
	for _, p := range []string{"/api/v1/databases/pg/pool", "/api/v1/databases/pg/pool/secrets", "/api/v1/databases/pg/pitr"} {
		if w := do(h, "GET", p, nil); w.Code != http.StatusSeeOther && w.Code != http.StatusUnauthorized {
			t.Errorf("GET %s sem sessão: %d", p, w.Code)
		}
	}
	_ = csrf
}

func TestPoolAndPITRRefusals(t *testing.T) {
	s, h, c, csrf := pgServer(t)
	post := func(path string, v url.Values) string {
		v.Set("csrf", csrf)
		w := do(h, "POST", path, v, c)
		if w.Code != http.StatusSeeOther {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body.String())
		}
		loc, _ := url.QueryUnescape(w.Header().Get("Location"))
		return loc
	}
	// Hostile targets never reach pgbackrest: refused with a message, nothing created.
	before := len(s.store.ListDatabases())
	for _, bad := range []string{"agora", "2026-12-03T14:30:00", "2026-12-03T14:30:00Z; id", "$(reboot)", "2026-12-03T14:30:00Z\n--type=immediate", "'; DROP DATABASE app; --"} {
		if loc := post("/databases/pg/pitr/restore", url.Values{"target": {bad}}); !strings.Contains(loc, "Falha:") {
			t.Errorf("%q deveria falhar: %s", bad, loc)
		}
	}
	if len(s.store.ListDatabases()) != before {
		t.Error("nenhum banco pode ser criado")
	}
	// Replacing the database needs an explicit confirmation; a bad mode or name is refused.
	if loc := post("/databases/pg/pitr/restore", url.Values{"target": {"2026-12-03T14:30:00-03:00"}, "mode": {"replace"}}); !strings.Contains(loc, "confirme") {
		t.Errorf("replace sem confirmar: %s", loc)
	}
	if loc := post("/databases/pg/pitr/restore", url.Values{"target": {"2026-12-03T14:30:00-03:00"}, "mode": {"rm -rf"}}); !strings.Contains(loc, "modo inválido") {
		t.Errorf("modo: %s", loc)
	}
	if loc := post("/databases/pg/pitr/restore", url.Values{"target": {"2026-12-03T14:30:00-03:00"}, "new_name": {"A b;c"}}); !strings.Contains(loc, "nome do banco novo inválido") {
		t.Errorf("nome: %s", loc)
	}
	// Without a destination, or with a bad number, turning recovery on says why.
	if loc := post("/databases/pg/pitr", url.Values{"enabled": {"on"}}); !strings.Contains(loc, "destino S3") {
		t.Errorf("sem destino: %s", loc)
	}
	if loc := post("/databases/pg/pitr", url.Values{"enabled": {"on"}, "retention": {"muitos"}}); !strings.Contains(loc, "número") {
		t.Errorf("retenção: %s", loc)
	}
	if loc := post("/databases/pg/pitr", url.Values{"enabled": {"on"}, "destination": {"a b;c"}}); !strings.Contains(loc, "destino inválido") {
		t.Errorf("destino: %s", loc)
	}
	// A pooler is only for PostgreSQL and a database that exists.
	_ = s.store.CreateDatabase(store.Database{Name: "cache", Kind: "redis", Port: 6380})
	s.store.SetDatabaseStatus("cache", store.DBReady)
	if loc := post("/databases/cache/pool", url.Values{"enabled": {"on"}}); !strings.Contains(loc, "PostgreSQL") {
		t.Errorf("redis: %s", loc)
	}
	if loc := post("/databases/pg/pool", url.Values{"enabled": {"off"}}); !strings.Contains(loc, "não está ligado") {
		t.Errorf("desligar sem ligar: %s", loc)
	}
	if w := do(h, "POST", "/databases/nada/pool", url.Values{"csrf": {csrf}, "enabled": {"on"}}, c); w.Code != http.StatusNotFound {
		t.Errorf("banco inexistente: %d", w.Code)
	}

	// The reads show state and never the password.
	for _, p := range []string{"/api/v1/databases/pg/pool", "/api/v1/databases/pg/pitr"} {
		w := do(h, "GET", p, nil, c)
		if w.Code != http.StatusOK || strings.Contains(w.Body.String(), "senha-de-exemplo") {
			t.Errorf("%s: %d %s", p, w.Code, w.Body.String())
		}
	}
	if body := do(h, "GET", "/api/v1/databases/pg/pool", nil, c).Body.String(); !strings.Contains(body, `"possible":true`) || !strings.Contains(body, `"enabled":false`) {
		t.Errorf("pool: %s", body)
	}
}
