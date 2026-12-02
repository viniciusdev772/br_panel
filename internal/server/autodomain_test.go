package server

import (
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestAutoDomain(t *testing.T) {
	s, h, c, _ := dbDockerServer(t)
	s.detectIP = func() (string, error) { return "", errors.New("sem rede") } // behind NAT: no source yet
	csrf := csrfOf(t, h, "/apps/new", c)

	// Unknown IP: no button, and "auto" is refused with the way out.
	if b := do(h, "GET", "/apps/new", nil, c).Body.String(); strings.Contains(b, "data-auto-domain") {
		t.Error("botão sem IP conhecido")
	}
	img := url.Values{"csrf": {csrf}, "name": {"site"}, "runtime": {"docker"}, "source": {"image"}, "image": {"nginx:1.27"}, "container_port": {"80"}, "domain": {"auto"}}
	if w := do(h, "POST", "/apps", img, c); w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "IP público") {
		t.Fatalf("auto sem IP: %d %s", w.Code, errorOf(w.Body.String()))
	}

	// The interface IP when it is public.
	s.detectIP = func() (string, error) { return "192.0.2.10", nil }
	if b := do(h, "GET", "/apps/new", nil, c).Body.String(); !strings.Contains(b, `data-auto-domain="192-0-2-10.sslip.io"`) {
		t.Error("formulário sem o botão do endereço automático")
	}
	if w := do(h, "POST", "/apps", img, c); w.Code != http.StatusSeeOther {
		t.Fatalf("criar com auto: %d %s", w.Code, w.Body)
	}
	if a, _ := s.store.Get("site"); a.Domain != "site.192-0-2-10.sslip.io" {
		t.Fatalf("domínio: %q", a.Domain)
	}
	page := do(h, "GET", "/apps/site", nil, c).Body.String()
	if !strings.Contains(page, "http://site.192-0-2-10.sslip.io") || !strings.Contains(page, "só em HTTP") {
		t.Error("Como acessar não explica o endereço automático")
	}

	// The setting wins over the interface (NAT clouds) and is validated.
	set := s.settings()
	form := url.Values{"csrf": {csrfOf(t, h, "/settings", c)}, "panel_domain": {set.PanelDomain}, "acme_email": {set.AcmeEmail}, "app_user": {set.AppUser}}
	form.Set("public_ip", "10.0.0.5")
	if w := do(h, "POST", "/settings", form, c); w.Code != http.StatusUnprocessableEntity {
		t.Errorf("IP privado aceito: %d", w.Code)
	}
	form.Set("public_ip", "198.51.100.4")
	if w := do(h, "POST", "/settings", form, c); w.Code != http.StatusSeeOther || s.settings().PublicIP != "198.51.100.4" {
		t.Fatalf("salvar IP: %d %q", w.Code, s.settings().PublicIP)
	}
	if b := do(h, "GET", "/settings", nil, c).Body.String(); !strings.Contains(b, `name="public_ip"`) || !strings.Contains(b, "198.51.100.4") {
		t.Error("Configurações sem o IP público")
	}

	// Templates: the main address and an endpoint, and the variables switch to http://.
	tcsrf := csrfOf(t, h, "/templates", c)
	if r := tplPost(t, h, c, tcsrf, "n8n", url.Values{"name": {"flows"}, "domain": {"auto"}, "runtime": {"docker"}}); r.Code != http.StatusSeeOther {
		t.Fatalf("n8n auto: %d %s", r.Code, r.Body)
	}
	if n, _ := s.store.Get("flows"); n.Domain != "flows.198-51-100-4.sslip.io" || !strings.Contains(n.Env, "WEBHOOK_URL=http://flows.198-51-100-4.sslip.io/") {
		t.Errorf("n8n: %q\n%s", n.Domain, n.Env)
	}
	if r := tplPost(t, h, c, tcsrf, "minio", url.Values{"name": {"arq"}, "domain": {"auto"}, "domain_api": {"auto"}}); r.Code != http.StatusSeeOther {
		t.Fatalf("minio auto: %d %s", r.Code, r.Body)
	}
	if m, _ := s.store.Get("arq"); !m.Web.HasDomain("arq-api.198-51-100-4.sslip.io") {
		t.Errorf("minio sem o endereço da API: %+v", m.Web.Domains)
	}
	if r := tplPost(t, h, c, tcsrf, "vaultwarden", url.Values{"name": {"cofre"}, "domain": {"auto"}}); r.Code != http.StatusUnprocessableEntity || !strings.Contains(r.Body, "HTTPS") {
		t.Errorf("vaultwarden em HTTP: %d", r.Code)
	}
	if b := do(h, "GET", "/templates/vaultwarden", nil, c).Body.String(); strings.Contains(b, "data-auto-domain") {
		t.Error("vaultwarden oferece o endereço automático")
	}

	// CLI.
	if code, out, errs := runCLI(t, s, "", "apps", "set", "site", "--domain", "auto"); code != 0 {
		t.Errorf("apps set --domain auto: %d %q %q", code, out, errs)
	}
	if a, _ := s.store.Get("site"); a.Domain != "site.198-51-100-4.sslip.io" {
		t.Errorf("apps set: %q", a.Domain)
	}
	for _, n := range []string{"site", "flows", "arq"} {
		waitIdle(t, s, n)
	}
}

// errorOf cuts the error banner out of a page, for failure messages.
func errorOf(body string) string {
	if i := strings.Index(body, "notice--error"); i >= 0 {
		return body[i:min(len(body), i+300)]
	}
	return "(sem mensagem de erro)"
}
