package server

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// The server of a template install is checked like the one of an app, and what a template brings
// along that another server cannot serve yet is refused before anything is created.
func TestTemplateInstallOnOtherServer(t *testing.T) {
	s, h := newTestServer(t)
	c := setup(t, s, h, nil)
	csrf := csrfOf(t, h, "/templates", c)
	post := func(id string, v url.Values) (int, string) {
		v.Set("csrf", csrf)
		w := do(h, "POST", "/templates/"+id, v, c)
		return w.Code, w.Body.String()
	}
	if code, body := post("n8n", url.Values{"name": {"fluxos"}, "node": {"nao-existe"}}); code != http.StatusUnprocessableEntity || !strings.Contains(body, "não existe") {
		t.Errorf("servidor inexistente: %d %s", code, body)
	}
	if code, body := post("n8n", url.Values{"name": {"fluxos"}, "node": {"x;id"}}); code != http.StatusUnprocessableEntity || !strings.Contains(body, "servidor inválido") {
		t.Errorf("servidor com injeção: %d %s", code, body)
	}
	if s.store.CountApps() != 0 {
		t.Error("nenhuma app deveria ter sido criada")
	}
}
