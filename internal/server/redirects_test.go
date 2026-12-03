package server

import (
	"net/http"
	"strings"
	"testing"
)

// The interface is the only one and lives at the root; the addresses of the classic pages and of the
// first builds (/app/…) keep working as redirects.
func TestOldAddressesRedirectToTheInterface(t *testing.T) {
	s, h := newTestServer(t)
	c := setup(t, s, h, nil)
	cases := map[string]string{
		"/app/":                        "/",
		"/app":                         "/",
		"/app/settings/docker/":        "/settings/docker/",
		"/app/apps/web/?msg=ok":        "/apps/web/?msg=ok",
		"/integrations":                "/settings/integrations/",
		"/integrations?msg=Salvo":      "/settings/integrations/?msg=Salvo",
		"/docker":                      "/settings/docker/",
		"/github":                      "/settings/github/",
		"/cli":                         "/settings/access/",
		"/apps/new":                    "/new/",
		"/ai":                          "/",
		"/apps/web/edit":               "/apps/web/#configuracoes",
		"/settings":                    "/settings/",
		"/apps/web":                    "/apps/web/",
		"/databases/new?kind=postgres": "/databases/new/?kind=postgres",
		"/templates/n8n":               "/templates/n8n/",
		// a decoded backslash would make "/\evil.example" (another site, for a browser)
		"/app/%5Cevil.example":      "/",
		"/app/%5C%5Cevil.example/x": "/",
	}
	for from, to := range cases {
		w := do(h, "GET", from, nil, c)
		if w.Code < 300 || w.Code > 308 || w.Header().Get("Location") != to {
			t.Errorf("%s: %d %q, queria %q", from, w.Code, w.Header().Get("Location"), to)
		}
	}
	// pages answer in place, with their own policy, for any name under the resource folders
	for _, p := range []string{"/", "/login/", "/new/", "/apps/qualquer/", "/databases/new/", "/databases/pg/", "/servers/", "/templates/n8n/", "/settings/integrations/"} {
		w := do(h, "GET", p, nil, c)
		if w.Code != http.StatusOK || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/html") || !strings.Contains(w.Header().Get("Content-Security-Policy"), "script-src 'self'") {
			t.Errorf("%s: %d %s", p, w.Code, w.Header().Get("Content-Type"))
		}
	}
	// an unknown page is the interface's own 404, an unknown file a plain one
	if w := do(h, "GET", "/nao-existe/", nil, c); w.Code != http.StatusNotFound || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/html") {
		t.Errorf("página inexistente: %d", w.Code)
	}
	if w := do(h, "GET", "/nao-existe.js", nil, c); w.Code != http.StatusNotFound || strings.HasPrefix(w.Header().Get("Content-Type"), "text/html") {
		t.Errorf("arquivo inexistente: %d", w.Code)
	}
}

// The pages are public (they only ask the protected API), but the API and the actions are not.
func TestPagesArePublicButDataIsNot(t *testing.T) {
	s, h := newTestServer(t)
	setup(t, s, h, nil)
	if w := do(h, "GET", "/apps/web/", nil); w.Code != http.StatusOK {
		t.Errorf("página sem sessão: %d", w.Code)
	}
	for _, p := range []string{"/api/v1/apps/web", "/api/apps", "/api/v1/settings", "/apps/web/log"} {
		if w := do(h, "GET", p, nil); w.Code != http.StatusSeeOther {
			t.Errorf("%s sem sessão: %d", p, w.Code)
		}
	}
}
