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
	body := do(h, "GET", "/apps/new?runtime=docker&source=compose", nil, c).Body.String()
	for _, want := range []string{`name="compose_inline"`, `name="compose_file"`, `name="compose_service"`, `name="compose_port"`} {
		if !strings.Contains(body, want) {
			t.Errorf("o formulário compose não tem %s", want)
		}
	}
	if strings.Contains(body, `name="replicas"`) || strings.Contains(body, `name="autoscale"`) || strings.Contains(body, `name="strategy"`) {
		t.Error("compose não tem réplicas, autoscale nem estratégia")
	}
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
	page := do(h, "GET", "/apps/pilha", nil, c)
	if page.Code != http.StatusOK || !strings.Contains(page.Body.String(), "Docker Compose") || !strings.Contains(page.Body.String(), `name="service"`) {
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
