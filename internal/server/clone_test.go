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

func TestAppCloneTestPromoteProtectionAndValidation(t *testing.T) {
	s, h := newTestServer(t)
	cookie := setup(t, s, h, url.Values{"app_user": {"brapp"}})
	csrf := csrfOf(t, h, "/", cookie)

	if err := s.store.AddNode(store.Node{Name: "srv2", CertFP: "fp2", PublicIP: "192.0.2.20"}); err != nil {
		t.Fatal(err)
	}
	orig := store.App{
		Name: "loja", Repo: "https://github.com/exemplo/loja", Branch: "main",
		Port: 3100, Domain: "loja.example.com", Runtime: store.RuntimeDocker,
		Docker: store.DockerSpec{Source: "image", Image: "nginx:1.27", ContainerPort: 80},
	}
	if err := s.store.Create(orig); err != nil {
		t.Fatal(err)
	}
	clone := store.App{
		Name: "loja-teste", Repo: orig.Repo, Branch: "main",
		Port: 3100, Node: "srv2", ClonedFrom: "loja", Runtime: store.RuntimeDocker,
		Docker: orig.Docker,
	}
	if err := s.store.Create(clone); err != nil {
		t.Fatal(err)
	}

	// /api/apps* returns cloned_from.
	w := do(h, "GET", "/api/apps/loja-teste", nil, cookie)
	if w.Code != http.StatusOK {
		t.Fatalf("GET /api/apps/loja-teste: %d", w.Code)
	}
	var info cli.AppInfo
	if err := json.Unmarshal(w.Body.Bytes(), &info); err != nil || info.ClonedFrom != "loja" {
		t.Fatalf("/api/apps/loja-teste: %+v err=%v", info, err)
	}
	w = do(h, "GET", "/api/apps", nil, cookie)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"cloned_from":"loja"`) {
		t.Fatalf("/api/apps sem cloned_from: %d %s", w.Code, w.Body.String())
	}

	// Every state-changing route requires session and CSRF.
	for _, tc := range []struct {
		path string
		form url.Values
	}{
		{"/apps/loja/clone", url.Values{"to": {"srv2"}, "name": {"loja-c2"}}},
		{"/apps/loja-teste/test", url.Values{}},
		{"/apps/loja-teste/promote", url.Values{}},
	} {
		if w := do(h, "POST", tc.path, tc.form); w.Code != http.StatusSeeOther && w.Code != http.StatusUnauthorized {
			t.Errorf("POST %s sem sessão: status %d", tc.path, w.Code)
		}
		if w := do(h, "POST", tc.path, tc.form, cookie); w.Code != http.StatusForbidden {
			t.Errorf("POST %s sem CSRF: status %d, quero 403", tc.path, w.Code)
		}
	}

	// Validation on /apps/{name}/clone: invalid name, invalid server, same destination as origin.
	for _, tc := range []struct {
		desc     string
		to, name string
	}{
		{"nome inválido com ..", "srv2", "../ruim"},
		{"nome inválido começando com dígito", "srv2", "1clone"},
		{"servidor inválido", "../srv", "loja-c2"},
		{"destino igual à origem (local)", "local", "loja-c2"},
		{"destino vazio", "", "loja-c2"},
	} {
		f := url.Values{"csrf": {csrf}, "to": {tc.to}, "name": {tc.name}}
		if w := do(h, "POST", "/apps/loja/clone", f, cookie); w.Code != http.StatusUnprocessableEntity {
			t.Errorf("clone (%s): status %d, quero 422 (%s)", tc.desc, w.Code, w.Body.String())
		}
	}

	// Promoting a non-clone returns 422.
	if w := do(h, "POST", "/apps/loja/promote", url.Values{"csrf": {csrf}}, cookie); w.Code != http.StatusUnprocessableEntity {
		t.Errorf("promote em app comum: status %d, quero 422", w.Code)
	}
}
