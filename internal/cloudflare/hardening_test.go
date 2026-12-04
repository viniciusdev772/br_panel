package cloudflare

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// The zone and record ids come from the API response and go into request paths: an id that is not
// a plain token (a path, a query) must be refused before any write is sent.
func TestIdsFromTheResponseAreChecked(t *testing.T) {
	for _, tc := range []struct{ name, zone, rec string }{
		{"zona com caminho", "../../accounts/x", "r1"},
		{"zona com consulta", "z1?x=1", "r1"},
		{"zona vazia", "", "r1"},
		{"registro com caminho", "z1", "../../../user/tokens"},
		{"registro com barra", "z1", "r1/x"},
		{"registro longo", "z1", strings.Repeat("a", 65)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var writes atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					writes.Add(1)
				}
				reply := func(v any) {
					b, _ := json.Marshal(v)
					_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": json.RawMessage(b)})
				}
				if r.URL.Path == "/zones" {
					reply([]map[string]string{{"id": tc.zone}})
					return
				}
				reply([]record{{ID: tc.rec, Type: "A", Name: "app.example.com", Content: "9.9.9.9"}})
			}))
			defer srv.Close()
			c := &Client{Token: "tok", Base: srv.URL}
			if _, err := c.EnsureA(context.Background(), "app.example.com", "1.2.3.4"); err == nil {
				t.Error("EnsureA accepted a hostile id")
			}
			if _, err := c.Upsert(context.Background(), DNSRecord{Type: "A", Name: "app.example.com", Value: "1.2.3.4"}); err == nil {
				t.Error("Upsert accepted a hostile id")
			}
			if n := writes.Load(); n != 0 {
				t.Errorf("%d write(s) sent with a hostile id", n)
			}
		})
	}
}

// The default client must not follow a redirect: X-Auth-Key is not dropped by net/http when the
// host changes, so the Global API Key would go wherever the redirect points.
func TestDefaultClientDoesNotFollowRedirects(t *testing.T) {
	var hits atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
	}))
	defer other.Close()
	target := strings.Replace(other.URL, "127.0.0.1", "localhost", 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target+r.URL.Path, http.StatusTemporaryRedirect)
	}))
	defer srv.Close()
	c := &Client{Email: "a@example.com", Token: strings.Repeat("a", 37), Base: srv.URL}
	if err := c.Check(context.Background()); err == nil {
		t.Error("a redirect was taken as an answer")
	}
	if hits.Load() != 0 {
		t.Errorf("the redirect was followed %d time(s)", hits.Load())
	}
}
