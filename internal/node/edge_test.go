package node

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/viniciusdev772/br_panel/internal/nginx"
)

func TestPackagesOKAllowsEdgeAndRefusesMalicious(t *testing.T) {
	for _, names := range [][]string{
		{"nginx"},
		{"certbot"},
		{"nginx", "certbot"},
		{"postgresql", "nginx"},
	} {
		if err := PackagesOK(names); err != nil {
			t.Errorf("PackagesOK(%v) deveria valer: %v", names, err)
		}
	}
	for _, names := range [][]string{
		nil,
		{},
		{"-y"},
		{"--allow-unauthenticated"},
		{"-oDPkg::Options::=--force-confold"},
		{"nginx;id"},
		{"nginx", "curl"},
		{"nginx", "certbot", "postgresql", "redis-server", "pgbouncer"},
		{"../nginx"},
		{""},
	} {
		if PackagesOK(names) == nil {
			t.Errorf("PackagesOK(%v) deveria ser recusado", names)
		}
	}
}

func TestRemoteEdgeWire(t *testing.T) {
	var gotApply NginxApplyReq
	var gotRemove NginxRemoveReq
	var gotCert NginxCertReq
	var gotStatus NginxStatusReq

	mux := http.NewServeMux()
	mux.HandleFunc("POST "+PathNginxApply, func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&gotApply); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(Reply{Out: "reloaded\n"})
	})
	mux.HandleFunc("POST "+PathNginxRemove, func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&gotRemove); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(Reply{})
	})
	mux.HandleFunc("POST "+PathNginxCert, func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&gotCert); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(Reply{Out: "cert ok\n", OK: true})
	})
	mux.HandleFunc("POST "+PathNginxStatus, func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&gotStatus); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(NginxStatus{Nginx: true, Certbot: true, HasCert: true})
	})

	srv := httptest.NewServer(mux)
	defer srv.Close()
	addr := strings.TrimPrefix(srv.URL, "http://")
	rem := NewRemote("worker-1", func(ctx context.Context) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", addr)
	})

	var _ Edge = Local{}
	var _ Edge = rem

	ctx := context.Background()
	var log bytes.Buffer
	site := nginx.Site{Key: "loja", Domain: "loja.example.com", Upstream: "127.0.0.1:3000", RateLimit: 50, Gzip: true}
	if err := rem.NginxApply(ctx, &log, site); err != nil {
		t.Fatalf("NginxApply: %v", err)
	}
	if gotApply.Site.Domain != "loja.example.com" || gotApply.Site.Upstream != "127.0.0.1:3000" || gotApply.Site.RateLimit != 50 {
		t.Fatalf("apply recebido inesperado: %+v", gotApply)
	}
	if !strings.Contains(log.String(), "reloaded") {
		t.Fatalf("log sem saída do agente: %q", log.String())
	}

	issued, err := rem.NginxCert(ctx, &log, "loja.example.com", "ops@example.com")
	if err != nil || !issued {
		t.Fatalf("NginxCert: issued=%v err=%v", issued, err)
	}
	if gotCert.Domain != "loja.example.com" || gotCert.Email != "ops@example.com" {
		t.Fatalf("cert recebido inesperado: %+v", gotCert)
	}

	st, err := rem.NginxStatus(ctx, "loja.example.com")
	if err != nil || !st.Nginx || !st.Certbot || !st.HasCert {
		t.Fatalf("NginxStatus: %+v err=%v", st, err)
	}
	if gotStatus.Domain != "loja.example.com" {
		t.Fatalf("status domain recebido inesperado: %+v", gotStatus)
	}

	if err := rem.NginxRemove(ctx, &log, "loja"); err != nil {
		t.Fatalf("NginxRemove: %v", err)
	}
	if gotRemove.Key != "loja" {
		t.Fatalf("remove recebido inesperado: %+v", gotRemove)
	}
}
