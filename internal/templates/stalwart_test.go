package templates

import (
	"strings"
	"testing"
)

// sampleAnswers fills the questions a template cannot answer by itself: confirmations are ticked
// and a text without default gets a plausible value.
func sampleAnswers(tp Template) map[string]string {
	out := map[string]string{}
	for _, f := range tp.Fields {
		switch {
		case f.Confirm:
			out[f.Key] = "true"
		case f.KindOf() == FieldText && f.Default == "" && !f.Optional && !f.FromDomain:
			out[f.Key] = "https://mail.example.com"
		}
	}
	return out
}

func TestStalwartPlan(t *testing.T) {
	tp, ok := Get("stalwart")
	if !ok {
		t.Fatal("o template stalwart precisa estar no catálogo")
	}
	p, err := tp.Instantiate(Input{Name: "mail", Domain: "mail.example.com.br", Runtime: RuntimeDocker, Fields: map[string]string{"PUBLISH_CONFIRM": "true"}})
	if err != nil {
		t.Fatal(err)
	}
	dp := p.Docker
	if dp.Image != "stalwartlabs/stalwart:v1.2.3" || dp.Port != 8080 {
		t.Errorf("imagem ou porta: %+v", dp)
	}
	if len(dp.Publish) != 4 || dp.Publish[0] != (PublishPort{25, 25}) || dp.TLSDir != "/etc/stalwart/tls" || dp.TLSReload != ReloadHUP {
		t.Errorf("portas ou certificado: %+v", dp)
	}
	for _, want := range []string{"STALWART_PUBLIC_URL=https://mail.example.com.br", "MAIL_DOMAIN=example.com.br"} {
		if !strings.Contains(p.Env, want) {
			t.Errorf("falta %q em\n%s", want, p.Env)
		}
	}
	if strings.Contains(p.Env, "PUBLISH_CONFIRM") || strings.Contains(p.Env, "MAIL_RELAY") {
		t.Errorf("a confirmação e o relay vazio não vão para as variáveis:\n%s", p.Env)
	}
	// admin:<secret>, never the placeholder, never repeated.
	line := keyOf(p.Env, "STALWART_RECOVERY_ADMIN")
	if !strings.HasPrefix(line, "admin:") || len(line) != len("admin:")+48 || strings.Contains(line, "{{") {
		t.Errorf("senha do administrador: %q", line)
	}
	q, _ := tp.Instantiate(Input{Name: "mail", Domain: "mail.example.com.br", Runtime: RuntimeDocker, Fields: map[string]string{"PUBLISH_CONFIRM": "true"}})
	if keyOf(q.Env, "STALWART_RECOVERY_ADMIN") == line {
		t.Error("a senha do administrador se repetiu")
	}
}

// The ports are opened to the world only with the explicit confirmation of the form.
func TestStalwartNeedsPublishConfirmation(t *testing.T) {
	tp, _ := Get("stalwart")
	in := Input{Name: "mail", Domain: "mail.example.com", Runtime: RuntimeDocker}
	for name, answers := range map[string]map[string]string{
		"sem resposta":   nil,
		"desmarcada":     {"PUBLISH_CONFIRM": "false"},
		"vazia":          {"PUBLISH_CONFIRM": ""},
		"outro campo":    {"MAIL_DOMAIN": "example.com"},
		"valor estranho": {"PUBLISH_CONFIRM": "talvez"},
	} {
		in.Fields = answers
		_, err := tp.Instantiate(in)
		if err == nil || !strings.Contains(err.Error(), "confirmar") {
			t.Errorf("%s: o install passou ou o erro não explica: %v", name, err)
		}
	}
	in.Fields = map[string]string{"PUBLISH_CONFIRM": "true"}
	if _, err := tp.Instantiate(in); err != nil {
		t.Errorf("com a confirmação: %v", err)
	}
	// No domain or no HTTPS: refused before anything is opened.
	in.Domain = ""
	if _, err := tp.Instantiate(in); err == nil {
		t.Error("sem domínio")
	}
	in.Domain, in.PlainHTTP = "mail.1-2-3-4.sslip.io", true
	if _, err := tp.Instantiate(in); err == nil {
		t.Error("sem HTTPS")
	}
}

func TestStalwartMailDomainAndRelay(t *testing.T) {
	tp, _ := Get("stalwart")
	in := Input{Name: "mail", Domain: "mail.example.com", Runtime: RuntimeDocker}
	in.Fields = map[string]string{"PUBLISH_CONFIRM": "true", "MAIL_DOMAIN": "meu-dominio.com.br", "MAIL_RELAY_HOST": "smtp.example.net", "MAIL_RELAY_PORT": "587",
		"MAIL_RELAY_USER": "apikey", "MAIL_RELAY_PASSWORD": "senha-de-exemplo"}
	p, err := tp.Instantiate(in)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"MAIL_DOMAIN=meu-dominio.com.br", "MAIL_RELAY_HOST=smtp.example.net", "MAIL_RELAY_PORT=587", "MAIL_RELAY_USER=apikey", "MAIL_RELAY_PASSWORD=senha-de-exemplo"} {
		if !strings.Contains(p.Env, want) {
			t.Errorf("falta %q em\n%s", want, p.Env)
		}
	}
	for name, v := range map[string]string{"injeção": "a.com\nX=1", "sem ponto": "localhost", "maiúsculas": "A.COM", "espaço": "a b.com", "aspas": `a".com`} {
		in.Fields = map[string]string{"PUBLISH_CONFIRM": "true", "MAIL_DOMAIN": v}
		if _, err := tp.Instantiate(in); err == nil {
			t.Errorf("%s: aceitou %q", name, v)
		}
	}
	in.Fields = map[string]string{"PUBLISH_CONFIRM": "true", "MAIL_RELAY_PASSWORD": "a$b"}
	if _, err := tp.Instantiate(in); err == nil {
		t.Error("senha do relay com $")
	}
}

func TestParentDomain(t *testing.T) {
	for in, want := range map[string]string{"mail.example.com": "example.com", "mail.example.com.br": "example.com.br", "example.com": "example.com", "a.b.c.d": "b.c.d"} {
		if got := parentDomain(in); got != want {
			t.Errorf("parentDomain(%q) = %q, queria %q", in, got, want)
		}
	}
}

func TestValidateRejectsBadPublishAndTLS(t *testing.T) {
	ok := Field{Key: "OK", Label: "Ok", Kind: FieldBool, Default: "false", Confirm: true, Hint: "porque sim"}
	base := Template{ID: "x", Name: "X", Summary: "s", Category: "c", NeedsDomain: true, NeedsHTTPS: true, Fields: []Field{ok}}
	for name, d := range map[string]DockerPreset{
		"sem confirmação":  {Image: "a:1", Port: 80, Publish: []PublishPort{{25, 25}}},
		"porta 22":         {Image: "a:1", Port: 80, Publish: []PublishPort{{22, 22}}},
		"porta 443":        {Image: "a:1", Port: 80, Publish: []PublishPort{{443, 8443}}},
		"porta repetida":   {Image: "a:1", Port: 80, Publish: []PublishPort{{25, 25}, {25, 26}}},
		"porta fora":       {Image: "a:1", Port: 80, Publish: []PublishPort{{70000, 25}}},
		"pasta relativa":   {Image: "a:1", Port: 80, TLSFiles: &TLSFiles{Dir: "tls"}},
		"pasta com ..":     {Image: "a:1", Port: 80, TLSFiles: &TLSFiles{Dir: "/etc/../tls"}},
		"recarga estranha": {Image: "a:1", Port: 80, TLSFiles: &TLSFiles{Dir: "/tls", Reload: "rm -rf"}},
	} {
		tp := base
		if name == "sem confirmação" {
			tp.Fields = nil
		}
		tp.Docker = &d
		if Validate(tp) == nil {
			t.Errorf("%s: o catálogo aceitaria", name)
		}
	}
	// TLS files need a domain with HTTPS.
	tp := base
	tp.NeedsHTTPS = false
	tp.Docker = &DockerPreset{Image: "a:1", Port: 80, TLSFiles: &TLSFiles{Dir: "/tls"}}
	if Validate(tp) == nil {
		t.Error("certificado sem HTTPS")
	}
	tp = base
	tp.Docker = &DockerPreset{Image: "a:1", Port: 80, Publish: []PublishPort{{25, 25}}, TLSFiles: &TLSFiles{Dir: "/tls", Reload: ReloadHUP}}
	if err := Validate(tp); err != nil {
		t.Errorf("preset correto: %v", err)
	}
}

func TestBulwarkNeedsJMAPAddress(t *testing.T) {
	tp, ok := Get("bulwark")
	if !ok {
		t.Fatal("bulwark no catálogo")
	}
	if _, err := tp.Instantiate(Input{Name: "webmail", Domain: "webmail.example.com", Runtime: RuntimeDocker}); err == nil {
		t.Error("sem o endereço do servidor de e-mail")
	}
	p, err := tp.Instantiate(Input{Name: "webmail", Domain: "webmail.example.com", Runtime: RuntimeDocker, Fields: map[string]string{"JMAP_SERVER_URL": "https://mail.example.com"}})
	if err != nil || !strings.Contains(p.Env, "JMAP_SERVER_URL=https://mail.example.com") || p.Docker.Image != "ghcr.io/bulwarkmail/webmail:1.22.2" {
		t.Errorf("bulwark: %+v %v", p, err)
	}
}
