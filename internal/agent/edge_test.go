package agent

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/viniciusdev772/br_panel/internal/nginx"
	"github.com/viniciusdev772/br_panel/internal/node"
	"github.com/viniciusdev772/br_panel/internal/validate"
)

// fakeEdge embeds recorder and implements node.Edge without running nginx or certbot.
type fakeEdge struct {
	recorder
	mu      sync.Mutex
	applied []nginx.Site
	removed []string
	certs   [][2]string
	status  node.NginxStatus
}

func (f *fakeEdge) NginxApply(_ context.Context, log io.Writer, site nginx.Site) error {
	f.mu.Lock()
	f.applied = append(f.applied, site)
	f.mu.Unlock()
	_, _ = io.WriteString(log, "applied "+site.Key+"\n")
	return nil
}

func (f *fakeEdge) NginxRemove(_ context.Context, log io.Writer, key string) error {
	f.mu.Lock()
	f.removed = append(f.removed, key)
	f.mu.Unlock()
	_, _ = io.WriteString(log, "removed "+key+"\n")
	return nil
}

func (f *fakeEdge) NginxCert(_ context.Context, log io.Writer, domain, email string) (bool, error) {
	f.mu.Lock()
	f.certs = append(f.certs, [2]string{domain, email})
	f.mu.Unlock()
	_, _ = io.WriteString(log, "cert "+domain+"\n")
	return true, nil
}

func (f *fakeEdge) NginxStatus(_ context.Context, domain string) (node.NginxStatus, error) {
	f.mu.Lock()
	st := f.status
	f.mu.Unlock()
	if domain != "" {
		st.HasCert = true
	}
	return st, nil
}

func TestEdgeRoutesHappyPath(t *testing.T) {
	fe := &fakeEdge{status: node.NginxStatus{Nginx: true, Certbot: true}}
	r := pipeRemote(t, Handler(fe, Policy{Roots: []string{t.TempDir()}}))
	ctx := context.Background()

	hash, err := nginx.HashPassword("segredo-123")
	if err != nil {
		t.Fatal(err)
	}
	site := nginx.Site{
		Key:         "loja",
		Domain:      "loja.example.com",
		Upstream:    "127.0.0.1:3000",
		Upstreams:   []string{"127.0.0.1:3000", "10.77.0.3:3001"},
		MaxBody:     "50m",
		RateLimit:   100,
		Gzip:        true,
		ReadTimeout: 120,
		Extras: []nginx.Extra{
			{Domain: "www.loja.example.com", To: "loja.example.com", Permanent: true},
			{Domain: "api.loja.example.com", Upstream: "127.0.0.1:4000"},
		},
		Users:       []string{"admin:" + hash},
		Maintenance: &nginx.Maintenance{Title: "Manutenção", Text: "Voltamos logo."},
	}

	var log bytes.Buffer
	if err := r.NginxApply(ctx, &log, site); err != nil {
		t.Fatalf("NginxApply: %v", err)
	}
	if len(fe.applied) != 1 || fe.applied[0].Domain != "loja.example.com" {
		t.Fatalf("applied inesperado: %+v", fe.applied)
	}

	issued, err := r.NginxCert(ctx, &log, "loja.example.com", "ops@example.com")
	if err != nil || !issued {
		t.Fatalf("NginxCert: issued=%v err=%v", issued, err)
	}
	if len(fe.certs) != 1 || fe.certs[0] != [2]string{"loja.example.com", "ops@example.com"} {
		t.Fatalf("certs inesperado: %+v", fe.certs)
	}

	st, err := r.NginxStatus(ctx, "loja.example.com")
	if err != nil || !st.Nginx || !st.Certbot || !st.HasCert {
		t.Fatalf("NginxStatus: %+v err=%v", st, err)
	}

	if err := r.NginxRemove(ctx, &log, "loja"); err != nil {
		t.Fatalf("NginxRemove: %v", err)
	}
	if len(fe.removed) != 1 || fe.removed[0] != "loja" {
		t.Fatalf("removed inesperado: %+v", fe.removed)
	}
}

func TestEdgeRoutesRefuseMaliciousInput(t *testing.T) {
	fe := &fakeEdge{}
	h := Handler(fe, Policy{Roots: []string{t.TempDir()}})
	r := pipeRemote(t, h)
	ctx := context.Background()

	valid := func() nginx.Site {
		return nginx.Site{
			Key:      "loja",
			Domain:   "loja.example.com",
			Upstream: "127.0.0.1:3000",
		}
	}

	badSites := []struct {
		name string
		mod  func(*nginx.Site)
	}{
		{"key com ..", func(s *nginx.Site) { s.Key = "../etc/cron" }},
		{"key com barra", func(s *nginx.Site) { s.Key = "a/b" }},
		{"key com ponto e virgula", func(s *nginx.Site) { s.Key = "loja;rm" }},
		{"key _panel proibida no agente", func(s *nginx.Site) { s.Key = "_panel" }},
		{"dominio vazio", func(s *nginx.Site) { s.Domain = "" }},
		{"dominio com espaco", func(s *nginx.Site) { s.Domain = "loja.example.com evil.example.com" }},
		{"dominio com quebra de linha", func(s *nginx.Site) { s.Domain = "loja.example.com\ninclude /etc/passwd;" }},
		{"dominio com ponto e virgula", func(s *nginx.Site) { s.Domain = "loja.example.com;return 200;" }},
		{"dominio com chaves", func(s *nginx.Site) { s.Domain = "loja.example.com{}" }},
		{"upstream fora da faixa publica", func(s *nginx.Site) { s.Upstream = "192.0.2.10:3000" }},
		{"upstream metadados nuvem", func(s *nginx.Site) { s.Upstream = "169.254.169.254:80" }},
		{"upstream 0.0.0.0", func(s *nginx.Site) { s.Upstream = "0.0.0.0:3000" }},
		{"upstream fora da sub-rede wg", func(s *nginx.Site) { s.Upstream = "10.78.0.2:3000" }},
		{"upstream hostname", func(s *nginx.Site) { s.Upstream = "localhost:3000" }},
		{"upstream porta baixa", func(s *nginx.Site) { s.Upstream = "127.0.0.1:22" }},
		{"upstream porta fora do limite", func(s *nginx.Site) { s.Upstream = "127.0.0.1:70000" }},
		{"upstream com quebra de linha", func(s *nginx.Site) { s.Upstream = "127.0.0.1:3000;\nproxy_pass http://192.0.2.1;" }},
		{"upstreams slice com IP fora da faixa", func(s *nginx.Site) { s.Upstreams = []string{"127.0.0.1:3000", "192.0.2.55:3001"} }},
		{"rate limit negativo", func(s *nginx.Site) { s.RateLimit = -1 }},
		{"rate limit acima do maximo", func(s *nginx.Site) { s.RateLimit = validate.MaxRateRPS + 1 }},
		{"read timeout baixo demais", func(s *nginx.Site) { s.ReadTimeout = 5 }},
		{"read timeout alto demais", func(s *nginx.Site) { s.ReadTimeout = validate.MaxReadTimeout + 1 }},
		{"max body com diretiva", func(s *nginx.Site) { s.MaxBody = "10m; include /etc/passwd" }},
		{"max body acima do limite", func(s *nginx.Site) { s.MaxBody = "99999m" }},
		{"max body unidade invalida", func(s *nginx.Site) { s.MaxBody = "10g" }},
		{"extra com dominio com espaco", func(s *nginx.Site) { s.Extras = []nginx.Extra{{Domain: "a b.example.com"}} }},
		{"extra com destino malicioso", func(s *nginx.Site) { s.Extras = []nginx.Extra{{Domain: "sub.example.com", To: "evil.com;\n}"}} }},
		{"extra com upstream fora da faixa", func(s *nginx.Site) { s.Extras = []nginx.Extra{{Domain: "api.example.com", Upstream: "192.0.2.9:8080"}} }},
		{"extra com destino e upstream juntos", func(s *nginx.Site) {
			s.Extras = []nginx.Extra{{Domain: "api.example.com", To: "loja.example.com", Upstream: "127.0.0.1:8080"}}
		}},
		{"usuario com quebra de linha", func(s *nginx.Site) {
			s.Users = []string{"admin:$2y$10$abcdefghijklmnopqrstuvABCDEFGHIJKLMNOPQRSTUVWXYZ01234\nroot:x"}
		}},
		{"usuario sem hash bcrypt", func(s *nginx.Site) { s.Users = []string{"admin:plain;text"} }},
		{"manutencao com NUL", func(s *nginx.Site) { s.Maintenance = &nginx.Maintenance{Title: "ok\x00", Text: "x"} }},
	}

	for _, tc := range badSites {
		s := valid()
		tc.mod(&s)
		var log bytes.Buffer
		if err := r.NginxApply(ctx, &log, s); err == nil {
			t.Errorf("NginxApply(%s) deveria ser recusado", tc.name)
		}
	}

	for _, key := range []string{"", "../etc/nginx", "a/b", "loja;id", "loja\nx", "_panel", "loja{}"} {
		var log bytes.Buffer
		if err := r.NginxRemove(ctx, &log, key); err == nil {
			t.Errorf("NginxRemove(%q) deveria ser recusado", key)
		}
	}

	badCerts := [][2]string{
		{"", "ops@example.com"},
		{"loja.example.com evil.com", "ops@example.com"},
		{"loja.example.com;id", "ops@example.com"},
		{"loja.example.com\n", "ops@example.com"},
		{"../etc", "ops@example.com"},
		{"loja.example.com", ""},
		{"loja.example.com", "-m@example.com"},
		{"loja.example.com", "ops@example.com;id"},
		{"loja.example.com", "ops@example.com\n--pre-hook=id"},
		{"loja.example.com", "ops@example.com{}"},
	}
	for _, tc := range badCerts {
		var log bytes.Buffer
		if _, err := r.NginxCert(ctx, &log, tc[0], tc[1]); err == nil {
			t.Errorf("NginxCert(%q, %q) deveria ser recusado", tc[0], tc[1])
		}
	}

	for _, dom := range []string{"../etc", "a b.example.com", "x.example.com;id", "x.example.com\n"} {
		if _, err := r.NginxStatus(ctx, dom); err == nil {
			t.Errorf("NginxStatus(%q) deveria ser recusado", dom)
		}
	}

	// Unknown JSON fields (attempting to smuggle free-form nginx directives) must be refused.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, node.PathNginxApply, strings.NewReader(`{"site":{"key":"loja","domain":"loja.example.com","upstream":"127.0.0.1:3000","raw_directive":"include /etc/passwd;"}}`))
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Errorf("campo desconhecido em NginxApply: status %d, esperava 403", rec.Code)
	}

	if len(fe.applied) != 0 || len(fe.removed) != 0 || len(fe.certs) != 0 {
		t.Fatalf("nenhuma entrada maliciosa deveria alcançar o node.Edge: applied=%d removed=%d certs=%d", len(fe.applied), len(fe.removed), len(fe.certs))
	}
}
