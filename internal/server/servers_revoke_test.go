package server

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"

	"github.com/viniciusdev772/br_panel/internal/cluster"

	"github.com/viniciusdev772/br_panel/internal/sshinstall/sshtest"
)

func TestInviteRevoke(t *testing.T) {
	s, h, c, csrf := sshPanel(t)
	// Protected: no session, no CSRF.
	p := "/servers/invites/srv2/revoke"
	if w := doJSON(h, "POST", p, url.Values{}, ""); w.Code != http.StatusUnauthorized {
		t.Errorf("sem sessão: %d", w.Code)
	}
	if w := doJSON(h, "POST", p, url.Values{}, "errado", c); w.Code != http.StatusForbidden {
		t.Errorf("sem CSRF: %d", w.Code)
	}
	if w := doJSON(h, "GET", p, nil, csrf, c); w.Code == http.StatusOK || w.Code == http.StatusSeeOther {
		t.Errorf("GET não pode revogar: %d", w.Code)
	}

	w := doJSON(h, "POST", "/servers/invite", url.Values{"name": {"srv2"}}, csrf, c)
	if w.Code != http.StatusOK || len(s.store.PendingInvites()) != 1 {
		t.Fatalf("convite: %d %s", w.Code, w.Body.String())
	}
	token := regexp.MustCompile(`brj_[0-9a-f]{64}`).FindString(w.Body.String())
	w = doJSON(h, "POST", p, url.Values{}, csrf, c)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "revogado") {
		t.Fatalf("revogar: %d %s", w.Code, w.Body.String())
	}
	if len(s.store.PendingInvites()) != 0 {
		t.Fatal("o convite continua pendente")
	}
	if _, err := s.store.InviteName(cluster.TokenHash(token)); err == nil {
		t.Fatal("o convite revogado ainda vale")
	}
	// Again, and a hostile name: "não há convite", nothing happens.
	for _, n := range []string{"srv2", "x;rm", "..%2f..", "local"} {
		w = doJSON(h, "POST", "/servers/invites/"+n+"/revoke", url.Values{}, csrf, c)
		if !strings.Contains(w.Body.String(), "Falha") && !strings.Contains(w.Body.String(), "error") {
			t.Errorf("%q: %d %s", n, w.Code, w.Body.String())
		}
	}
}

func TestSSHEncryptedKeyFlow(t *testing.T) {
	s, h, c, csrf := sshPanel(t)
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	const phrase = "frase-de-exemplo-123"
	blk, err := ssh.MarshalPrivateKeyWithPassphrase(priv, "", []byte(phrase))
	if err != nil {
		t.Fatal(err)
	}
	pk, _ := ssh.NewPublicKey(pub)
	machine := sshtest.New(t, "", sshtest.Linux(0))
	machine.AuthorizedKey = pk
	key := string(pem.EncodeToMemory(blk))
	form := func(extra url.Values) url.Values {
		v := url.Values{"host": {machine.Host}, "port": {strconv.Itoa(machine.Port)}, "user": {"root"}, "key": {key}}
		for k, x := range extra {
			v[k] = x
		}
		return v
	}
	var r sshCheckResult
	// Step 1 already says the passphrase is needed.
	w := doJSON(h, "POST", "/servers/ssh/check", form(nil), csrf, c)
	if err := json.Unmarshal(w.Body.Bytes(), &r); err != nil || r.Step != "host_key" || !r.NeedPassphrase {
		t.Fatalf("passo 1: %d %s", w.Code, w.Body.String())
	}
	fp := url.Values{"fingerprint": {machine.Fingerprint}}
	// Step 2 without the passphrase, and with a wrong one.
	for _, ph := range []string{"", "errada"} {
		fp["key_passphrase"] = []string{ph}
		r = sshCheckResult{}
		w = doJSON(h, "POST", "/servers/ssh/check", form(fp), csrf, c)
		_ = json.Unmarshal(w.Body.Bytes(), &r)
		if w.Code != http.StatusUnprocessableEntity || r.OK || r.Error == "" {
			t.Fatalf("frase %q: %d %s", ph, w.Code, w.Body.String())
		}
		if (ph == "") != r.NeedPassphrase {
			t.Errorf("frase %q: need_passphrase=%v", ph, r.NeedPassphrase)
		}
		if strings.Contains(w.Body.String(), phrase) || strings.Contains(w.Body.String(), "PRIVATE KEY") {
			t.Fatal("a resposta devolveu segredo")
		}
	}
	// The right one.
	fp["key_passphrase"] = []string{phrase}
	r = sshCheckResult{}
	w = doJSON(h, "POST", "/servers/ssh/check", form(fp), csrf, c)
	if err := json.Unmarshal(w.Body.Bytes(), &r); err != nil || !r.OK || r.Step != "system" || !r.Ready {
		t.Fatalf("frase certa: %d %s", w.Code, w.Body.String())
	}
	_ = s
}

func TestSSHInstallFailureRevokesInvite(t *testing.T) {
	s, h, c, csrf := sshPanel(t)
	machine := sshtest.New(t, sshPass, func(call sshtest.Call) (string, int) {
		if strings.Contains(call.Cmd, "uname -sm") {
			return sshtest.Linux(0)(call)
		}
		return "falhou\n", 3
	})
	f := sshForm(machine, url.Values{"fingerprint": {machine.Fingerprint}, "name": {"srv2"}})
	w := doJSON(h, "POST", "/servers/ssh/install", f, csrf, c)
	if !strings.Contains(w.Body.String(), "[erro]") {
		t.Fatalf("esperava falha: %d %s", w.Code, w.Body.String())
	}
	if l := s.store.PendingInvites(); len(l) != 0 {
		t.Fatalf("o convite da instalação que falhou continua valendo: %v", l)
	}
}
