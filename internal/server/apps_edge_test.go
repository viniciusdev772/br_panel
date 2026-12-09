package server

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/viniciusdev772/br_panel/internal/cli"
	"github.com/viniciusdev772/br_panel/internal/store"
)

func TestAppEdgeFormAPIAndProtection(t *testing.T) {
	s, h := newTestServer(t)
	cookie := setup(t, s, h, url.Values{"app_user": {"brapp"}})
	csrf := csrfOf(t, h, "/", cookie)

	if err := s.store.AddNode(store.Node{Name: "srv3", CertFP: "fp3", PublicIP: "192.0.2.30"}); err != nil {
		t.Fatal(err)
	}

	// State-changing routes reject requests without session and without CSRF.
	base := url.Values{
		"name": {"loja"}, "repo": {"https://github.com/exemplo/loja"}, "branch": {"main"},
		"start_cmd": {"node index.js"}, "domain": {"loja.example.com"}, "node": {"srv3"}, "edge": {"node"},
	}
	if w := do(h, "POST", "/apps", base); w.Code != http.StatusSeeOther && w.Code != http.StatusUnauthorized {
		t.Errorf("POST /apps sem sessão: status %d", w.Code)
	}
	if w := do(h, "POST", "/apps", base, cookie); w.Code != http.StatusForbidden {
		t.Errorf("POST /apps sem CSRF: status %d, quero 403", w.Code)
	}

	// Validation rejects invalid edge values and node edge without remote server or domain.
	for _, tc := range []struct {
		name, node, dom, edge string
	}{
		{"edge inválido", "srv3", "a.example.com", "invalido"},
		{"node sem servidor remoto", "", "a.example.com", "node"},
		{"node sem domínio", "srv3", "", "node"},
	} {
		f := url.Values{
			"csrf": {csrf}, "name": {"badapp"}, "repo": {"https://github.com/exemplo/loja"},
			"branch": {"main"}, "start_cmd": {"node index.js"},
			"node": {tc.node}, "domain": {tc.dom}, "edge": {tc.edge},
		}
		if w := do(h, "POST", "/apps", f, cookie); w.Code != http.StatusUnprocessableEntity {
			t.Errorf("%s: status %d, quero 422 (%s)", tc.name, w.Code, w.Body.String())
		}
	}

	// Creating a remote app with edge=node works and /api/apps* returns edge.
	createForm := url.Values{
		"csrf": {csrf}, "name": {"loja"}, "repo": {"https://github.com/exemplo/loja"},
		"branch": {"main"}, "start_cmd": {"node index.js"},
		"domain": {"loja.example.com"}, "node": {"srv3"}, "edge": {"node"},
	}
	if w := do(h, "POST", "/apps", createForm, cookie); w.Code != http.StatusSeeOther {
		t.Fatalf("POST /apps válido: status %d (%s)", w.Code, w.Body.String())
	}
	waitIdle(t, s, "loja")

	w := do(h, "GET", "/api/apps/loja", nil, cookie)
	if w.Code != http.StatusOK {
		t.Fatalf("GET /api/apps/loja: %d", w.Code)
	}
	var got cli.AppInfo
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Edge != store.EdgeNode || got.Node != "srv3" {
		t.Fatalf("/api/apps/loja: edge=%q node=%q", got.Edge, got.Node)
	}

	w = do(h, "GET", "/api/apps", nil, cookie)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"edge":"node"`) {
		t.Fatalf("/api/apps deveria incluir edge: %d %s", w.Code, w.Body.String())
	}

	// Edit without session / without CSRF is rejected.
	editForm := url.Values{
		"repo": {"https://github.com/exemplo/loja"}, "branch": {"main"},
		"start_cmd": {"node index.js"}, "domain": {"loja.example.com"}, "edge": {"panel"},
	}
	if w := do(h, "POST", "/apps/loja/edit", editForm); w.Code != http.StatusSeeOther && w.Code != http.StatusUnauthorized {
		t.Errorf("POST /apps/loja/edit sem sessão: status %d", w.Code)
	}
	if w := do(h, "POST", "/apps/loja/edit", editForm, cookie); w.Code != http.StatusForbidden {
		t.Errorf("POST /apps/loja/edit sem CSRF: status %d, quero 403", w.Code)
	}

	// Edit switching edge from node to panel persists.
	editForm.Set("csrf", csrf)
	if w := do(h, "POST", "/apps/loja/edit", editForm, cookie); w.Code != http.StatusSeeOther {
		t.Fatalf("POST /apps/loja/edit: status %d (%s)", w.Code, w.Body.String())
	}
	if a, ok := s.store.Get("loja"); !ok || a.Edge != store.EdgePanel {
		t.Fatalf("app após edit: %+v %v", a, ok)
	}
}
