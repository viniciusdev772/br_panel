package server

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestComposeFormAndCreate(t *testing.T) {
	s, h := newTestServer(t)
	c := setup(t, s, h, nil)
	csrf := csrfOf(t, h, "/apps/new", c)
	form := func(extra url.Values) url.Values {
		f := url.Values{"csrf": {csrf}, "runtime": {"docker"}, "docker_form": {"1"}, "docker_source": {"compose"}, "name": {"pilha"},
			"compose_inline": {"services:\n  web:\n    image: nginx:1.27\n    ports: ['80']\n"}}
		for k, v := range extra {
			f[k] = v
		}
		return f
	}
	if w := do(h, "POST", "/apps", form(url.Values{"autoscale": {"on"}}), c); w.Code != http.StatusUnprocessableEntity {
		t.Errorf("autoscale em compose: %d", w.Code)
	}
	if w := do(h, "POST", "/apps", form(url.Values{"compose_service": {"a b"}}), c); w.Code != http.StatusUnprocessableEntity {
		t.Errorf("serviço inválido: %d", w.Code)
	}
	if len(s.store.List()) != 0 {
		t.Fatal("nada deveria ter sido criado")
	}
	w := do(h, "POST", "/apps", form(url.Values{"replicas": {"4"}, "domain": {"pilha.example.com"}}), c)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("criar: %d %s", w.Code, w.Body.String())
	}
	waitIdle(t, s, "pilha")
	a, ok := s.store.Get("pilha")
	if !ok || a.Docker.Source != "compose" || a.Replicas != 1 || a.Docker.Strategy != "recreate" || a.Docker.ComposeInline == "" {
		t.Fatalf("app = %+v", a)
	}
	page := do(h, "GET", "/api/v1/apps/pilha", nil, c)
	if page.Code != http.StatusOK || !strings.Contains(page.Body.String(), "compose") {
		t.Fatalf("página do app: %d", page.Code)
	}
	// Editing keeps the file and takes the new port.
	edit := do(h, "POST", "/apps/pilha/edit", url.Values{"csrf": {csrf}, "docker_form": {"1"}, "compose_port": {"80"}, "domain": {"pilha.example.com"}}, c)
	if edit.Code != http.StatusSeeOther {
		t.Fatalf("editar: %d %s", edit.Code, edit.Body.String())
	}
	if a, _ = s.store.Get("pilha"); a.Docker.ComposePort != 80 || a.Docker.ComposeInline == "" {
		t.Fatalf("depois de editar: %+v", a.Docker)
	}
}
