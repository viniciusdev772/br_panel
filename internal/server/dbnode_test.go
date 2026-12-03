package server

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/viniciusdev772/br_panel/internal/cli"
	"github.com/viniciusdev772/br_panel/internal/store"
)

func TestDatabaseServerField(t *testing.T) {
	s, h := newTestServer(t)
	c := setup(t, s, h, nil)
	addTestNode(t, s, "srv2")
	csrf := csrfOf(t, h, "/databases/new", c)
	post := func(extra url.Values) *httptest.ResponseRecorder {
		f := url.Values{"csrf": {csrf}, "kind": {"redis"}, "name": {"cache"}}
		for k, v := range extra {
			f[k] = v
		}
		return do(h, "POST", "/databases", f, c)
	}
	for name, c := range map[string]struct {
		extra url.Values
		want  string
	}{
		"servidor inexistente":     {url.Values{"node": {"srv9"}}, "não existe"},
		"servidor com injeção":     {url.Values{"node": {"srv2;rm -rf /"}}, "inválido"},
		"servidor sem WireGuard":   {url.Values{"node": {"srv2"}}, "rede privada"},
		"docker em outro servidor": {url.Values{"node": {"srv2"}, "runtime": {"docker"}}, "Docker"},
	} {
		resp := post(c.extra)
		if resp.Code != http.StatusUnprocessableEntity || !strings.Contains(resp.Body.String(), c.want) {
			t.Errorf("%s: %d (queria %q)", name, resp.Code, c.want)
		}
	}
	if len(s.store.ListDatabases()) != 0 {
		t.Fatal("nenhuma recusa pode criar banco")
	}

	// Once the server is in the private network the database is registered there, and its screen,
	// the API and the CLI listing say where it runs and at which address.
	ip, err := s.store.AssignWGIP("srv2")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.store.SetNodeWGKey("srv2", base64.StdEncoding.EncodeToString(make([]byte, 32))); err != nil {
		t.Fatal(err)
	}
	set := s.settings()
	set.DBUser = "brdb"
	if err := s.applySettings(set); err != nil {
		t.Fatal(err)
	}
	if mg := post(url.Values{"node": {"srv2"}, "kind": {"mongodb"}}); mg.Code != http.StatusUnprocessableEntity {
		t.Errorf("MongoDB em outro servidor: %d", mg.Code)
	}
	if resp := post(url.Values{"node": {"srv2"}}); resp.Code != http.StatusSeeOther {
		t.Fatalf("criar no srv2: %d", resp.Code)
	}
	d, ok := s.store.GetDatabase("cache")
	if !ok || d.Node != "srv2" || d.Public || d.Port == 0 {
		t.Fatalf("banco: %+v", d)
	}
	// The server has no tunnel in this test: provisioning fails saying so, and never touches this machine.
	deadline := time.Now().Add(10 * time.Second)
	for d.Status == store.DBProvisioning && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
		d, _ = s.store.GetDatabase("cache")
	}
	if d.Status != store.DBFailed {
		t.Errorf("sem túnel o banco deveria falhar: %q", d.Status)
	}
	if log := do(h, "GET", "/databases/cache/log?kind=setup", nil, c).Body.String(); !strings.Contains(log, "sem contato") {
		t.Errorf("o log deveria dizer que o servidor está sem contato:\n%s", log)
	}

	var det dbDetail
	if err := json.Unmarshal(doJSON(h, "GET", "/api/v1/databases/cache", nil, "", c).Body.Bytes(), &det); err != nil || det.Node != "srv2" || det.Host != ip || det.State != "unknown" {
		t.Fatalf("detalhe: %+v %v", det, err)
	}
	var list []cli.DBInfo
	if err := json.Unmarshal(doJSON(h, "GET", "/api/databases", nil, "", c).Body.Bytes(), &list); err != nil || len(list) != 1 || list[0].Node != "srv2" {
		t.Fatalf("lista: %+v %v", list, err)
	}
	var kinds kindsResponse
	if err := json.Unmarshal(doJSON(h, "GET", "/api/v1/databases/kinds", nil, "", c).Body.Bytes(), &kinds); err != nil {
		t.Fatal(err)
	}
	for _, k := range kinds.Kinds {
		if k.Remote != (k.Kind != "mongodb") {
			t.Errorf("%s: remote=%v", k.Kind, k.Remote)
		}
	}

	// The server of a database does not change afterwards, whatever the action.
	csrf = csrfOf(t, h, "/databases/cache", c)
	w := do(h, "POST", "/databases/cache/schedule", url.Values{"csrf": {csrf}, "schedule": {"daily"}, "node": {"local"}}, c)
	if loc := w.Header().Get("Location"); w.Code != http.StatusSeeOther || !strings.Contains(loc, "n%C3%A3o+muda") {
		t.Errorf("mudar de servidor: %d %s", w.Code, loc)
	}
	if g, _ := s.store.GetDatabase("cache"); g.BackupSchedule != "off" {
		t.Errorf("a ação recusada não pode ter efeito: %q", g.BackupSchedule)
	}
	w = do(h, "POST", "/databases/cache/schedule", url.Values{"csrf": {csrf}, "schedule": {"daily"}, "node": {"srv2"}}, c)
	if loc := w.Header().Get("Location"); strings.Contains(loc, "Falha") {
		t.Errorf("repetir o mesmo servidor é aceito: %s", loc)
	}
}
