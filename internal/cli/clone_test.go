package cli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestCLIAppCloneTestPromote(t *testing.T) {
	dir := t.TempDir()
	old := configDir
	configDir = func() (string, error) { return dir, nil }
	t.Cleanup(func() { configDir = old })

	var lastPath string
	var lastForm url.Values
	testOK := true

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lastPath = r.URL.Path
		_ = r.ParseForm()
		lastForm = r.PostForm
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/apps/loja/clone":
			http.Redirect(w, r, "/apps/loja-teste?msg="+url.QueryEscape("Clone loja-teste criado."), http.StatusSeeOther)
		case r.Method == http.MethodPost && r.URL.Path == "/apps/loja-teste/test":
			w.Header().Set("Content-Type", "application/json")
			if testOK {
				_ = json.NewEncoder(w).Encode(cloneTestReply{OK: true, Status: 200, DurationMS: 12, Path: "/health", Snippet: "ok"})
			} else {
				_ = json.NewEncoder(w).Encode(cloneTestReply{OK: false, Status: 503, DurationMS: 5, Path: "/health", Error: "/health respondeu 503"})
			}
		case r.Method == http.MethodPost && r.URL.Path == "/apps/loja-teste/promote":
			http.Redirect(w, r, "/apps/loja-teste?msg="+url.QueryEscape("Clone promovido."), http.StatusSeeOther)
		case r.Method == http.MethodGet && r.URL.Path == "/api/apps/loja-teste":
			_ = json.NewEncoder(w).Encode(AppInfo{Name: "loja-teste", Node: "srv2", ClonedFrom: "loja", Replicas: 1})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	if err := saveConfig(config{Server: srv.URL, Token: "brp_teste-clone"}); err != nil {
		t.Fatal(err)
	}

	// Missing --to is a usage error (exit 2).
	if code, _, _ := runReal(t, "", "apps", "clone", "loja"); code != 2 {
		t.Fatalf("apps clone sem --to: exit %d, quero 2", code)
	}

	if code, out, errs := runReal(t, "", "apps", "clone", "loja", "--to", "srv2", "--name", "loja-teste"); code != 0 {
		t.Fatalf("apps clone falhou (%d): %s%s", code, out, errs)
	}
	if lastPath != "/apps/loja/clone" || lastForm.Get("to") != "srv2" || lastForm.Get("name") != "loja-teste" {
		t.Fatalf("clone form inesperado: path=%s form=%v", lastPath, lastForm)
	}

	if code, out, errs := runReal(t, "", "apps", "test", "loja-teste"); code != 0 || !strings.Contains(out, "HTTP 200") {
		t.Fatalf("apps test ok falhou (%d): %s%s", code, out, errs)
	}

	testOK = false
	if code, _, errs := runReal(t, "", "apps", "test", "loja-teste"); code != 1 || !strings.Contains(errs, "503") {
		t.Fatalf("apps test com falha deveria sair 1 (%d): %s", code, errs)
	}

	if code, out, errs := runReal(t, "", "apps", "promote", "loja-teste"); code != 0 || !strings.Contains(out, "Clone promovido") {
		t.Fatalf("apps promote falhou (%d): %s%s", code, out, errs)
	}

	if code, out, errs := runReal(t, "", "apps", "show", "loja-teste"); code != 0 || !strings.Contains(out, "clonado de:") || !strings.Contains(out, "loja") {
		t.Fatalf("apps show deveria exibir clonado de (%d): %s%s", code, out, errs)
	}
}
