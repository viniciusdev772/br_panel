package server

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/viniciusdev772/br_panel/internal/mailserver/mailservertest"
	"github.com/viniciusdev772/br_panel/internal/store"
)

// mailRig is a panel with a mail server app whose management API is the fake Stalwart.
func mailRig(t *testing.T) (*Server, http.Handler, *http.Cookie, string, *mailservertest.Fake) {
	t.Helper()
	s, h := newTestServer(t)
	c := setup(t, s, h, nil)
	f := mailservertest.New(t)
	u, err := url.Parse(f.URL())
	if err != nil {
		t.Fatal(err)
	}
	port, _ := strconv.Atoi(u.Port())
	a := store.App{Name: "mail", Runtime: store.RuntimeDocker, Port: port, Replicas: 1, Branch: "main", Domain: "mail.example.com",
		Env: "STALWART_RECOVERY_ADMIN=admin:" + f.Password + "\nMAIL_DOMAIN=example.com",
		Docker: store.DockerSpec{Source: "image", Image: "stalwartlabs/stalwart:v1.2.3", ContainerPort: 8080, Strategy: "recreate", Stride: 1,
			TLSDir: "/etc/stalwart/tls", TLSReload: "hup", Publish: []store.PublishedPort{{Host: 25, Container: 25, HostIP: "0.0.0.0"}}}}
	if err := s.store.Create(a); err != nil {
		t.Fatal(err)
	}
	s.store.SetKind("mail", "Template: Servidor de e-mail")
	return s, h, c, csrfOf(t, h, "/", c), f
}

func mailPost(h http.Handler, c *http.Cookie, csrf, path string, v url.Values) *httpResp {
	if v == nil {
		v = url.Values{}
	}
	v.Set("csrf", csrf)
	w := do(h, "POST", path, v, c)
	return &httpResp{Code: w.Code, Body: w.Body.String()}
}

type httpResp struct {
	Code int
	Body string
}

func TestMailRoutesNeedSessionAndCSRF(t *testing.T) {
	s, h, c, _, f := mailRig(t)
	for _, p := range []string{"/apps/mail/mail/provision", "/apps/mail/mail/accounts", "/apps/mail/mail/accounts/ana/delete"} {
		v := url.Values{"name": {"ana"}, "password": {"senha-de-exemplo-1"}}
		if w := do(h, "POST", p, v); w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/login" {
			t.Errorf("%s sem sessão: %d %s", p, w.Code, w.Header().Get("Location"))
		}
		if w := do(h, "POST", p, v, c); w.Code != http.StatusForbidden {
			t.Errorf("%s sem CSRF: %d", p, w.Code)
		}
		if w := do(h, "GET", p, nil, c); w.Code == http.StatusOK {
			t.Errorf("GET %s não pode agir: %d", p, w.Code)
		}
	}
	if w := do(h, "GET", "/api/v1/apps/mail/mail", nil); w.Code != http.StatusSeeOther {
		t.Errorf("leitura sem sessão: %d", w.Code)
	}
	if n := len(f.Requests()); n != 0 {
		t.Errorf("nada disso pode chegar ao servidor de e-mail: %d pedidos", n)
	}
	_ = s
}

func TestMailRoutesRefuseOtherApps(t *testing.T) {
	s, h, c, csrf, f := mailRig(t)
	if err := s.store.Create(store.App{Name: "site", Port: 3999, Replicas: 1, Branch: "main", Repo: "https://example.com/x.git"}); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"/apps/site/mail/provision", "/apps/site/mail/accounts", "/apps/nao-existe/mail/provision", "/apps/%2e%2e/mail/provision"} {
		if r := mailPost(h, c, csrf, p, url.Values{"name": {"ana"}}); r.Code != http.StatusNotFound {
			t.Errorf("%s: %d", p, r.Code)
		}
	}
	for _, p := range []string{"/api/v1/apps/site/mail", "/api/v1/apps/nao-existe/mail"} {
		if w := do(h, "GET", p, nil, c); w.Code != http.StatusNotFound {
			t.Errorf("%s: %d", p, w.Code)
		}
	}
	if len(f.Requests()) != 0 {
		t.Error("nenhum pedido ao servidor de e-mail")
	}
}

func TestMailProvisionAccountsAndRecords(t *testing.T) {
	s, h, c, csrf, f := mailRig(t)

	// Before the setup the server answers but the domain is not there.
	var v mailView
	if w := do(h, "GET", "/api/v1/apps/mail/mail", nil, c); w.Code != http.StatusOK {
		t.Fatalf("GET: %d %s", w.Code, w.Body.String())
	} else if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil || v.Status != "not_provisioned" || v.Hostname != "mail.example.com" || v.Domain != "example.com" {
		t.Fatalf("antes: %+v %v", v, err)
	}

	r := mailPost(h, c, csrf, "/apps/mail/mail/provision", nil)
	var pr struct {
		OK      bool
		Token   string
		Message string
		Error   string
		Steps   []struct{ Name, State string }
	}
	if err := json.Unmarshal([]byte(r.Body), &pr); err != nil || r.Code != http.StatusOK || !pr.OK || len(pr.Steps) < 8 {
		t.Fatalf("provision: %d %s", r.Code, r.Body)
	}
	if len(pr.Token) != 24 {
		t.Errorf("a senha do postmaster volta uma vez no token: %q", pr.Token)
	}
	if !strings.Contains(pr.Message, "certificado") {
		t.Errorf("sem certificado a mensagem avisa: %q", pr.Message)
	}
	if strings.Contains(r.Body, f.Password) {
		t.Error("a senha do administrador não pode voltar")
	}
	// A second run reports no new password.
	r = mailPost(h, c, csrf, "/apps/mail/mail/provision", nil)
	pr.Token = ""
	if err := json.Unmarshal([]byte(r.Body), &pr); err != nil || !pr.OK || pr.Token != "" {
		t.Errorf("segunda vez: %s", r.Body)
	}

	w := do(h, "GET", "/api/v1/apps/mail/mail", nil, c)
	v = mailView{}
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil || v.Status != "ok" || len(v.Records) < 8 || len(v.Mailboxes) != 1 || v.Mailboxes[0].Email != "postmaster@example.com" {
		t.Fatalf("depois: %s", w.Body.String())
	}
	if len(v.Ports) != 1 || v.Ports[0] != 25 {
		t.Errorf("portas: %v", v.Ports)
	}
	if strings.Contains(w.Body.String(), f.Password) || strings.Contains(w.Body.String(), "secret") {
		t.Error("a leitura não pode ter segredos")
	}

	// A mailbox: the password comes back once, in the token.
	r = mailPost(h, c, csrf, "/apps/mail/mail/accounts", url.Values{"name": {"Ana.Silva"}, "password": {"senha-de-exemplo-1"}})
	var ar result
	if err := json.Unmarshal([]byte(r.Body), &ar); err != nil || r.Code != http.StatusOK || !ar.OK || ar.Token != "senha-de-exemplo-1" {
		t.Fatalf("criar caixa: %d %s", r.Code, r.Body)
	}
	if f.ByName("Account", "ana.silva") == nil {
		t.Error("a caixa não foi criada no servidor")
	}
	if r := mailPost(h, c, csrf, "/apps/mail/mail/accounts", url.Values{"name": {"ana.silva"}, "password": {"senha-de-exemplo-1"}}); r.Code != http.StatusConflict {
		t.Errorf("caixa repetida: %d %s", r.Code, r.Body)
	}
	// Blank password: the panel generates one.
	r = mailPost(h, c, csrf, "/apps/mail/mail/accounts", url.Values{"name": {"contato"}})
	ar = result{}
	if err := json.Unmarshal([]byte(r.Body), &ar); err != nil || !ar.OK || len(ar.Token) != 24 {
		t.Errorf("senha gerada: %s", r.Body)
	}
	before := len(f.Requests())
	for name, v := range map[string]url.Values{
		"nome malicioso":  {"name": {"../x"}, "password": {"senha-de-exemplo-1"}},
		"nome com @":      {"name": {"a@b.com"}, "password": {"senha-de-exemplo-1"}},
		"nome com quebra": {"name": {"a\nb"}, "password": {"senha-de-exemplo-1"}},
		"sem nome":        {"password": {"senha-de-exemplo-1"}},
		"senha curta":     {"name": {"joao"}, "password": {"curta"}},
		"senha com ctrl":  {"name": {"joao"}, "password": {"senha-com\nquebra-longa"}},
	} {
		if r := mailPost(h, c, csrf, "/apps/mail/mail/accounts", v); r.Code != http.StatusUnprocessableEntity {
			t.Errorf("%s: %d %s", name, r.Code, r.Body)
		}
	}
	if len(f.Requests()) != before {
		t.Error("entrada inválida não chega ao servidor de e-mail")
	}

	// Delete.
	if r := mailPost(h, c, csrf, "/apps/mail/mail/accounts/ana.silva/delete", nil); r.Code != http.StatusOK || f.ByName("Account", "ana.silva") != nil {
		t.Errorf("apagar: %d %s", r.Code, r.Body)
	}
	if r := mailPost(h, c, csrf, "/apps/mail/mail/accounts/postmaster/delete", nil); r.Code == http.StatusOK || f.ByName("Account", "postmaster") == nil {
		t.Errorf("postmaster não se apaga: %d", r.Code)
	}
	if r := mailPost(h, c, csrf, "/apps/mail/mail/accounts/ana.silva/delete", nil); r.Code != http.StatusNotFound {
		t.Errorf("apagar de novo: %d", r.Code)
	}
	if r := mailPost(h, c, csrf, "/apps/mail/mail/accounts/..%2fx/delete", nil); r.Code == http.StatusOK {
		t.Errorf("nome malicioso ao apagar: %d", r.Code)
	}
	_ = s
}

func TestMailServerDownIsReportedNotFatal(t *testing.T) {
	_, h, c, csrf, f := mailRig(t)
	f.Password = "outra-senha-qualquer" // the panel's stored password no longer matches
	w := do(h, "GET", "/api/v1/apps/mail/mail", nil, c)
	var v mailView
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil || w.Code != http.StatusOK || v.Status != "unreachable" || v.Message == "" {
		t.Errorf("senha recusada: %d %s", w.Code, w.Body.String())
	}
	if r := mailPost(h, c, csrf, "/apps/mail/mail/provision", nil); r.Code == http.StatusOK || !strings.Contains(r.Body, "recusou") {
		t.Errorf("provision com senha recusada: %d %s", r.Code, r.Body)
	}
}

// The ports of the mail server open to the whole internet only with the explicit tick.
func TestStalwartInstallNeedsPublishConfirmation(t *testing.T) {
	s, h, c, _ := dbDockerServer(t)
	csrf := csrfOf(t, h, "/templates", c)
	base := url.Values{"name": {"correio"}, "domain": {"mail.example.com"}, "runtime": {"docker"}}
	for name, extra := range map[string]url.Values{
		"sem a pergunta":  {},
		"desmarcada":      {"field_PUBLISH_CONFIRM": {"false"}, "fields_form": {"1"}},
		"navegador vazio": {"fields_form": {"1"}},
		"valor estranho":  {"field_PUBLISH_CONFIRM": {"talvez"}},
	} {
		v := url.Values{}
		for k, vs := range base {
			v[k] = vs
		}
		for k, vs := range extra {
			v[k] = vs
		}
		r := tplPost(t, h, c, csrf, "stalwart", v)
		if r.Code != http.StatusUnprocessableEntity || !strings.Contains(r.Body, "confirmar") {
			t.Errorf("%s: %d %s", name, r.Code, r.Body)
		}
		if s.store.CountApps() != 0 {
			t.Fatalf("%s: o app foi criado sem confirmação", name)
		}
	}
	ok := url.Values{"name": {"correio"}, "domain": {"mail.example.com"}, "runtime": {"docker"}, "field_PUBLISH_CONFIRM": {"on"}, "fields_form": {"1"}}
	if r := tplPost(t, h, c, csrf, "stalwart", ok); r.Code != http.StatusSeeOther {
		t.Fatalf("com a confirmação: %d %s", r.Code, r.Body)
	}
	waitIdle(t, s, "correio")
	a, _ := s.store.Get("correio")
	if a.Docker.ContainerPort != 8080 || a.Docker.Strategy != "recreate" || a.Docker.TLSDir != "/etc/stalwart/tls" || a.Docker.TLSReload != "hup" || a.Kind != "Template: Servidor de e-mail" {
		t.Fatalf("app: %+v", a.Docker)
	}
	var ports []int
	for _, p := range a.Docker.Publish {
		if p.HostIP != "0.0.0.0" || p.Protocol() != "tcp" {
			t.Errorf("porta %+v", p)
		}
		ports = append(ports, p.Host)
	}
	if len(ports) != 4 || ports[0] != 25 || ports[1] != 465 || ports[2] != 587 || ports[3] != 993 {
		t.Errorf("portas publicadas: %v", ports)
	}
	if strings.Contains(a.Env, "PUBLISH_CONFIRM") || !strings.Contains(a.Env, "MAIL_DOMAIN=example.com") || !strings.Contains(a.Env, "STALWART_PUBLIC_URL=https://mail.example.com") {
		t.Errorf("variáveis:\n%s", a.Env)
	}
	// The administrator login appears in "Como acessar".
	creds := appCredentials(a)
	if len(creds) != 1 || !strings.HasPrefix(creds[0].Value, "admin:") || !creds[0].Secret {
		t.Errorf("credenciais: %+v", creds)
	}
	mounts := map[string]string{}
	for _, m := range s.store.ListMounts("correio") {
		mounts[m.Target] = m.Kind
	}
	for _, want := range []string{"/etc/stalwart", "/var/lib/stalwart", "/var/backups/stalwart"} {
		if mounts[want] != store.MountVolume {
			t.Errorf("falta a pasta guardada %s: %v", want, mounts)
		}
	}
	if mounts["/etc/stalwart/config.json"] != store.MountFile {
		t.Errorf("falta o config.json: %v", mounts)
	}
	// Without a domain, or with the HTTP-only automatic address, nothing is created.
	for _, d := range []string{"", "mail.1-2-3-4.sslip.io"} {
		v := url.Values{"name": {"outro"}, "domain": {d}, "runtime": {"docker"}, "field_PUBLISH_CONFIRM": {"on"}, "fields_form": {"1"}}
		if r := tplPost(t, h, c, csrf, "stalwart", v); r.Code != http.StatusUnprocessableEntity {
			t.Errorf("domínio %q: %d %s", d, r.Code, r.Body)
		}
	}
}

// The webmail proposes the address of the mail server the panel installed.
func TestBulwarkDefaultsToTheMailServer(t *testing.T) {
	s, h, c, _, _ := mailRig(t)
	if got := s.mailServerURL(); got != "https://mail.example.com" {
		t.Fatalf("endereço: %q", got)
	}
	var cat struct {
		Templates []struct {
			ID     string
			Fields []struct{ Key, Default string }
		}
	}
	w := do(h, "GET", "/api/v1/templates", nil, c)
	if err := json.Unmarshal(w.Body.Bytes(), &cat); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, tp := range cat.Templates {
		if tp.ID == "bulwark" {
			found = true
			if len(tp.Fields) != 1 || tp.Fields[0].Default != "https://mail.example.com" {
				t.Errorf("campos: %+v", tp.Fields)
			}
		}
		if tp.ID == "stalwart" && !strings.Contains(w.Body.String(), `"public_ports":[25,465,587,993]`) {
			t.Error("o catálogo precisa dizer quais portas abrem")
		}
	}
	if !found {
		t.Error("bulwark fora do catálogo")
	}
}
