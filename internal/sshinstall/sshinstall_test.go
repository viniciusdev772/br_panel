package sshinstall

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"net"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"

	"github.com/viniciusdev772/br_panel/internal/sshinstall/sshtest"
)

const (
	pw    = "senha-de-exemplo-123"
	token = "brj_0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	cmd   = "curl -fsSk https://192.0.2.10:8443/agent/install.sh | sh -s -- " + token
)

func target(s *sshtest.Server, user string) Target {
	return Target{Host: s.Host, Port: s.Port, User: user, Password: []byte(pw), HostKeyFP: s.Fingerprint}
}

func TestFingerprintReadWithoutAuthenticating(t *testing.T) {
	s := sshtest.New(t, pw, sshtest.Linux(0))
	fp, err := HostFingerprint(context.Background(), s.Host, s.Port)
	if err != nil || fp != s.Fingerprint {
		t.Fatalf("fp=%q err=%v, esperado %q", fp, err, s.Fingerprint)
	}
	if s.AuthAttempts() != 0 || len(s.Calls()) != 0 {
		t.Fatalf("o primeiro passo não pode autenticar: %d tentativas", s.AuthAttempts())
	}
	// ...and then the confirmed fingerprint lets the second step in.
	info, err := Check(context.Background(), target(s, "root"))
	if err != nil || !info.Systemd || !info.Root || info.Arch != "amd64" || info.Distro == "" {
		t.Fatalf("check: %+v %v", info, err)
	}
}

func TestMismatchedFingerprintNeverSendsThePassword(t *testing.T) {
	s := sshtest.New(t, pw, sshtest.Linux(0))
	tg := target(s, "root")
	tg.HostKeyFP = "SHA256:" + strings.Repeat("A", 43)
	var out bytes.Buffer
	if err := Install(context.Background(), tg, cmd, &out); !errors.Is(err, ErrHostKeyMismatch) {
		t.Fatalf("err = %v", err)
	}
	if s.AuthAttempts() != 0 {
		t.Fatalf("a senha chegou a um host com impressão digital divergente (%d tentativas)", s.AuthAttempts())
	}
	if _, err := Check(context.Background(), Target{Host: s.Host, Port: s.Port, Password: []byte(pw)}); !errors.Is(err, ErrNoFingerprint) {
		t.Fatalf("sem impressão digital: %v", err)
	}
}

func TestWrongPassword(t *testing.T) {
	s := sshtest.New(t, pw, sshtest.Linux(0))
	tg := target(s, "root")
	tg.Password = []byte("errada")
	if _, err := Check(context.Background(), tg); !errors.Is(err, ErrAuth) {
		t.Fatalf("err = %v", err)
	}
}

func TestClosedPort(t *testing.T) {
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	port := l.Addr().(*net.TCPAddr).Port
	l.Close()
	if _, err := HostFingerprint(context.Background(), "127.0.0.1", port); !errors.Is(err, ErrUnreachable) {
		t.Fatalf("err = %v", err)
	}
}

func TestInstallAsRoot(t *testing.T) {
	s := sshtest.New(t, pw, sshtest.Linux(0))
	var out bytes.Buffer
	if err := Install(context.Background(), target(s, "root"), cmd, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "OK: instalado") {
		t.Fatalf("saída: %q", out.String())
	}
	calls := s.Calls()
	if got := calls[len(calls)-1].Cmd; got != cmd {
		t.Fatalf("comando remoto = %q", got)
	}
}

func TestSudoPasswordComesOnStdin(t *testing.T) {
	s := sshtest.New(t, pw, sshtest.Linux(1000))
	var out bytes.Buffer
	if err := Install(context.Background(), target(s, "deploy"), cmd, &out); err != nil {
		t.Fatal(err)
	}
	var sudoCalls int
	for _, c := range s.Calls() {
		if strings.Contains(c.Cmd, pw) {
			t.Fatalf("senha na linha de comando: %q", c.Cmd)
		}
		if strings.Contains(c.Cmd, "sudo -S -p ''") {
			sudoCalls++
			if c.Stdin != pw+"\n" {
				t.Fatalf("stdin do sudo = %q", c.Stdin)
			}
		}
	}
	if sudoCalls != 2 { // the check and the installation
		t.Fatalf("chamadas com sudo -S: %d", sudoCalls)
	}
	last := s.Calls()[len(s.Calls())-1]
	if !strings.Contains(last.Cmd, "sh -c '") || !strings.Contains(last.Cmd, token) {
		t.Fatalf("instalação: %q", last.Cmd)
	}
}

func TestNoSecretInOutput(t *testing.T) {
	// A hostile or careless remote that echoes everything it receives.
	h := func(c sshtest.Call) (string, int) {
		if strings.Contains(c.Cmd, "uname -sm") {
			return sshtest.Linux(1000)(c)
		}
		if strings.HasSuffix(strings.TrimSpace(c.Cmd), "true") {
			return "", 0
		}
		return "stdin=" + c.Stdin + "cmd=" + c.Cmd + "\n", 0
	}
	s := sshtest.New(t, pw, h)
	var out bytes.Buffer
	if err := Install(context.Background(), target(s, "deploy"), cmd, &out); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), pw) || strings.Contains(out.String(), token) {
		t.Fatalf("segredo na saída: %q", out.String())
	}
	if !strings.Contains(out.String(), "***") {
		t.Fatalf("esperava a saída censurada: %q", out.String())
	}
}

func TestSecretsWipedAfterInstall(t *testing.T) {
	s := sshtest.New(t, pw, sshtest.Linux(0))
	tg := target(s, "root")
	buf := tg.Password
	if err := Install(context.Background(), tg, cmd, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(buf, make([]byte, len(buf))) {
		t.Fatalf("a senha continua na memória: %q", buf)
	}
}

func TestKeyAuth(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	blk, err := ssh.MarshalPrivateKey(priv, "")
	if err != nil {
		t.Fatal(err)
	}
	signerPub, _ := ssh.NewPublicKey(pub)
	s := sshtest.New(t, "", sshtest.Linux(0))
	s.AuthorizedKey = signerPub
	tg := Target{Host: s.Host, Port: s.Port, User: "root", Key: pem.EncodeToMemory(blk), HostKeyFP: s.Fingerprint}
	if _, err := Check(context.Background(), tg); err != nil {
		t.Fatal(err)
	}
	tg.Key = []byte("não é uma chave")
	if _, err := Check(context.Background(), tg); !errors.Is(err, ErrKey) {
		t.Fatalf("chave inválida: %v", err)
	}
}

func TestMachineProblems(t *testing.T) {
	probe := func(sys, systemd, sudo string, uid int) sshtest.Handler {
		return func(c sshtest.Call) (string, int) {
			u := "uid=0"
			if uid != 0 {
				u = "uid=1000"
			}
			return "sys=" + sys + "\n" + u + "\nsystemd=" + systemd + "\nsudo=" + sudo + "\n", 0
		}
	}
	cases := []struct {
		name string
		h    sshtest.Handler
		user string
		want error
	}{
		{"sem systemd", probe("Linux x86_64", "no", "yes", 0), "root", ErrNoSystemd},
		{"arquitetura", probe("Linux armv6l", "yes", "yes", 0), "root", ErrArch},
		{"sem sudo", probe("Linux x86_64", "yes", "no", 1000), "deploy", ErrNoSudo},
	}
	for _, c := range cases {
		s := sshtest.New(t, pw, c.h)
		err := Install(context.Background(), target(s, c.user), cmd, &bytes.Buffer{})
		if !errors.Is(err, c.want) {
			t.Errorf("%s: err = %v", c.name, err)
		}
	}
	// sudo present but the password is refused.
	s := sshtest.New(t, pw, func(c sshtest.Call) (string, int) {
		if strings.Contains(c.Cmd, "uname -sm") {
			return sshtest.Linux(1000)(c)
		}
		return "Sorry, try again.\n", 1
	})
	if err := Install(context.Background(), target(s, "deploy"), cmd, &bytes.Buffer{}); !errors.Is(err, ErrSudoPassword) {
		t.Errorf("senha do sudo: %v", err)
	}
}

func TestRemoteFailure(t *testing.T) {
	s := sshtest.New(t, pw, func(c sshtest.Call) (string, int) {
		if strings.Contains(c.Cmd, "uname -sm") {
			return sshtest.Linux(0)(c)
		}
		return "ERRO: não foi possível baixar o agente\n", 1
	})
	var out bytes.Buffer
	err := Install(context.Background(), target(s, "root"), cmd, &out)
	var re *RemoteError
	if !errors.As(err, &re) || re.Code != 1 || !strings.Contains(out.String(), "ERRO:") {
		t.Fatalf("err = %v, saída %q", err, out.String())
	}
}
