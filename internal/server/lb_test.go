package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/viniciusdev772/br_panel/internal/deploy"
	"github.com/viniciusdev772/br_panel/internal/nginx"
	"github.com/viniciusdev772/br_panel/internal/node"
	"github.com/viniciusdev772/br_panel/internal/store"
)

type fakeLBEdgeNode struct {
	node.Local
	name    string
	applied []nginx.Site
	removed []string
}

func (f *fakeLBEdgeNode) Name() string { return f.name }

func (f *fakeLBEdgeNode) NginxStatus(context.Context, string) (node.NginxStatus, error) {
	return node.NginxStatus{Nginx: true, Certbot: true}, nil
}

func (f *fakeLBEdgeNode) NginxApply(_ context.Context, _ io.Writer, site nginx.Site) error {
	f.applied = append(f.applied, site)
	return nil
}

func (f *fakeLBEdgeNode) NginxRemove(_ context.Context, _ io.Writer, key string) error {
	f.removed = append(f.removed, key)
	return nil
}

func (f *fakeLBEdgeNode) NginxCert(_ context.Context, _ io.Writer, _, _ string) (bool, error) {
	return false, nil
}

func TestLBRoutesProtectionValidationAndAPI(t *testing.T) {
	s, h := newTestServer(t)
	cookie := setup(t, s, h, url.Values{"app_user": {"brapp"}})
	csrf := csrfOf(t, h, "/", cookie)

	for _, n := range []struct{ name, ip string }{
		{"srv1", "192.0.2.10"},
		{"srv2", "192.0.2.20"},
	} {
		if err := s.store.AddNode(store.Node{Name: n.name, CertFP: "fp-" + n.name, PublicIP: n.ip}); err != nil {
			t.Fatal(err)
		}
	}
	edges := map[string]*fakeLBEdgeNode{
		"srv1": {name: "srv1"},
		"srv2": {name: "srv2"},
	}
	s.dep.Servers = func(name string) node.Node {
		if e, ok := edges[name]; ok {
			return e
		}
		return nil
	}
	dnsRecords := map[string][]string{}
	s.dep.SetDNS = func(_ context.Context, domain string, ips, _ []string) (string, []string, error) {
		dnsRecords[domain] = slices.Clone(ips)
		return "atualizado", nil, nil
	}
	s.dep.ListDNS = func(_ context.Context, domain string) ([]string, error) {
		return slices.Clone(dnsRecords[domain]), nil
	}

	for _, a := range []store.App{
		{Name: "api", Repo: "https://github.com/exemplo/api", Branch: "main", Port: 3100, Domain: "api.example.com", Node: "srv1", Edge: store.EdgeNode, Runtime: store.RuntimeDocker},
		{Name: "api-srv2", Repo: "https://github.com/exemplo/api", Branch: "main", Port: 3100, Node: "srv2", Edge: store.EdgeNode, ClonedFrom: "api", Runtime: store.RuntimeDocker},
		{Name: "api-same", Repo: "https://github.com/exemplo/api", Branch: "main", Port: 3200, Node: "srv1", Edge: store.EdgeNode, ClonedFrom: "api", Runtime: store.RuntimeDocker},
		{Name: "other", Repo: "https://github.com/exemplo/other", Branch: "main", Port: 3300, Domain: "other.example.com", Node: "srv2", Edge: store.EdgeNode, Runtime: store.RuntimeDocker},
	} {
		if err := s.store.Create(a); err != nil {
			t.Fatal(err)
		}
	}

	// Unauthenticated requests are rejected.
	for _, tc := range []struct {
		method, path string
		form         url.Values
	}{
		{"GET", "/api/lb", nil},
		{"GET", "/api/lb/api.example.com", nil},
		{"POST", "/lb/api.example.com/add", url.Values{"app": {"api-srv2"}}},
		{"POST", "/lb/api.example.com/remove", url.Values{"app": {"api-srv2"}}},
	} {
		if w := do(h, tc.method, tc.path, tc.form); w.Code != http.StatusSeeOther && w.Code != http.StatusUnauthorized {
			t.Errorf("%s %s sem sessão: status %d", tc.method, tc.path, w.Code)
		}
	}

	// POST without CSRF returns 403.
	for _, path := range []string{"/lb/api.example.com/add", "/lb/api.example.com/remove"} {
		if w := do(h, "POST", path, url.Values{"app": {"api-srv2"}}, cookie); w.Code != http.StatusForbidden {
			t.Errorf("POST %s sem CSRF: status %d, quero 403", path, w.Code)
		}
	}

	// Validation rejections: invalid domain, non-clone app, same server.
	for _, tc := range []struct {
		desc   string
		domain string
		app    string
	}{
		{"domínio inválido", "nao-eh-dominio", "api-srv2"},
		{"app inválida", "api.example.com", "../ruim"},
		{"app não é clone do líder", "api.example.com", "other"},
		{"mesmo servidor do líder", "api.example.com", "api-same"},
	} {
		f := url.Values{"csrf": {csrf}, "app": {tc.app}}
		if w := do(h, "POST", "/lb/"+tc.domain+"/add", f, cookie); w.Code != http.StatusUnprocessableEntity {
			t.Errorf("%s: status %d, quero 422 (%s)", tc.desc, w.Code, w.Body.String())
		}
	}

	// Valid add redirects with confirmation message.
	w := do(h, "POST", "/lb/api.example.com/add", url.Values{"csrf": {csrf}, "app": {"api-srv2"}}, cookie)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("POST /lb/api.example.com/add válido: status %d (%s)", w.Code, w.Body.String())
	}

	// GET /api/lb and GET /api/lb/{domain} return members, IPs, health state and live DNS A records.
	w = do(h, "GET", "/api/lb", nil, cookie)
	if w.Code != http.StatusOK {
		t.Fatalf("GET /api/lb: %d", w.Code)
	}
	var list []deploy.LBGroupStatus
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil || len(list) != 1 || list[0].Domain != "api.example.com" {
		t.Fatalf("GET /api/lb: %+v err=%v", list, err)
	}

	w = do(h, "GET", "/api/lb/api.example.com", nil, cookie)
	if w.Code != http.StatusOK {
		t.Fatalf("GET /api/lb/api.example.com: %d", w.Code)
	}
	var st deploy.LBGroupStatus
	if err := json.Unmarshal(w.Body.Bytes(), &st); err != nil {
		t.Fatalf("decode /api/lb/api.example.com: %v", err)
	}
	if len(st.Members) != 2 || !st.DNSConfigured || !slices.Equal(st.DNSRecords, []string{"192.0.2.10", "192.0.2.20"}) {
		t.Errorf("estado inesperado: %+v", st)
	}
	if st.Members[0].PublicIP != "192.0.2.10" || st.Members[1].PublicIP != "192.0.2.20" || !st.Members[1].Healthy || !st.Members[1].InDNS {
		t.Errorf("membros inesperados: %+v", st.Members)
	}

	// Unknown LB domain returns 404; invalid domain returns 400.
	if w := do(h, "GET", "/api/lb/missing.example.com", nil, cookie); w.Code != http.StatusNotFound {
		t.Errorf("GET /api/lb/missing.example.com: %d, quero 404", w.Code)
	}
	if w := do(h, "GET", "/api/lb/invalido", nil, cookie); w.Code != http.StatusBadRequest {
		t.Errorf("GET /api/lb/invalido: %d, quero 400", w.Code)
	}

	// Removing leader while clone remains fails with 422.
	if w := do(h, "POST", "/lb/api.example.com/remove", url.Values{"csrf": {csrf}, "app": {"api"}}, cookie); w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "líder") {
		t.Errorf("remover líder: status %d (%s)", w.Code, w.Body.String())
	}

	// Removing clone succeeds.
	if w := do(h, "POST", "/lb/api.example.com/remove", url.Values{"csrf": {csrf}, "app": {"api-srv2"}}, cookie); w.Code != http.StatusSeeOther {
		t.Fatalf("POST /lb/api.example.com/remove clone: status %d (%s)", w.Code, w.Body.String())
	}
}
