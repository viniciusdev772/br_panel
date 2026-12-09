package node

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestProbeDetailCapsSnippetAndHidesHeaders(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Set-Cookie", "session=segredo-nunca-retornar")
		w.Header().Set("Authorization", "Bearer segredo")
		if r.URL.Path == "/health" {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("OK:" + strings.Repeat("x", MaxProbeSnippet+1024)))
			return
		}
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte("boom"))
	}))
	defer srv.Close()

	addr := strings.TrimPrefix(srv.URL, "http://")
	var nd net.Dialer

	rep := ProbeDetail(context.Background(), nd.DialContext, ProbeReq{Addr: addr, Path: "/health", Host: "loja.example.com"})
	if !rep.OK || rep.Status != http.StatusOK {
		t.Fatalf("ProbeDetail(/health) = %+v, quero OK/200", rep)
	}
	if len(rep.Snippet) != MaxProbeSnippet {
		t.Fatalf("snippet tamanho = %d, quero %d", len(rep.Snippet), MaxProbeSnippet)
	}
	if !strings.HasPrefix(rep.Snippet, "OK:") {
		t.Fatalf("snippet inesperado: %q", rep.Snippet[:16])
	}
	if strings.Contains(rep.Snippet, "segredo") {
		t.Fatal("cabeçalhos secretos não devem aparecer no snippet")
	}

	fail := ProbeDetail(context.Background(), nd.DialContext, ProbeReq{Addr: addr, Path: "/erro"})
	if fail.OK || fail.Status != http.StatusInternalServerError || fail.Snippet != "boom" {
		t.Fatalf("ProbeDetail(/erro) = %+v", fail)
	}

	// Public IPs must still be refused.
	pub := ProbeDetail(context.Background(), nd.DialContext, ProbeReq{Addr: "192.0.2.10:80", Path: "/"})
	if pub.OK || pub.Why == "" {
		t.Fatalf("ProbeDetail em IP público deveria ser recusado: %+v", pub)
	}
}
