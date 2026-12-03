package server

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/viniciusdev772/br_panel/internal/store"
)

func TestDatabaseMoveRoute(t *testing.T) {
	s, h := newTestServer(t)
	c := setup(t, s, h, nil)
	addTestNode(t, s, "srv2")
	csrf := csrfOf(t, h, "/databases/new", c)
	if err := s.store.CreateDatabase(store.Database{Name: "cache", Kind: "redis", Port: 6380, Password: "p"}); err != nil {
		t.Fatal(err)
	}

	// Protected like every state change: no session, no CSRF.
	if w := doJSON(h, "POST", "/databases/cache/move", url.Values{"node": {"srv2"}}, ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("sem sessão: %d", w.Code)
	}
	if w := doJSON(h, "POST", "/databases/cache/move", url.Values{"node": {"srv2"}}, "errado", c); w.Code != http.StatusForbidden {
		t.Fatalf("sem CSRF: %d", w.Code)
	}
	// Only a form post moves: a GET finds nothing.
	if w := do(h, "GET", "/databases/cache/move", nil, c); w.Code == http.StatusOK && strings.Contains(w.Body.String(), "iniciada") {
		t.Error("GET não pode mover")
	}

	for name, c2 := range map[string]struct {
		path  string
		form  url.Values
		wants string
	}{
		"servidor vazio":          {"/databases/cache/move", url.Values{"node": {""}}, "inválido"},
		"servidor com injeção":    {"/databases/cache/move", url.Values{"node": {"srv2;id"}}, "inválido"},
		"nome do banco inválido":  {"/databases/..%2Fx/move", url.Values{"node": {"srv2"}}, ""},
		"banco ainda provisiona":  {"/databases/cache/move", url.Values{"node": {"srv2"}}, "pronto"},
		"servidor que não existe": {"/databases/cache/move", url.Values{"node": {"nada"}}, ""},
	} {
		res := decodeResult(t, doJSON(h, "POST", c2.path, c2.form, csrf, c))
		if c2.wants != "" && !strings.Contains(res.Message+res.Error, c2.wants) {
			t.Errorf("%s: %+v (queria %q)", name, res, c2.wants)
		}
		if res.OK && c2.wants != "" {
			t.Errorf("%s: não deveria ter começado", name)
		}
	}
	if d, _ := s.store.GetDatabase("cache"); d.Node != "" || d.Port != 6380 {
		t.Errorf("nenhuma recusa pode mexer no banco: %+v", d)
	}
}

func TestWaitDeployReportsTheOutcome(t *testing.T) {
	s, _ := newTestServer(t)
	for name, good := range map[string]bool{"ok": true, "ruim": false} {
		if err := s.store.Create(store.App{Name: name, Repo: "https://example.com/r.git", Branch: "main", Port: 3200 + len(name)}); err != nil {
			t.Fatal(err)
		}
		s.store.BeginDeploy(name)
		s.store.FinishDeploy(name, good)
	}
	if err := s.waitDeploy(context.Background(), "ok"); err != nil {
		t.Errorf("deploy ok: %v", err)
	}
	if err := s.waitDeploy(context.Background(), "ruim"); err == nil || !strings.Contains(err.Error(), "falhou") {
		t.Errorf("deploy falho: %v", err)
	}
	if err := s.waitDeploy(context.Background(), "sumiu"); err == nil {
		t.Error("app inexistente")
	}
}
