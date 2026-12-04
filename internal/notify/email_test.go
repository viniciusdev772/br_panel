package notify

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"math/big"
	"net"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeSMTP is a tiny SMTP server on loopback that records one conversation.
type fakeSMTP struct {
	ln       net.Listener
	mu       sync.Mutex
	from     string
	rcpt     []string
	data     string
	authLine string
	starttls bool
	cfg      *tls.Config
}

func selfSigned(t *testing.T) *tls.Config {
	t.Helper()
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "localhost"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		DNSNames: []string{"localhost"}, IPAddresses: []net.IP{net.ParseIP("127.0.0.1")}}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}}
}

func newFakeSMTP(t *testing.T, implicit, starttls bool) *fakeSMTP {
	t.Helper()
	f := &fakeSMTP{starttls: starttls}
	f.cfg = selfSigned(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	if implicit {
		ln = tls.NewListener(ln, f.cfg)
	}
	f.ln = ln
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go f.serve(c)
		}
	}()
	old := tlsConfig
	tlsConfig = func(host string) *tls.Config { return &tls.Config{ServerName: host, InsecureSkipVerify: true} }
	t.Cleanup(func() { tlsConfig = old })
	return f
}

func (f *fakeSMTP) port() int { return f.ln.Addr().(*net.TCPAddr).Port }

func (f *fakeSMTP) serve(c net.Conn) {
	defer c.Close()
	r := bufio.NewReader(c)
	w := func(s string) { _, _ = c.Write([]byte(s + "\r\n")) }
	w("220 fake ESMTP")
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		line = strings.TrimRight(line, "\r\n")
		up := strings.ToUpper(line)
		switch {
		case strings.HasPrefix(up, "EHLO"):
			if f.starttls {
				if _, isTLS := c.(*tls.Conn); !isTLS {
					w("250-fake\r\n250 STARTTLS")
					continue
				}
			}
			w("250-fake\r\n250 AUTH PLAIN")
		case up == "STARTTLS":
			w("220 go ahead")
			tc := tls.Server(c, f.cfg)
			if tc.Handshake() != nil {
				return
			}
			c, r = tc, bufio.NewReader(tc)
			w = func(s string) { _, _ = tc.Write([]byte(s + "\r\n")) }
		case strings.HasPrefix(up, "AUTH PLAIN"):
			f.mu.Lock()
			f.authLine = line
			f.mu.Unlock()
			w("235 ok")
		case strings.HasPrefix(up, "MAIL FROM:"):
			f.mu.Lock()
			f.from = line
			f.mu.Unlock()
			w("250 ok")
		case strings.HasPrefix(up, "RCPT TO:"):
			f.mu.Lock()
			f.rcpt = append(f.rcpt, line)
			f.mu.Unlock()
			w("250 ok")
		case up == "DATA":
			w("354 go")
			var b strings.Builder
			for {
				l, err := r.ReadString('\n')
				if err != nil || l == ".\r\n" {
					break
				}
				b.WriteString(l)
			}
			f.mu.Lock()
			f.data = b.String()
			f.mu.Unlock()
			w("250 queued")
		case up == "QUIT":
			w("221 bye")
			return
		default:
			w("250 ok")
		}
	}
}

func emailChannel(port int, mode string) Channel {
	return Channel{Kind: Email, Host: "127.0.0.1", Port: port, From: "painel@example.com", To: []string{"ana@example.com", "bia@example.com"}, TLS: mode, Private: true}
}

func TestEmailSendImplicitTLSWithAuth(t *testing.T) {
	f := newFakeSMTP(t, true, false)
	c := emailChannel(f.port(), TLSImplicit)
	c.User, c.Pass = "painel", "senha-de-exemplo"
	e := Event{Topic: "alert", Level: "error", App: "loja", Message: "CPU alta: 95%\n<script>x</script>", Time: time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)}
	if err := Send(context.Background(), c, e); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if !strings.Contains(f.from, "painel@example.com") || len(f.rcpt) != 2 {
		t.Fatalf("envelope: %q %v", f.from, f.rcpt)
	}
	raw, _ := base64.StdEncoding.DecodeString(strings.TrimPrefix(f.authLine, "AUTH PLAIN "))
	if string(raw) != "\x00painel\x00senha-de-exemplo" {
		t.Errorf("auth: %q", raw)
	}
	for _, want := range []string{"Date: ", "Message-ID: <", "Subject: =?utf-8?q?[BR_Panel]_Alerta_do_painel", "multipart/alternative", "text/plain", "text/html", "CPU alta: 95%", "&lt;script&gt;"} {
		if !strings.Contains(f.data, want) {
			t.Errorf("faltou %q na mensagem:\n%s", want, f.data)
		}
	}
	if strings.Contains(f.data, "<br>&lt;script&gt;") == false || strings.Contains(f.data, "<br><script>") {
		t.Error("HTML sem escape")
	}
}

func TestEmailSendStartTLS(t *testing.T) {
	f := newFakeSMTP(t, false, true)
	if err := Send(context.Background(), emailChannel(f.port(), TLSStartTLS), Event{Topic: "test", Message: "oi"}); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if !strings.Contains(f.data, "Teste de notifica") {
		t.Errorf("mensagem não chegou: %q", f.data)
	}
}

func TestEmailStartTLSRequiredButMissing(t *testing.T) {
	f := newFakeSMTP(t, false, false) // does not offer STARTTLS
	err := Send(context.Background(), emailChannel(f.port(), TLSStartTLS), Event{Topic: "test"})
	if err == nil || !strings.Contains(err.Error(), "STARTTLS") {
		t.Fatalf("deveria recusar sem STARTTLS: %v", err)
	}
}

func TestEmailHeaderInjectionRefused(t *testing.T) {
	f := newFakeSMTP(t, false, false)
	base := emailChannel(f.port(), TLSNone)
	bad := []func(*Channel){
		func(c *Channel) { c.From = "a@example.com\r\nBcc: x@example.com" },
		func(c *Channel) { c.To = []string{"a@example.com\nBcc: x@example.com"} },
		func(c *Channel) { c.Host = "127.0.0.1\r\nRSET" },
		func(c *Channel) { c.User = "u\r\nMAIL FROM:<x@y>" },
		func(c *Channel) { c.To = []string{"Ana <a@example.com>"} },
		func(c *Channel) { c.To = nil },
		func(c *Channel) { c.Port = 0 },
		func(c *Channel) { c.TLS = "plain" },
		func(c *Channel) { c.Private = false }, // "none" needs a private network
	}
	for i, mut := range bad {
		c := base
		c.To = append([]string(nil), base.To...)
		mut(&c)
		if err := Validate(c); err == nil {
			t.Errorf("caso %d deveria ser recusado: %+v", i, c)
		}
	}
	if err := Validate(base); err != nil {
		t.Fatal(err)
	}
	// An event with line breaks in the app name must not add headers.
	if err := Send(context.Background(), base, Event{Topic: "alert", App: "x\r\nBcc: evil@example.com", Message: "m"}); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if strings.Contains(f.data, "\r\nBcc:") {
		t.Fatalf("cabeçalho injetado:\n%s", f.data)
	}
}

func TestEmailRefusesPrivateHostUnlessPrivate(t *testing.T) {
	f := newFakeSMTP(t, false, false)
	c := emailChannel(f.port(), TLSImplicit)
	c.Private = false
	old := retryDelay
	retryDelay = time.Millisecond
	defer func() { retryDelay = old }()
	err := Send(context.Background(), c, Event{Topic: "test"})
	if err == nil || !strings.Contains(err.Error(), "rede privada") {
		t.Fatalf("deveria recusar loopback: %v", err)
	}
}
