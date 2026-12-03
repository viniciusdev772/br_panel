package server

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

func TestAcceptsEncoding(t *testing.T) {
	for _, c := range []struct {
		header, coding string
		want           bool
	}{
		{"gzip, deflate, br", "br", true},
		{"gzip, deflate, br", "gzip", true},
		{"gzip", "br", false},
		{"", "gzip", false},
		{"br;q=0", "br", false},
		{"br; q=0.0, gzip", "br", false},
		{"br;q=0.5", "br", true},
		{"BR", "br", true},
		{"identity", "gzip", false},
	} {
		if got := acceptsEncoding(c.header, c.coding); got != c.want {
			t.Errorf("acceptsEncoding(%q, %q) = %v, want %v", c.header, c.coding, got, c.want)
		}
	}
}

func TestAppUIServesBrotli(t *testing.T) {
	js := strings.Repeat("console.log('brpanel');\n", 200)
	html := "<html><body>ola</body></html>"
	ui, err := loadAppUI(fstest.MapFS{
		"index.html":                    {Data: []byte(html)},
		"_next/static/chunks/a.js":      {Data: []byte(js)},
		"_next/static/chunks/a.js.br":   {Data: []byte("BR-BYTES")},
		"_next/static/chunks/big.js":    {Data: []byte(js)},
		"_next/static/chunks/big.js.br": {Data: []byte(js + js)}, // not smaller: must be ignored
	})
	if err != nil {
		t.Fatal(err)
	}
	h := ui.handler()
	get := func(path, ae string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", path, nil)
		if ae != "" {
			r.Header.Set("Accept-Encoding", ae)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}

	w := get("/app/_next/static/chunks/a.js", "gzip, br")
	if w.Header().Get("Content-Encoding") != "br" || w.Body.String() != "BR-BYTES" {
		t.Fatalf("br client: encoding %q body %q", w.Header().Get("Content-Encoding"), w.Body.String())
	}
	if w.Header().Get("Content-Type") != "text/javascript; charset=utf-8" || w.Header().Get("Vary") != "Accept-Encoding" {
		t.Errorf("headers: %v", w.Header())
	}
	if w := get("/app/_next/static/chunks/a.js", "gzip"); w.Header().Get("Content-Encoding") != "gzip" {
		t.Errorf("gzip-only client got %q", w.Header().Get("Content-Encoding"))
	}
	if w := get("/app/_next/static/chunks/a.js", ""); w.Header().Get("Content-Encoding") != "" || w.Body.String() != js {
		t.Errorf("plain client: encoding %q", w.Header().Get("Content-Encoding"))
	}
	if w := get("/app/_next/static/chunks/big.js", "br"); w.Header().Get("Content-Encoding") == "br" {
		t.Error("a .br that is not smaller must not be served")
	}
	// The pre-compressed file is not an asset of its own.
	if w := get("/app/_next/static/chunks/a.js.br", "br"); w.Code != http.StatusNotFound {
		t.Errorf("a.js.br: status %d, want 404", w.Code)
	}
	// Small HTML with no .br still works and keeps its CSP.
	if w := get("/app/", "br, gzip"); w.Code != 200 || w.Header().Get("Content-Security-Policy") == "" || !bytes.Contains(w.Body.Bytes(), []byte("ola")) && w.Header().Get("Content-Encoding") == "" {
		t.Errorf("index: %d %v", w.Code, w.Header())
	}
}
