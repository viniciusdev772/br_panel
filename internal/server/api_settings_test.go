package server

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

const (
	testAIKey    = "sk-ai-chave-secreta-de-teste"
	testCFToken  = "cf-token-secreto-de-teste-0123456789"
	testWebhook  = "segredo-do-webhook-de-teste-1234"
	settingsPath = "/api/v1/settings"
)

// pemKey is a real (throw-away) RSA key: settings validation parses it. pemBody is a line of its
// base64 that must never appear in a response.
var pemKey, pemBody = func() (string, string) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(err)
	}
	b := string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}))
	return b, strings.Split(b, "\n")[2]
}()

// withSecrets stores every kind of secret the settings hold, bypassing the form.
func withSecrets(t *testing.T, s *Server) {
	t.Helper()
	set := s.settings()
	set.AIKey, set.AIModel = testAIKey, "modelo-de-teste"
	set.CloudflareToken, set.CloudflareEmail = testCFToken, "cf@example.com"
	set.GitHubAppID, set.GitHubKey, set.GitHubWebhookSecret, set.GitHubAppSlug = "12345", pemKey, testWebhook, "meu-app"
	set.PublicIP, set.AppUser, set.NodeVersion, set.ClusterPort = "192.0.2.10", "", "22", "7555"
	set.NginxDir, set.AcmeRoot, set.CertDir, set.UnitDir, set.DBUser = "/tmp/n", "/tmp/a", "/tmp/c", "/tmp/u", "dbtest"
	if err := s.applySettings(set); err != nil {
		t.Fatal(err)
	}
}

func TestAPISettingsRequiresSession(t *testing.T) {
	s, h := newTestServer(t)
	setup(t, s, h, nil)
	if w := doJSON(h, "GET", settingsPath, nil, ""); w.Code == http.StatusOK {
		t.Fatalf("sem sessão deveria recusar: %d", w.Code)
	}
}

func TestAPISettingsHasNoSecrets(t *testing.T) {
	s, h := newTestServer(t)
	c := setup(t, s, h, nil)
	withSecrets(t, s)
	w := doJSON(h, "GET", settingsPath, nil, "", c)
	if w.Code != http.StatusOK {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	body := w.Body.String()
	for _, secret := range []string{testAIKey, testCFToken, pemBody, "BEGIN RSA", testWebhook, s.settings().AdminHash} {
		if secret != "" && strings.Contains(body, secret) {
			t.Errorf("segredo vazou no JSON: %q", secret)
		}
	}
	var v settingsView
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
		t.Fatal(err)
	}
	if !v.AI.HasKey || !v.Cloudflare.HasToken || !v.GitHub.HasKey || !v.GitHub.HasWebhookSecret {
		t.Errorf("flags has_* deveriam estar ligadas: %+v", v)
	}
	if v.GitHub.AppID != "12345" || v.Cloudflare.Email != "cf@example.com" || v.AI.Model != "modelo-de-teste" || v.ClusterPort != "7555" || v.PublicIP != "192.0.2.10" {
		t.Errorf("valores não secretos errados: %+v", v)
	}
	if v.GitHub.InstallURL != "https://github.com/apps/meu-app/installations/new" || len(v.Checks) == 0 {
		t.Errorf("estado do GitHub ou verificações ausentes: %+v", v)
	}
}

// uiForm is what the new Settings screen posts: every non-secret field taken from the GET, with
// only the section being edited replaced (see frontend/src/app/(panel)/settings/data.ts).
func uiForm(v settingsView, over map[string]string) url.Values {
	f := url.Values{
		"panel_domain": {v.PanelDomain}, "acme_email": {v.AcmeEmail}, "public_ip": {v.PublicIP}, "app_user": {v.AppUser},
		"node_version": {v.NodeVersion}, "nginx_dir": {v.NginxDir}, "acme_root": {v.AcmeRoot}, "cert_dir": {v.CertDir},
		"unit_dir": {v.UnitDir}, "db_user": {v.DBUser}, "cluster_port": {v.ClusterPort},
		"cloudflare_email": {v.Cloudflare.Email}, "github_app_id": {v.GitHub.AppID},
	}
	for k, val := range over {
		f.Set(k, val)
	}
	return f
}

func TestSettingsScreenPostLosesNothing(t *testing.T) {
	s, h := newTestServer(t)
	c := setup(t, s, h, nil)
	withSecrets(t, s)
	csrf := sessionOf(t, h, c).CSRF
	before := s.settings()

	get := func() settingsView {
		var v settingsView
		w := doJSON(h, "GET", settingsPath, nil, "", c)
		if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	post := func(over map[string]string) {
		t.Helper()
		if w := doJSON(h, "POST", "/settings", uiForm(get(), over), csrf, c); w.Code != http.StatusOK {
			t.Fatalf("POST /settings: %d %s", w.Code, w.Body.String())
		}
	}

	// A save that changes nothing must leave every stored value as it was.
	post(nil)
	if after := s.settings(); after != before {
		t.Fatalf("salvar sem mudar apagou algo:\nantes  %+v\ndepois %+v", before, after)
	}

	// Each section changes only its own fields.
	post(map[string]string{"ai_format": "chat", "ai_base_url": "https://api.example.com/v1", "ai_model": "outro-modelo"})
	got := s.settings()
	if got.AIModel != "outro-modelo" || got.AIKey != testAIKey || got.CloudflareToken != testCFToken || got.GitHubKey != pemKey || got.GitHubWebhookSecret != testWebhook {
		t.Fatalf("IA mudou outras coisas: %+v", got)
	}

	post(map[string]string{"current_password": testPassword, "new_password": "outra-senha-bem-longa-9", "new_password2": "outra-senha-bem-longa-9"})
	got = s.settings()
	if got.AdminHash == before.AdminHash || got.AIKey != testAIKey || got.GitHubAppID != "12345" || got.NginxDir != "/tmp/n" || got.ClusterPort != "7555" {
		t.Fatalf("troca de senha mudou outras coisas: %+v", got)
	}
}
