package nginx

import (
	"strings"
	"testing"
)

// A domain that serves another port of the app (an S3 API) goes to that port, streams bodies and
// never asks for the site password: SDKs sign their requests and cannot answer basic auth.
func TestExtraDomainServesAnotherPort(t *testing.T) {
	site := Site{Key: "minio", Domain: "minio.exemplo.com", Upstream: "127.0.0.1:20000",
		Upstreams: []string{"127.0.0.1:20000"}, RateLimit: 10, Gzip: true,
		Users:  []string{"ana:$2a$10$abc"},
		Extras: []Extra{{Domain: "s3.exemplo.com", Upstream: "127.0.0.1:20001"}}}
	out := renderVhost(site, testEnv("/acme", true))
	main, api, ok := strings.Cut(out, "server_name s3.exemplo.com;")
	if !ok {
		t.Fatalf("faltou o domínio da API:\n%s", out)
	}
	if !strings.Contains(main, "proxy_pass http://127.0.0.1:20000;") || !strings.Contains(main, "auth_basic \"Acesso restrito\"") {
		t.Errorf("o domínio principal mudou:\n%s", main)
	}
	for _, want := range []string{"proxy_pass http://127.0.0.1:20001;", "client_max_body_size 0;", "proxy_request_buffering off;", "proxy_buffering off;", "proxy_set_header Host $http_host;"} {
		if !strings.Contains(api, want) {
			t.Errorf("a API ficou sem %q:\n%s", want, api)
		}
	}
	for _, bad := range []string{"auth_basic \"", "limit_req ", "gzip on", "127.0.0.1:20000"} {
		if strings.Contains(api, bad) {
			t.Errorf("a API não deveria ter %q:\n%s", bad, api)
		}
	}
}
