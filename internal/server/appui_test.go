package server

import (
	"crypto/sha256"
	"encoding/base64"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/viniciusdev772/br_panel/web"
)

func TestHTMLCSPHashesInlineScripts(t *testing.T) {
	html := `<html><head><script src="/_next/a.js" async=""></script><script>self.__next_f.push([0])</script>` +
		`<script id="_R_">x()</script><script>self.__next_f.push([0])</script></head></html>`
	csp := htmlCSP([]byte(html))
	for _, body := range []string{"self.__next_f.push([0])", "x()"} {
		sum := sha256.Sum256([]byte(body))
		want := "'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"
		if strings.Count(csp, want) != 1 {
			t.Errorf("CSP sem (ou repetindo) o hash de %q: %s", body, csp)
		}
	}
	if strings.Contains(csp, "unsafe-inline") || strings.Contains(csp, "unsafe-eval") {
		t.Fatalf("CSP afrouxada: %s", csp)
	}
	if !strings.Contains(csp, "frame-ancestors 'none'") || !strings.Contains(csp, "base-uri 'none'") {
		t.Fatalf("CSP perdeu proteções: %s", csp)
	}
	if got := htmlCSP([]byte("<p>sem script</p>")); !strings.Contains(got, "script-src 'self';") {
		t.Fatalf("sem scripts inline: %s", got)
	}
}

// TestAriaPressStyleStillInBundle guards the one allowed <style> hash: the embedded build must still
// create exactly that text (attribute name and rule), or the hash no longer matches.
func TestAriaPressStyleStillInBundle(t *testing.T) {
	if got := ariaPressHash; got != "'sha256-38RhXrc7EdReTKsOm23ZPOCUgniTUUcjky8QOOrQx6o='" {
		t.Fatalf("hash mudou: %s", got)
	}
	found := false
	_ = fs.WalkDir(web.App, "app/_next/static/chunks", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".js") {
			return err
		}
		b, _ := fs.ReadFile(web.App, p)
		if strings.Contains(string(b), `"data-react-aria-pressable"`) && strings.Contains(string(b), "touch-action: pan-x pan-y pinch-zoom;") {
			found = true
		}
		return nil
	})
	if !found {
		t.Fatal("o estilo do usePress do React Aria mudou: confira o hash permitido em appui.go com o navegador")
	}
}

func testAppUI(t *testing.T) *appUI {
	t.Helper()
	ui, err := loadAppUI(fstest.MapFS{
		"index.html":                         {Data: []byte("<html>inicio<script>a()</script></html>")},
		"login/index.html":                   {Data: []byte("<html>login</html>")},
		"login/index.txt":                    {Data: []byte("0:rsc")},
		"apps/_/index.html":                  {Data: []byte("<html>app</html>")},
		"apps/_/logs/index.html":             {Data: []byte("<html>logs</html>")},
		"404.html":                           {Data: []byte("<html>não encontrado</html>")},
		"_next/static/chunks/abc.js":         {Data: []byte("console.log(1)")},
		"_next/static/chunks/abc.css":        {Data: []byte("body{}")},
		"theme.js":                           {Data: []byte("void 0")},
		"_next/static/media/font.woff2":      {Data: []byte("font")},
		"servers/index.html":                 {Data: []byte("<html>servidores</html>")},
		"templates/_/index.html":             {Data: []byte("<html>modelo</html>")},
		"databases/_/index.html":             {Data: []byte("<html>banco</html>")},
		"databases/_/backups/index.html":     {Data: []byte("<html>backups</html>")},
		"projects/_/index.html":              {Data: []byte("<html>projeto</html>")},
		"__next.!KHBhbmVsKQ.__PAGE__.txt":    {Data: []byte("0:rsc")},
		"_not-found/index.html":              {Data: []byte("<html>nf</html>")},
		"_next/static/build/_ssgManifest.js": {Data: []byte("self.__SSG=1")},
	})
	if err != nil {
		t.Fatal(err)
	}
	return ui
}

func TestAppUIResolve(t *testing.T) {
	ui := testAppUI(t)
	cases := map[string]string{
		"":                           "index.html",
		"login":                      "login/index.html",
		"login/":                     "login/index.html",
		"login/index.txt":            "login/index.txt",
		"apps/meu-site":              "apps/_/index.html",
		"apps/meu-site/":             "apps/_/index.html",
		"apps/meu-site/logs":         "apps/_/logs/index.html",
		"apps/meu-site/nada":         "",
		"databases/pg/backups/":      "databases/_/backups/index.html",
		"projects/loja":              "projects/_/index.html",
		"projects/loja/":             "projects/_/index.html",
		"projects/loja/nada":         "",
		"servers":                    "servers/index.html",
		"_next/static/chunks/abc.js": "_next/static/chunks/abc.js",
		"_next/static/chunks/zzz.js": "",
		"../../etc/passwd":           "",
		"apps/../../index.html":      "index.html",
		"nada":                       "",
	}
	for in, want := range cases {
		if got := ui.resolve(in); got != want {
			t.Errorf("resolve(%q) = %q, quer %q", in, got, want)
		}
	}
}

// A build without the projects page (the interface not rebuilt yet) answers its 404 page.
func TestAppUIWithoutProjectsPage(t *testing.T) {
	ui, err := loadAppUI(fstest.MapFS{
		"index.html": {Data: []byte("<html>inicio</html>")},
		"404.html":   {Data: []byte("<html>não encontrado</html>")},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := ui.resolve("projects/loja/"); got != "" {
		t.Errorf("resolve = %q", got)
	}
	w := httptest.NewRecorder()
	ui.handler().ServeHTTP(w, httptest.NewRequest("GET", "/projects/loja/", nil))
	if w.Code != http.StatusNotFound || !strings.Contains(w.Body.String(), "não encontrado") {
		t.Errorf("%d %s", w.Code, w.Body.String())
	}
}

func TestAppUIHandler(t *testing.T) {
	h := testAppUI(t).handler()
	get := func(path string, hdr ...string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", path, nil)
		for i := 0; i+1 < len(hdr); i += 2 {
			r.Header.Set(hdr[i], hdr[i+1])
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}

	w := get("/")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "inicio") {
		t.Fatalf("início: %d %s", w.Code, w.Body.String())
	}
	sum := sha256.Sum256([]byte("a()"))
	if csp := w.Header().Get("Content-Security-Policy"); !strings.Contains(csp, base64.StdEncoding.EncodeToString(sum[:])) {
		t.Fatalf("CSP da página sem o hash do script: %s", csp)
	}
	if w.Header().Get("Cache-Control") != "no-cache" {
		t.Fatalf("HTML não pode ficar em cache sem validar: %s", w.Header().Get("Cache-Control"))
	}
	if w := get("/", "If-None-Match", w.Header().Get("ETag")); w.Code != http.StatusNotModified {
		t.Fatalf("ETag: %d", w.Code)
	}

	w = get("/apps/meu-site/")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "app") {
		t.Fatalf("página por nome: %d %s", w.Code, w.Body.String())
	}

	w = get("/_next/static/chunks/abc.js", "Accept-Encoding", "gzip")
	if w.Code != http.StatusOK || !strings.Contains(w.Header().Get("Cache-Control"), "immutable") {
		t.Fatalf("chunk: %d %s", w.Code, w.Header().Get("Cache-Control"))
	}

	if w := get("/login/index.txt"); w.Header().Get("Content-Type") != "text/x-component" {
		t.Fatalf("payload RSC: %s", w.Header().Get("Content-Type"))
	}

	if w := get("/_next/static/chunks/zzz.js"); w.Code != http.StatusNotFound || strings.Contains(w.Body.String(), "não encontrado") {
		t.Fatalf("chunk inexistente deve ser 404 simples: %d %s", w.Code, w.Body.String())
	}
	w = get("/pagina-que-nao-existe")
	if w.Code != http.StatusNotFound || !strings.Contains(w.Body.String(), "não encontrado") {
		t.Fatalf("página inexistente: %d %s", w.Code, w.Body.String())
	}
}

func TestAppUIServedBeforeSetup(t *testing.T) {
	_, h := newTestServer(t)
	// The new interface must load before setup, so it can show its own setup screen.
	w := do(h, "GET", "/setup/", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("/setup/ antes do setup: %d %s", w.Code, w.Header().Get("Location"))
	}
	if csp := w.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "'sha256-") {
		t.Fatalf("a página embutida deveria ter a CSP com hashes: %s", csp)
	}
}
