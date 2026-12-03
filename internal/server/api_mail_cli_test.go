package server

import (
	"strings"
	"testing"

	"github.com/viniciusdev772/br_panel/internal/cloudflare"
)

// The project page learns the template from the app detail, to show the E-mail tab.
func TestAppDetailNamesTheTemplate(t *testing.T) {
	_, h, c, _, _ := mailRig(t)
	w := do(h, "GET", "/api/v1/apps/mail", nil, c)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"template":"stalwart"`) {
		t.Errorf("template: %d %s", w.Code, w.Body.String())
	}
}

// The CLI drives the same routes: provision, accounts, status and the password shown once.
func TestMailCLI(t *testing.T) {
	s, _, _, _ := mailCheckRig(t)
	s.mailCFClient = func() *cloudflare.Client { return nil }
	run := func(stdin string, args ...string) (int, string, string) { return runCLI(t, s, stdin, args...) }

	if code, out, errs := run("", "mail", "provision", "mail"); code != 0 || !strings.Contains(out, "Senha de postmaster@") {
		t.Fatalf("provision: %d %s %s", code, out, errs)
	}
	code, out, errs := run("", "mail", "status", "mail")
	if code != 0 || !strings.Contains(out, "mail.example.com") || !strings.Contains(out, "Conferência:") || !strings.Contains(out, "Porta 25 de saída") {
		t.Fatalf("status: %d %s %s", code, out, errs)
	}
	if code, out, _ := run("", "mail", "status", "mail", "--records"); code != 0 || strings.Contains(out, "Conferência:") || !strings.Contains(out, "MX") {
		t.Errorf("--records: %d %s", code, out)
	}
	if code, out, errs := run("", "mail", "account-add", "mail", "ana"); code != 0 || !strings.Contains(out, "Senha (não aparece de novo)") {
		t.Fatalf("account-add: %d %s %s", code, out, errs)
	}
	if code, _, errs := run("", "mail", "account-add", "mail", "ana"); code != 1 || !strings.Contains(errs, "já existe") {
		t.Errorf("repetida: %d %s", code, errs)
	}
	if code, out, _ := run("senha-de-exemplo-1\n", "mail", "account-add", "mail", "joao", "--password-stdin"); code != 0 || !strings.Contains(out, "senha-de-exemplo-1") {
		t.Errorf("com senha: %d %s", code, out)
	}
	if code, out, _ := run("", "mail", "accounts", "mail"); code != 0 || !strings.Contains(out, "ana@example.com") || !strings.Contains(out, "protegida") {
		t.Errorf("accounts: %d %s", code, out)
	}
	if code, _, _ := run("", "mail", "account-remove", "mail", "ana"); code != 2 {
		t.Errorf("sem --yes: %d", code)
	}
	if code, out, errs := run("", "mail", "account-remove", "mail", "ana", "--yes"); code != 0 {
		t.Errorf("remove: %d %s %s", code, out, errs)
	}
	if code, _, errs := run("", "mail", "dns", "mail"); code != 1 || !strings.Contains(errs, "Cloudflare") {
		t.Errorf("dns sem Cloudflare: %d %s", code, errs)
	}
	if code, out, errs := run("", "mail", "extras", "mail", "--autoconfig"); code != 0 || !strings.Contains(out, "mta-sts.example.com") {
		t.Errorf("extras: %d %s %s", code, out, errs)
	}
	if code, _, errs := run("", "mail", "status", "web-que-nao-existe"); code != 1 {
		t.Errorf("app inexistente: %d %s", code, errs)
	}
}
