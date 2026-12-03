package server

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/viniciusdev772/br_panel/internal/store"
)

func TestServerDockerInstallGuards(t *testing.T) {
	s, h, c, csrf := sshPanel(t)
	if err := s.store.AddNode(store.Node{Name: "srv9", CertFP: "fp9"}); err != nil {
		t.Fatal(err)
	}
	p := "/servers/srv9/docker-install"
	if w := doJSON(h, "POST", p, url.Values{}, ""); w.Code != http.StatusUnauthorized {
		t.Errorf("sem sessão: %d", w.Code)
	}
	if w := doJSON(h, "POST", p, url.Values{}, "errado", c); w.Code != http.StatusForbidden {
		t.Errorf("sem CSRF: %d", w.Code)
	}
	if w := doJSON(h, "GET", p, nil, csrf, c); w.Code == http.StatusOK || w.Code == http.StatusSeeOther {
		t.Errorf("GET não pode instalar: %d", w.Code)
	}
	for _, n := range []string{"naoexiste", "x;rm", "local"} {
		if w := doJSON(h, "POST", "/servers/"+n+"/docker-install", url.Values{}, csrf, c); w.Code != http.StatusNotFound {
			t.Errorf("%q: %d %s", n, w.Code, w.Body.String())
		}
	}
	w := doJSON(h, "POST", p, url.Values{}, csrf, c)
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "sem contato") {
		t.Errorf("sem contato: %d %s", w.Code, w.Body.String())
	}
}

func TestAPIServerDocker(t *testing.T) {
	s, h, c, csrf := sshPanel(t)
	if err := s.store.AddNode(store.Node{Name: "srv9", CertFP: "fp9"}); err != nil {
		t.Fatal(err)
	}
	if w := doJSON(h, "GET", "/api/v1/servers/srv9/docker", nil, ""); w.Code != http.StatusUnauthorized {
		t.Errorf("sem sessão: %d", w.Code)
	}
	if w := doJSON(h, "GET", "/api/v1/servers/nada/docker", nil, csrf, c); w.Code != http.StatusNotFound {
		t.Errorf("inexistente: %d", w.Code)
	}
	w := doJSON(h, "GET", "/api/v1/servers/srv9/docker", nil, csrf, c)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"contact":false`) {
		t.Errorf("sem contato: %d %s", w.Code, w.Body.String())
	}
}
