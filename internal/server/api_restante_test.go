package server

import (
	"encoding/json"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/viniciusdev772/br_panel/internal/cli"
)

var restanteRoutes = []string{"/api/v1/docker/settings", "/api/v1/docker/daemon", "/api/v1/github", "/api/v1/cli-catalog"}

func TestRestanteReadsRequireSession(t *testing.T) {
	s, h := newTestServer(t)
	setup(t, s, h, nil)
	for _, p := range restanteRoutes {
		if w := doJSON(h, "GET", p, nil, ""); w.Code != http.StatusUnauthorized && w.Code != http.StatusSeeOther {
			t.Errorf("%s sem sessão: %d", p, w.Code)
		}
	}
}

func TestAPIDockerSettings(t *testing.T) {
	s, h := newTestServer(t)
	c := setup(t, s, h, nil)
	set := s.settings()
	set.DockerKeepReleases, set.DockerPrune = "7", "daily"
	if err := s.applySettings(set); err != nil {
		t.Fatal(err)
	}
	w := doJSON(h, "GET", "/api/v1/docker/settings", nil, "", c)
	if w.Code != http.StatusOK {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	var v dockerSettingsView
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
		t.Fatal(err)
	}
	if v.KeepReleases != "7" || v.Prune != "daily" || v.Effective.KeepReleases != 7 || v.Effective.Socket == "" {
		t.Fatalf("valores: %+v", v)
	}
}

func TestAPIDockerDaemonPreview(t *testing.T) {
	s, h := newTestServer(t)
	c := setup(t, s, h, nil)
	s.dk.daemonPath = filepath.Join(t.TempDir(), "daemon.json") // missing file = empty config
	w := doJSON(h, "GET", "/api/v1/docker/daemon?mirror=1", nil, "", c)
	if w.Code != http.StatusOK {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	var v dockerDaemonPreview
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
		t.Fatal(err)
	}
	if v.Uptodate || len(v.Changes) == 0 || !strings.Contains(v.Text, "mirror.gcr.io") {
		t.Fatalf("prévia: %+v", v)
	}
	if _, err := filepath.Glob(s.dk.daemonPath); err != nil {
		t.Fatal(err)
	}
}

func TestAPIGitHubHasNoSecrets(t *testing.T) {
	s, h := newTestServer(t)
	c := setup(t, s, h, nil)
	withSecrets(t, s)
	w := doJSON(h, "GET", "/api/v1/github", nil, "", c)
	if w.Code != http.StatusOK {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	body := w.Body.String()
	for _, secret := range []string{testWebhook, pemBody, testCFToken} {
		if strings.Contains(body, secret) {
			t.Fatalf("segredo na resposta: %s", body)
		}
	}
	var v githubView
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
		t.Fatal(err)
	}
	if !v.AppEnabled || !v.WebhookEnabled || !v.HasCloudflare || v.InstallURL != "https://github.com/apps/meu-app/installations/new" {
		t.Fatalf("estado: %+v", v)
	}
}

func TestAPICLICatalog(t *testing.T) {
	s, h := newTestServer(t)
	c := setup(t, s, h, nil)
	w := doJSON(h, "GET", "/api/v1/cli-catalog", nil, "", c)
	if w.Code != http.StatusOK {
		t.Fatalf("%d", w.Code)
	}
	var v cliCatalogView
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, g := range v.Groups {
		n += len(g.Cmds)
	}
	if v.Count != len(cli.Catalog) || n != v.Count || v.Prompt != cli.Prompt {
		t.Fatalf("catálogo: count=%d cmds=%d", v.Count, n)
	}
}

// The actions the new screens use are the existing POST routes; they must answer JSON errors, not pages.
func TestDockerActionsAnswerJSON(t *testing.T) {
	s, h := newTestServer(t)
	c := setup(t, s, h, nil)
	csrf := sessionOf(t, h, c).CSRF
	w := doJSON(h, "POST", "/docker/registries", url.Values{"name": {"x"}, "server": {"ghcr.io"}}, csrf, c)
	if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), `"error"`) {
		t.Fatalf("registro sem usuário: %d %s", w.Code, w.Body.String())
	}
	if w := doJSON(h, "POST", "/docker/registries", url.Values{"name": {"x"}}, "", c); w.Code == http.StatusOK {
		t.Fatalf("sem CSRF deveria recusar: %d", w.Code)
	}
}
