package server

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/viniciusdev772/br_panel/internal/sshinstall/sshtest"
)

const sshPass = "senha-de-exemplo-123"

// sshPanel is a panel with the agents' listener configured and a logged-in session.
func sshPanel(t *testing.T) (*Server, http.Handler, *http.Cookie, string) {
	t.Helper()
	s, h := newTestServer(t)
	c := setup(t, s, h, nil)
	csrf := sessionOf(t, h, c).CSRF
	set := s.settings()
	set.ClusterPort = strconv.Itoa(freePort(t))
	set.PublicIP = "127.0.0.1"
	set.UnitDir = t.TempDir()
	if err := s.applySettings(set); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	s.runCtx = ctx
	return s, h, c, csrf
}

func sshForm(s *sshtest.Server, extra url.Values) url.Values {
	v := url.Values{"host": {s.Host}, "port": {strconv.Itoa(s.Port)}, "user": {"root"}, "password": {sshPass}}
	for k, x := range extra {
		v[k] = x
	}
	return v
}

func TestSSHRoutesAreProtected(t *testing.T) {
	_, h, c, _ := sshPanel(t)
	for _, p := range []string{"/servers/ssh/check", "/servers/ssh/install"} {
		if w := doJSON(h, "POST", p, url.Values{"host": {"192.0.2.10"}}, ""); w.Code != http.StatusUnauthorized {
			t.Errorf("%s sem sessão: %d", p, w.Code)
		}
		if w := doJSON(h, "POST", p, url.Values{"host": {"192.0.2.10"}}, "errado", c); w.Code != http.StatusForbidden {
			t.Errorf("%s sem CSRF: %d", p, w.Code)
		}
	}
}

func TestSSHCheckTwoSteps(t *testing.T) {
	_, h, c, csrf := sshPanel(t)
	ssh := sshtest.New(t, sshPass, sshtest.Linux(0))

	// Step 1: only the fingerprint, no authentication.
	w := doJSON(h, "POST", "/servers/ssh/check", url.Values{"host": {ssh.Host}, "port": {strconv.Itoa(ssh.Port)}}, csrf, c)
	var r1 sshCheckResult
	if err := json.Unmarshal(w.Body.Bytes(), &r1); err != nil || !r1.OK || r1.Step != "host_key" || r1.Fingerprint != ssh.Fingerprint {
		t.Fatalf("passo 1: %d %s", w.Code, w.Body.String())
	}
	if ssh.AuthAttempts() != 0 {
		t.Fatal("o passo 1 não pode autenticar")
	}

	// Step 2: confirmed fingerprint, credentials, system.
	w = doJSON(h, "POST", "/servers/ssh/check", sshForm(ssh, url.Values{"fingerprint": {r1.Fingerprint}}), csrf, c)
	var r2 sshCheckResult
	if err := json.Unmarshal(w.Body.Bytes(), &r2); err != nil || !r2.OK || r2.Step != "system" || !r2.Systemd || !r2.Ready || r2.Arch != "amd64" {
		t.Fatalf("passo 2: %d %s", w.Code, w.Body.String())
	}

	// Wrong fingerprint: refused before the password is sent.
	before := ssh.AuthAttempts()
	w = doJSON(h, "POST", "/servers/ssh/check", sshForm(ssh, url.Values{"fingerprint": {"SHA256:" + strings.Repeat("A", 43)}}), csrf, c)
	if w.Code != http.StatusBadGateway || !strings.Contains(w.Body.String(), "impressão digital") || ssh.AuthAttempts() != before {
		t.Fatalf("divergente: %d %s (tentativas %d→%d)", w.Code, w.Body.String(), before, ssh.AuthAttempts())
	}

	// Validation.
	for _, bad := range []url.Values{{"host": {"a b;rm"}}, {"host": {"x.example.com"}, "port": {"0"}}, {"host": {"x.example.com"}, "user": {"Root;id"}}, {"host": {"x.example.com"}, "fingerprint": {"md5:xx"}}} {
		if w := doJSON(h, "POST", "/servers/ssh/check", bad, csrf, c); w.Code != http.StatusUnprocessableEntity {
			t.Errorf("%v deveria ser recusado: %d", bad, w.Code)
		}
	}
}

func TestSSHWrongPasswordLocksOut(t *testing.T) {
	_, h, c, csrf := sshPanel(t)
	ssh := sshtest.New(t, sshPass, sshtest.Linux(0))
	f := sshForm(ssh, url.Values{"fingerprint": {ssh.Fingerprint}, "password": {"errada"}})
	for i := 0; i < 5; i++ {
		w := doJSON(h, "POST", "/servers/ssh/check", f, csrf, c)
		if w.Code != http.StatusUnauthorized || !strings.Contains(w.Body.String(), "recusados") {
			t.Fatalf("tentativa %d: %d %s", i, w.Code, w.Body.String())
		}
	}
	n := ssh.AuthAttempts()
	if w := doJSON(h, "POST", "/servers/ssh/check", f, csrf, c); w.Code != http.StatusTooManyRequests {
		t.Fatalf("depois de 5 falhas: %d", w.Code)
	}
	// The correct password does not help while locked, and nothing reaches the machine.
	if w := doJSON(h, "POST", "/servers/ssh/check", sshForm(ssh, url.Values{"fingerprint": {ssh.Fingerprint}}), csrf, c); w.Code != http.StatusTooManyRequests || ssh.AuthAttempts() != n {
		t.Fatalf("bloqueio: %d, tentativas %d→%d", w.Code, n, ssh.AuthAttempts())
	}
}

func TestSSHInstallStreamsAndLogsNoSecret(t *testing.T) {
	s, h, c, csrf := sshPanel(t)
	var logs bytes.Buffer
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	// The remote echoes what it receives, as a careless machine could.
	ssh := sshtest.New(t, sshPass, func(call sshtest.Call) (string, int) {
		if strings.Contains(call.Cmd, "uname -sm") {
			return sshtest.Linux(1000)(call)
		}
		if strings.HasSuffix(strings.TrimSpace(call.Cmd), "true") {
			return "", 0
		}
		return "==> Baixando o agente\nstdin=" + call.Stdin + "OK: este servidor entrou\n", 0
	})
	f := sshForm(ssh, url.Values{"fingerprint": {ssh.Fingerprint}, "name": {"srv2"}, "user": {"deploy"}})
	w := doJSON(h, "POST", "/servers/ssh/install", f, csrf, c)
	body := w.Body.String()
	if w.Code != http.StatusOK || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/plain") {
		t.Fatalf("instalação: %d %s", w.Code, body)
	}
	if !strings.Contains(body, "==> Baixando o agente") || !strings.Contains(body, "[ok]") {
		t.Fatalf("saída: %q", body)
	}
	if l := s.store.PendingInvites(); len(l) != 1 || l[0] != "srv2" {
		t.Fatalf("convite: %v", l)
	}
	calls := ssh.Calls()
	last := calls[len(calls)-1]
	m := regexp.MustCompile(`brj_[0-9a-f]{64}`).FindString(last.Cmd)
	if m == "" || !strings.Contains(last.Cmd, "sudo -S -p ''") || last.Stdin != sshPass+"\n" {
		t.Fatalf("comando remoto: %+v", last)
	}
	events := ""
	for _, e := range s.store.Events(50) {
		events += e.Message + "\n"
	}
	for name, where := range map[string]string{"resposta": body, "log": logs.String(), "eventos": events} {
		if strings.Contains(where, sshPass) || strings.Contains(where, m) {
			t.Errorf("segredo vazou na/no %s: %q", name, where)
		}
	}
}

func TestSSHInstallRefusals(t *testing.T) {
	_, h, c, csrf := sshPanel(t)
	ssh := sshtest.New(t, sshPass, sshtest.Linux(0))
	// No fingerprint: nothing is sent.
	w := doJSON(h, "POST", "/servers/ssh/install", sshForm(ssh, url.Values{"name": {"srv2"}}), csrf, c)
	if w.Code != http.StatusUnprocessableEntity || ssh.AuthAttempts() != 0 {
		t.Fatalf("sem impressão digital: %d %s", w.Code, w.Body.String())
	}
	// Divergent fingerprint: error line, and the machine never saw the password.
	w = doJSON(h, "POST", "/servers/ssh/install", sshForm(ssh, url.Values{"name": {"srv2"}, "fingerprint": {"SHA256:" + strings.Repeat("B", 43)}}), csrf, c)
	if !strings.Contains(w.Body.String(), "[erro]") || ssh.AuthAttempts() != 0 {
		t.Fatalf("divergente: %d %s", w.Code, w.Body.String())
	}
	// Bad name.
	w = doJSON(h, "POST", "/servers/ssh/install", sshForm(ssh, url.Values{"name": {"local"}, "fingerprint": {ssh.Fingerprint}}), csrf, c)
	if w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("nome: %d", w.Code)
	}
}
