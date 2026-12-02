package server

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/viniciusdev772/br_panel/internal/store"
)

// MinIO gets a console domain and an API domain: the API port is published on loopback right
// after the app's block and its domain points there.
func TestTemplateInstallMinioWithAPIDomain(t *testing.T) {
	s, h, c, _ := dbDockerServer(t)
	csrf := csrfOf(t, h, "/templates", c)

	page := do(h, "GET", "/templates/minio", nil, c).Body.String()
	for _, want := range []string{`name="domain_api"`, "Domínio do console", "API S3", "porta 9000 do contêiner"} {
		if !strings.Contains(page, want) {
			t.Errorf("formulário do MinIO sem %q", want)
		}
	}

	// The API domain needs the console domain, and both must differ.
	if r := tplPost(t, h, c, csrf, "minio", url.Values{"name": {"s3a"}, "domain_api": {"s3.example.com"}}); r.Code != http.StatusUnprocessableEntity || !strings.Contains(r.Body, "domínio principal") {
		t.Errorf("API sem domínio principal: %d", r.Code)
	}
	if r := tplPost(t, h, c, csrf, "minio", url.Values{"name": {"s3b"}, "domain": {"m.example.com"}, "domain_api": {"m.example.com"}}); r.Code != http.StatusUnprocessableEntity {
		t.Errorf("domínios iguais: %d", r.Code)
	}
	if r := tplPost(t, h, c, csrf, "minio", url.Values{"name": {"s3c"}, "domain": {"m.example.com"}, "domain_api": {"bad domain"}}); r.Code != http.StatusUnprocessableEntity {
		t.Errorf("domínio inválido: %d", r.Code)
	}

	if r := tplPost(t, h, c, csrf, "minio", url.Values{"name": {"arquivos"}, "domain": {"minio.example.com"}, "domain_api": {"s3.example.com"}}); r.Code != http.StatusSeeOther {
		t.Fatalf("instalar MinIO: %d %s", r.Code, r.Body)
	}
	waitIdle(t, s, "arquivos")
	a, _ := s.store.Get("arquivos")
	if a.Docker.Strategy != store.DockerStrategyRecreate || a.Slots() != 1 {
		t.Errorf("estratégia %q, %d portas", a.Docker.Strategy, a.Slots())
	}
	if len(a.Docker.Publish) != 1 || a.Docker.Publish[0].Container != 9000 || a.Docker.Publish[0].Host != a.Port+1 || a.Docker.Publish[0].Public() {
		t.Fatalf("porta publicada: %+v (app em %d)", a.Docker.Publish, a.Port)
	}
	if len(a.Web.Domains) != 1 || a.Web.Domains[0].Name != "s3.example.com" || a.Web.Domains[0].Port != a.Port+1 || a.Web.Domains[0].Label != "API S3" {
		t.Fatalf("domínio da API: %+v", a.Web.Domains)
	}
	if !strings.Contains(a.Env, "MINIO_BROWSER_REDIRECT_URL=https://minio.example.com") {
		t.Errorf("env: %s", a.Env)
	}
	if owner, _ := s.store.DomainOwner("s3.example.com"); owner != "arquivos" {
		t.Errorf("dono do domínio da API: %q", owner)
	}

	// The app page explains both addresses.
	body := do(h, "GET", "/apps/arquivos", nil, c).Body.String()
	for _, want := range []string{"Como acessar", "Console web", "minio.example.com", "API S3", "s3.example.com", "forcePathStyle", "abre a porta 9000 do contêiner"} {
		if !strings.Contains(body, want) {
			t.Errorf("página do app sem %q", want)
		}
	}

	// The published port cannot be removed while its domain uses it.
	v := url.Values{"csrf": {csrf}, "publish": {""}}
	if w := do(h, "POST", "/apps/arquivos/edit", v, c); !strings.Contains(w.Body.String()+w.Header().Get("Location"), "aba Site") {
		t.Errorf("tirar a porta usada pelo domínio deveria falhar: %d %s", w.Code, w.Header().Get("Location"))
	}

	// Without an API domain the port is still published, only on loopback, and the page says so.
	if r := tplPost(t, h, c, csrf, "minio", url.Values{"name": {"interno"}}); r.Code != http.StatusSeeOther {
		t.Fatalf("instalar MinIO sem domínio: %d %s", r.Code, r.Body)
	}
	waitIdle(t, s, "interno")
	b, _ := s.store.Get("interno")
	if len(b.Docker.Publish) != 1 || len(b.Web.Domains) != 0 || b.Docker.Publish[0].Host == a.Docker.Publish[0].Host {
		t.Fatalf("sem domínio: %+v %+v", b.Docker.Publish, b.Web.Domains)
	}
	if body := do(h, "GET", "/apps/interno", nil, c).Body.String(); !strings.Contains(body, "http://127.0.0.1:") || !strings.Contains(body, "Só dentro do servidor") {
		t.Error("a página deveria mostrar o endereço interno da API")
	}
}

// The Site tab opens another container port under a domain, publishing it when needed.
func TestSiteDomainForAnotherPort(t *testing.T) {
	s, h, c, _ := dbDockerServer(t)
	csrf := csrfOf(t, h, "/templates", c)
	if r := tplPost(t, h, c, csrf, "it-tools", url.Values{"name": {"tools"}, "domain": {"tools.example.com"}}); r.Code != http.StatusSeeOther {
		t.Fatalf("instalar: %d %s", r.Code, r.Body)
	}
	waitIdle(t, s, "tools")
	before, _ := s.store.Get("tools")
	if before.Docker.Strategy == store.DockerStrategyRecreate {
		t.Fatal("o teste precisa de um app bluegreen")
	}
	post := func(v url.Values) string {
		v.Set("csrf", csrf)
		w := do(h, "POST", "/apps/tools/site/domain-add", v, c)
		loc, _ := url.QueryUnescape(w.Header().Get("Location"))
		return loc
	}
	for _, bad := range []url.Values{
		{"domain": {"api.example.com"}, "kind": {"port"}, "container_port": {"abc"}},
		{"domain": {"api.example.com"}, "kind": {"port"}, "container_port": {"80"}}, // the main port
		{"domain": {"tools.example.com"}, "kind": {"port"}, "container_port": {"9000"}},
		{"domain": {"api.example.com"}, "kind": {"port"}, "container_port": {"9000"}, "label": {"x\ny"}},
	} {
		if loc := post(bad); !strings.Contains(loc, "Não salvo") {
			t.Errorf("%v deveria falhar: %s", bad, loc)
		}
	}
	if loc := post(url.Values{"domain": {"api.example.com"}, "kind": {"port"}, "container_port": {"9000"}, "label": {"API"}}); !strings.Contains(loc, "faça um deploy") {
		t.Fatalf("adicionar: %s", loc)
	}
	a, _ := s.store.Get("tools")
	if a.Docker.Strategy != store.DockerStrategyRecreate || len(a.Docker.Publish) != 1 || a.Docker.Publish[0].Container != 9000 || a.Docker.Publish[0].Public() {
		t.Fatalf("spec: %+v", a.Docker)
	}
	if a.CoversPort(a.Docker.Publish[0].Host) {
		t.Errorf("a porta publicada %d caiu na reserva do app", a.Docker.Publish[0].Host)
	}
	if len(a.Web.Domains) != 1 || a.Web.Domains[0].Port != a.Docker.Publish[0].Host || a.PortTarget(a.Web.Domains[0]) != 9000 {
		t.Fatalf("domínio: %+v", a.Web.Domains)
	}
	// A second domain for the same port reuses the published one and needs no deploy.
	if loc := post(url.Values{"domain": {"api2.example.com"}, "kind": {"port"}, "container_port": {"9000"}}); strings.Contains(loc, "faça um deploy") || strings.Contains(loc, "Não salvo") {
		t.Errorf("segundo domínio: %s", loc)
	}
	if a, _ := s.store.Get("tools"); len(a.Docker.Publish) != 1 || len(a.Web.Domains) != 2 {
		t.Errorf("reuso: %+v %+v", a.Docker.Publish, a.Web.Domains)
	}
}
