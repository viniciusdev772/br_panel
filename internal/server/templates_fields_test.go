package server

import (
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/viniciusdev772/br_panel/internal/store"
)

func TestTemplateFieldsAndCredentials(t *testing.T) {
	s, h, c, _ := dbDockerServer(t)
	csrf := csrfOf(t, h, "/templates", c)
	if err := s.store.CreateDatabase(store.Database{Name: "loja", Kind: "postgres", Port: 5433, Username: "postgres", Password: "pw", DBName: "app"}); err != nil {
		t.Fatal(err)
	}
	if err := s.store.CreateDatabase(store.Database{Name: "cache", Kind: "redis", Port: 6380, Password: "pw"}); err != nil {
		t.Fatal(err)
	}

	// The catalog has search and category chips; the form asks the template's questions.
	var cat tplCatalog
	if err := json.Unmarshal(do(h, "GET", "/api/v1/templates", nil, c).Body.Bytes(), &cat); err != nil || len(cat.Categories) == 0 {
		t.Fatalf("catálogo sem categorias: %v", err)
	}
	for _, tv := range cat.Templates {
		if tv.ID != "pgweb" {
			continue
		}
		names := map[string]bool{}
		for _, f := range tv.Fields {
			names[f.Name] = true
			if f.Name == "field_PGWEB_DATABASE_URL" && (!slices.Contains(f.Options, "loja") || slices.Contains(f.Options, "cache")) {
				t.Errorf("pgweb deve oferecer o banco postgres e não o redis: %v", f.Options)
			}
		}
		for _, want := range []string{"field_PGWEB_AUTH_USER", "field_PGWEB_AUTH_PASS", "field_PGWEB_DATABASE_URL"} {
			if !names[want] {
				t.Errorf("pgweb sem a pergunta %s", want)
			}
		}
	}

	// Refusals: a domain the app needs, a database that does not exist or has the wrong kind,
	// a password too short.
	for name, tc := range map[string]struct {
		id string
		v  url.Values
	}{
		"ghost sem domínio":       {"ghost", url.Values{"name": {"blog"}}},
		"vaultwarden sem domínio": {"vaultwarden", url.Values{"name": {"cofre"}}},
		"banco inexistente":       {"pgweb", url.Values{"name": {"pgw"}, "field_PGWEB_DATABASE_URL": {"nada"}}},
		"banco de outro tipo":     {"pgweb", url.Values{"name": {"pgw"}, "field_PGWEB_DATABASE_URL": {"cache"}}},
		"senha curta":             {"grafana", url.Values{"name": {"graf"}, "field_GF_SECURITY_ADMIN_PASSWORD": {"curta"}}},
		"valor com cifrão":        {"grafana", url.Values{"name": {"graf"}, "field_GF_SECURITY_ADMIN_USER": {"a$HOME"}}},
	} {
		if r := tplPost(t, h, c, csrf, tc.id, tc.v); r.Code != http.StatusUnprocessableEntity {
			t.Errorf("%s: %d", name, r.Code)
		}
	}
	if s.store.CountApps() != 0 {
		t.Fatalf("instalações recusadas criaram %d apps", s.store.CountApps())
	}

	// Answers become variables; a browser form with the box unchecked writes false.
	if r := tplPost(t, h, c, csrf, "pgweb", url.Values{"name": {"pgw"}, "field_PGWEB_AUTH_USER": {"ana"}, "field_PGWEB_DATABASE_URL": {"loja"}}); r.Code != http.StatusSeeOther {
		t.Fatalf("pgweb: %d %s", r.Code, r.Body)
	}
	a, _ := s.store.Get("pgw")
	if !strings.Contains(a.Env, "PGWEB_AUTH_USER=ana") || !strings.Contains(a.Env, "PGWEB_DATABASE_URL=${{loja.URL}}?sslmode=disable") || !strings.Contains(a.Env, "PGWEB_AUTH_PASS=") {
		t.Errorf("pgweb env:\n%s", a.Env)
	}
	if r := tplPost(t, h, c, csrf, "vaultwarden", url.Values{"name": {"cofre"}, "domain": {"senhas.example.com"}, "fields_form": {"1"}}); r.Code != http.StatusSeeOther {
		t.Fatalf("vaultwarden: %d %s", r.Code, r.Body)
	}
	if v, _ := s.store.Get("cofre"); !strings.Contains(v.Env, "SIGNUPS_ALLOWED=false") {
		t.Errorf("caixa desmarcada não virou false:\n%s", v.Env)
	}

	// The app page shows the login read from the app's variables.
	if r := tplPost(t, h, c, csrf, "grafana", url.Values{"name": {"graf"}, "field_GF_SECURITY_ADMIN_PASSWORD": {"senha-de-exemplo"}}); r.Code != http.StatusSeeOther {
		t.Fatalf("grafana: %d %s", r.Code, r.Body)
	}
	page := do(h, "GET", "/api/v1/apps/graf", nil, c).Body.String()
	if strings.Contains(page, "senha-de-exemplo") || !strings.Contains(page, `"admin"`) || !strings.Contains(do(h, "GET", "/api/v1/apps/graf/secrets", nil, c).Body.String(), "senha-de-exemplo") {
		t.Error("a página da app não mostra o login")
	}

	// The CLI answers with --field and lists the questions.
	if code, out, errs := runCLI(t, s, "", "templates", "show", "grafana"); code != 0 || !strings.Contains(out, "GF_SECURITY_ADMIN_USER") || !strings.Contains(out, "--field") {
		t.Errorf("templates show: %d %q %q", code, out, errs)
	}
	if code, out, errs := runCLI(t, s, "", "templates", "install", "grafana", "--name", "graf2", "--field", "GF_SECURITY_ADMIN_USER=bia"); code != 0 || !strings.Contains(out, "OK:") {
		t.Errorf("install --field: %d %q %q", code, out, errs)
	}
	if g, _ := s.store.Get("graf2"); !strings.Contains(g.Env, "GF_SECURITY_ADMIN_USER=bia") {
		t.Errorf("--field não chegou:\n%s", g.Env)
	}
	if code, _, _ := runCLI(t, s, "", "templates", "install", "grafana", "--name", "graf3", "--field", "semigual"); code == 0 {
		t.Error("--field sem = aceito")
	}
	for _, n := range []string{"pgw", "cofre", "graf", "graf2"} {
		waitIdle(t, s, n)
	}
}
