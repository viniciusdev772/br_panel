package cli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestCLIAppEdgeFlags(t *testing.T) {
	dir := t.TempDir()
	old := configDir
	configDir = func() (string, error) { return dir, nil }
	t.Cleanup(func() { configDir = old })

	var postedPath string
	var postedForm url.Values
	app := AppInfo{
		Name: "loja", Repo: "https://github.com/exemplo/loja", Branch: "main",
		Domain: "loja.example.com", Node: "srv3", Edge: "node", Replicas: 1,
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/apps/loja":
			_ = json.NewEncoder(w).Encode(app)
		case r.Method == http.MethodPost && (r.URL.Path == "/apps" || r.URL.Path == "/apps/loja/edit"):
			_ = r.ParseForm()
			postedPath = r.URL.Path
			postedForm = r.PostForm
			http.Redirect(w, r, "/apps/loja?msg=ok", http.StatusSeeOther)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	if err := saveConfig(config{Server: srv.URL, Token: "brp_teste-edge"}); err != nil {
		t.Fatal(err)
	}

	if code, out, errs := runReal(t, "", "apps", "create", "--repo", "https://github.com/exemplo/loja", "--name", "loja", "--domain", "loja.example.com", "--node", "srv3", "--edge", "node"); code != 0 {
		t.Fatalf("apps create --edge node falhou (%d): %s%s", code, out, errs)
	}
	if postedPath != "/apps" || postedForm.Get("edge") != "node" || postedForm.Get("node") != "srv3" {
		t.Fatalf("form de create inesperado: path=%s form=%v", postedPath, postedForm)
	}

	if code, out, errs := runReal(t, "", "apps", "set", "loja", "--edge", "panel"); code != 0 {
		t.Fatalf("apps set --edge panel falhou (%d): %s%s", code, out, errs)
	}
	if postedPath != "/apps/loja/edit" || postedForm.Get("edge") != "panel" {
		t.Fatalf("form de set inesperado: path=%s form=%v", postedPath, postedForm)
	}

	code, out, errs := runReal(t, "", "apps", "show", "loja")
	if code != 0 || !strings.Contains(out, "borda:") || !strings.Contains(out, "node") {
		t.Fatalf("apps show deveria exibir borda (%d):\n%s%s", code, out, errs)
	}
}
