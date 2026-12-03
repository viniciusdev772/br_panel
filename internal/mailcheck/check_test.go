package mailcheck

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"syscall"
	"testing"
	"time"
)

const (
	tDomain = "example.com"
	tHost   = "mail.example.com"
	tIP     = "192.0.2.10"
)

func rsaP(t *testing.T, bits int) string {
	t.Helper()
	k, err := rsa.GenerateKey(rand.Reader, bits)
	if err != nil {
		t.Fatal(err)
	}
	der, _ := x509.MarshalPKIXPublicKey(&k.PublicKey)
	return base64.StdEncoding.EncodeToString(der)
}

func goodDNS(p string) *fakeDNS {
	return &fakeDNS{
		txt: map[string][]string{
			tDomain:                          {"v=spf1 mx -all"},
			tHost:                            {"v=spf1 a -all"},
			"mail2026._domainkey." + tDomain: {"v=DKIM1; k=rsa; p=" + p},
			"_dmarc." + tDomain:              {"v=DMARC1; p=none; rua=mailto:dmarc@example.com"},
			"_mta-sts." + tDomain:            {"v=STSv1; id=20261203T000000"},
			"_smtp._tls." + tDomain:          {"v=TLSRPTv1; rua=mailto:tlsrpt@example.com"},
		},
		mx:   map[string][]*net.MX{tDomain: {{Host: tHost + ".", Pref: 10}}},
		host: map[string][]string{tHost: {tIP}},
		addr: map[string][]string{tIP: {tHost + "."}},
		srv: map[string][]*net.SRV{
			"imaps.tcp." + tDomain:       {{Target: tHost + ".", Port: 993}},
			"submissions.tcp." + tDomain: {{Target: tHost + ".", Port: 465}},
		},
	}
}

func find(t *testing.T, r Report, id string) Item {
	t.Helper()
	for _, it := range r.Items {
		if it.ID == id {
			return it
		}
	}
	t.Fatalf("item %s ausente", id)
	return Item{}
}

func want(t *testing.T, r Report, id string, st State, sub string) {
	t.Helper()
	it := find(t, r, id)
	if it.State != st || !strings.Contains(it.Detail+it.Fix, sub) {
		t.Errorf("%s: estado %s (quero %s), texto %q / %q (quero conter %q)", id, it.State, st, it.Detail, it.Fix, sub)
	}
}

func outboundFake(open, blocked []string) func(context.Context, string) (ProbeResult, error) {
	return func(_ context.Context, target string) (ProbeResult, error) {
		r := ProbeResult{Target: target, State: ProbeInconclusive}
		for _, o := range open {
			if o == target {
				r.State, r.Banner = ProbeOpen, "220 smtp.test ESMTP"
			}
		}
		for _, b := range blocked {
			if b == target {
				r.State, r.Detail = ProbeBlocked, "a conexão não foi aceita"
			}
		}
		return r, nil
	}
}

// mtaSTSClient sends every request to the test server, whatever the host in the URL.
func mtaSTSClient(srv *httptest.Server) *http.Client {
	c := srv.Client()
	inner := c.Transport
	c.Transport = rtFunc(func(r *http.Request) (*http.Response, error) {
		r = r.Clone(r.Context())
		r.URL.Host = srv.Listener.Addr().String()
		return inner.RoundTrip(r)
	})
	return c
}

type rtFunc func(*http.Request) (*http.Response, error)

func (f rtFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func world(t *testing.T) (Input, *fakeDNS) {
	t.Helper()
	pool, cert := testPKI(t, 90*24*time.Hour, tHost)
	p := rsaP(t, 2048)
	dns := goodDNS(p)
	a25 := listen(t, mailSrv{banner: tHost, ehlo: tHost, starttls: true, cert: cert})
	a465 := listen(t, mailSrv{banner: tHost, ehlo: tHost, implicit: true, cert: cert})
	a993 := listen(t, mailSrv{banner: tHost, ehlo: tHost, implicit: true, cert: cert})
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte("version: STSv1\r\nmode: testing\r\nmx: " + tHost + "\r\nmax_age: 86400\r\n"))
	}))
	t.Cleanup(srv.Close)
	in := Input{
		Domain: tDomain, Host: tHost, IPv4: tIP,
		Expected: []Record{{Type: "TXT", Name: "mail2026._domainkey." + tDomain, Value: "v=DKIM1; k=rsa; p=" + p}},
		Resolver: dns, Roots: pool, HTTP: mtaSTSClient(srv),
		Dialer:   &fakeDialer{routes: map[string]string{tIP + ":25": a25, tIP + ":465": a465, tIP + ":993": a993}},
		Outbound: outboundFake([]string{TargetGmail, TargetOutlook, TargetControl}, nil),
	}
	in.defaults()
	return in, dns
}

func TestCheckAllGood(t *testing.T) {
	in, _ := world(t)
	r := Check(context.Background(), in)
	for _, it := range r.Items {
		switch it.ID {
		case "blacklist", "open-relay":
			if it.State != Skip {
				t.Errorf("%s deveria ser skip: %+v", it.ID, it)
			}
		default:
			if it.State != OK {
				t.Errorf("%s: %s %q %q", it.ID, it.State, it.Detail, it.Fix)
			}
		}
	}
	if !r.Summary.Ready || r.Summary.Error != 0 {
		t.Errorf("resumo: %+v", r.Summary)
	}
	if bl := find(t, r, "blacklist"); !strings.Contains(bl.Detail, "8.8.8.8") {
		t.Error("a explicação da blacklist deveria dizer por que não usa DNS público")
	}
}

func TestCheckBrokenWorld(t *testing.T) {
	in, dns := world(t)
	dns.addr = map[string][]string{tIP: {"ec2-192-0-2-10.compute-1.amazonaws.com."}}
	dns.txt[tDomain] = []string{"v=spf1 mx -all", "v=spf1 a -all"}
	delete(dns.txt, "_dmarc."+tDomain)
	dns.txt["mail2026._domainkey."+tDomain] = []string{"v=DKIM1; k=rsa; p=AAAA"}
	in.Outbound = outboundFake([]string{TargetControl}, []string{TargetGmail, TargetOutlook})
	r := Check(context.Background(), in)
	want(t, r, "ptr", Error, "nome padrão do provedor")
	want(t, r, "spf", Error, "2 registros SPF")
	want(t, r, "dmarc", Error, "não tem DMARC")
	want(t, r, "dkim", Error, "diferente")
	want(t, r, "outbound25", Error, "bloqueada")
	if r.Summary.Ready {
		t.Error("não pode estar pronto")
	}
	if r.Provider == nil || r.Provider.ID != "aws" || !strings.Contains(r.Provider.Ticket, tHost) || !strings.Contains(r.Provider.Ticket, tIP) {
		t.Fatalf("provedor: %+v", r.Provider)
	}
	if !strings.Contains(find(t, r, "ptr").Fix, "Elastic IP") || !strings.Contains(find(t, r, "outbound25").Fix, "relay") {
		t.Error("o passo a passo do provedor não apareceu")
	}
}

func TestOutboundStates(t *testing.T) {
	in, _ := world(t)
	cases := []struct {
		name          string
		open, blocked []string
		st            State
		sub           string
	}{
		{"aberta", []string{TargetGmail, TargetControl}, nil, OK, "220 smtp.test"},
		{"só o outlook abre", []string{TargetOutlook, TargetControl}, []string{TargetGmail}, OK, ""},
		{"bloqueada", []string{TargetControl}, []string{TargetGmail, TargetOutlook}, Error, "587 funciona"},
		{"sem internet", nil, []string{TargetGmail, TargetOutlook, TargetControl}, Warn, "sem acesso"},
		{"inconclusiva", []string{TargetControl}, []string{TargetGmail}, Warn, "inconclusivo"},
	}
	for _, c := range cases {
		in.Outbound = outboundFake(c.open, c.blocked)
		want(t, Check(context.Background(), in), "outbound25", c.st, c.sub)
	}
	in.Outbound = func(context.Context, string) (ProbeResult, error) { return ProbeResult{}, context.DeadlineExceeded }
	want(t, Check(context.Background(), in), "outbound25", Skip, "agente")
}

func TestSPF(t *testing.T) {
	big := func(n int) []string {
		var parts []string
		for i := range n {
			parts = append(parts, "include:i"+string(rune('a'+i))+".test")
		}
		return parts
	}
	cases := []struct {
		name  string
		txt   map[string][]string
		relay *Relay
		st    State
		sub   string
	}{
		{"ausente", map[string][]string{}, nil, Error, "não tem registro SPF"},
		{"ip4 cidr", map[string][]string{tDomain: {"v=spf1 ip4:192.0.2.0/24 -all"}}, nil, OK, "0 de 10"},
		{"não autoriza", map[string][]string{tDomain: {"v=spf1 ip4:198.51.100.1 -all"}}, nil, Error, "não autoriza"},
		{"include chega ao ip", map[string][]string{tDomain: {"v=spf1 include:a.test -all"}, "a.test": {"v=spf1 ip4:192.0.2.10"}}, nil, OK, "1 de 10"},
		{"mais de 10", map[string][]string{tDomain: {"v=spf1 mx " + strings.Join(big(11), " ") + " -all"}}, nil, Error, "limite é 10"},
		{"sem all", map[string][]string{tDomain: {"v=spf1 mx"}}, nil, Warn, "-all"},
		{"+all", map[string][]string{tDomain: {"v=spf1 mx +all"}}, nil, Warn, "-all"},
		{"redirect", map[string][]string{tDomain: {"v=spf1 redirect=_spf.test"}, "_spf.test": {"v=spf1 ip4:192.0.2.10 -all"}}, nil, OK, ""},
		{"relay sem include", map[string][]string{tDomain: {"v=spf1 mx -all"}}, &Relay{Host: "smtp.relay.test", SPFInclude: "relay.test"}, Error, "include:relay.test"},
		{"relay com include", map[string][]string{tDomain: {"v=spf1 include:relay.test -all"}, "relay.test": {"v=spf1 ip4:203.0.113.0/24 -all"}}, &Relay{SPFInclude: "relay.test"}, OK, ""},
		{"laço", map[string][]string{tDomain: {"v=spf1 include:a.test -all"}, "a.test": {"v=spf1 include:" + tDomain + " ip4:192.0.2.10"}}, nil, OK, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			in, dns := world(t)
			dns.txt = c.txt
			in.Relay = c.relay
			it := checkSPF(context.Background(), &in)
			if it.State != c.st || !strings.Contains(it.Detail+it.Fix, c.sub) {
				t.Errorf("%s %q %q", it.State, it.Detail, it.Fix)
			}
		})
	}
}

func TestSPFLookups(t *testing.T) {
	in, dns := world(t)
	dns.txt = map[string][]string{"a.test": {"v=spf1 include:b.test mx"}, "b.test": {"v=spf1 a ip4:192.0.2.1"}}
	n, err := SPFLookups(context.Background(), in.Resolver, "v=spf1 include:a.test include:b.test ip4:192.0.2.9 -all")
	// a.test(1) + b.test inside it(1) + mx(1) + a(1) in b.test + the top-level b.test(1); a visited name is not walked twice.
	if err != nil || n != 5 {
		t.Errorf("n=%d err=%v", n, err)
	}
}

func TestDKIM(t *testing.T) {
	p2048, p1024 := rsaP(t, 2048), rsaP(t, 1024)
	name := "mail2026._domainkey." + tDomain
	cases := []struct {
		name      string
		published string
		expected  string
		st        State
		sub       string
	}{
		{"igual", "v=DKIM1; k=rsa; p=" + p2048, "v=DKIM1; k=rsa; p=" + p2048, OK, "mesma do servidor"},
		{"espaços do TXT dividido", "v=DKIM1; k=rsa; p=" + p2048[:100] + " " + p2048[100:], "v=DKIM1; k=rsa; p=" + p2048, OK, ""},
		{"cortada", "v=DKIM1; k=rsa; p=" + p2048[:300], "v=DKIM1; k=rsa; p=" + p2048, Error, "diferente"},
		{"1024", "v=DKIM1; k=rsa; p=" + p1024, "v=DKIM1; k=rsa; p=" + p1024, Warn, "1024 bits"},
		{"ed25519 sozinha", "v=DKIM1; k=ed25519; p=AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=", "v=DKIM1; k=ed25519; p=AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=", Warn, "Ed25519"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			in, dns := world(t)
			dns.txt = map[string][]string{name: {c.published}}
			in.Expected = []Record{{Type: "TXT", Name: name, Value: c.expected}}
			it := checkDKIM(context.Background(), &in)
			if it.State != c.st || !strings.Contains(it.Detail+it.Fix, c.sub) {
				t.Errorf("%s %q", it.State, it.Detail)
			}
		})
	}
	in, dns := world(t)
	dns.txt = map[string][]string{}
	if it := checkDKIM(context.Background(), &in); it.State != Error || !strings.Contains(it.Detail, "não existe") {
		t.Errorf("ausente: %+v", it)
	}
	in.Expected = nil
	if it := checkDKIM(context.Background(), &in); it.State != Skip {
		t.Errorf("sem esperado: %+v", it)
	}
}

func TestDMARC(t *testing.T) {
	cases := []struct {
		name string
		txt  map[string][]string
		st   State
		sub  string
	}{
		{"duplicado", map[string][]string{"_dmarc." + tDomain: {"v=DMARC1; p=none", "v=DMARC1; p=reject"}}, Error, "mais de um"},
		{"p inválido", map[string][]string{"_dmarc." + tDomain: {"v=DMARC1; p=talvez"}}, Error, "política válida"},
		{"sem rua", map[string][]string{"_dmarc." + tDomain: {"v=DMARC1; p=quarantine"}}, Warn, "rua="},
		{"rua externo sem autorização", map[string][]string{"_dmarc." + tDomain: {"v=DMARC1; p=none; rua=mailto:x@outro.test"}}, Warn, "não autorizou"},
		{"rua externo autorizado", map[string][]string{"_dmarc." + tDomain: {"v=DMARC1; p=none; rua=mailto:x@outro.test"}, tDomain + "._report._dmarc.outro.test": {"v=DMARC1"}}, OK, "observação"},
		{"reject", map[string][]string{"_dmarc." + tDomain: {"v=DMARC1; p=reject; rua=mailto:d@example.com"}}, OK, "p=reject"},
	}
	for _, c := range cases {
		in, dns := world(t)
		dns.txt = c.txt
		it := checkDMARC(context.Background(), &in)
		if it.State != c.st || !strings.Contains(it.Detail+it.Fix, c.sub) {
			t.Errorf("%s: %s %q", c.name, it.State, it.Detail)
		}
	}
}

func TestMXAndAddress(t *testing.T) {
	in, dns := world(t)
	dns.mx[tDomain] = []*net.MX{{Host: "192.0.2.10.", Pref: 10}}
	if it := checkMX(context.Background(), &in); it.State != Error || !strings.Contains(it.Detail, "número de IP") {
		t.Errorf("mx ip: %+v", it)
	}
	dns.mx[tDomain] = []*net.MX{{Host: "alias.example.com.", Pref: 10}}
	dns.cname = map[string]string{"alias.example.com": tHost + "."}
	if it := checkMX(context.Background(), &in); it.State != Error || !strings.Contains(it.Detail, "CNAME") {
		t.Errorf("mx cname: %+v", it)
	}
	dns.mx[tDomain] = []*net.MX{{Host: "mx.outro.test.", Pref: 10}}
	if it := checkMX(context.Background(), &in); it.State != Warn {
		t.Errorf("mx de outro: %+v", it)
	}
	delete(dns.mx, tDomain)
	if it := checkMX(context.Background(), &in); it.State != Error {
		t.Errorf("sem mx: %+v", it)
	}
	dns.host[tHost] = []string{"198.51.100.7"}
	if it := checkAddress(context.Background(), &in); it.State != Error || !strings.Contains(it.Fix, "nuvem laranja") {
		t.Errorf("A errado: %+v", it)
	}
}

func TestPTR(t *testing.T) {
	cases := []struct {
		name string
		addr []string
		host map[string][]string
		st   State
		sub  string
	}{
		{"sem ptr", nil, nil, Error, "não tem DNS reverso"},
		{"outro nome", []string{"mail.outro.test."}, nil, Error, "deveria ser"},
		{"fcrdns quebrado", []string{tHost + "."}, map[string][]string{}, Error, "nos dois sentidos"},
		{"ok", []string{tHost + "."}, map[string][]string{tHost: {tIP}}, OK, "conferem"},
	}
	for _, c := range cases {
		in, dns := world(t)
		dns.addr = map[string][]string{}
		if c.addr != nil {
			dns.addr[tIP] = c.addr
		}
		if c.host != nil {
			dns.host = c.host
		}
		it, _ := checkPTR(context.Background(), &in)
		if it.State != c.st || !strings.Contains(it.Detail, c.sub) {
			t.Errorf("%s: %s %q", c.name, it.State, it.Detail)
		}
	}
}

func TestGenericPTR(t *testing.T) {
	for name, want := range map[string]bool{
		"ec2-192-0-2-10.compute-1.amazonaws.com":   true,
		"192-0-2-10.static.example.net":            true,
		"10.2.0.192.in-addr.arpa":                  true,
		"vps-12ab.hosted.test":                     true,
		"static.10.2.0.192.clients.your-server.de": true,
		"mail.example.com":                         false,
		"smtp.empresa.com.br":                      false,
		"":                                         false,
	} {
		if got := genericPTR(name, tIP); got != want {
			t.Errorf("%q: %v, quero %v", name, got, want)
		}
	}
}

func TestDetectProvider(t *testing.T) {
	for name, id := range map[string]string{
		"ec2-1-2-3-4.compute-1.amazonaws.com":   "aws",
		"4.3.2.1.bc.googleusercontent.com":      "gcp",
		"vm.westeurope.cloudapp.azure.com":      "azure",
		"host.oraclevcn.com":                    "oracle",
		"static.1.2.3.4.clients.your-server.de": "hetzner",
		"1.2.3.4.vultrusercontent.com":          "vultr",
		"li123-45.members.linode.com":           "linode",
		"vmi123.contaboserver.net":              "contabo",
		"vps-abc.vps.ovh.net":                   "ovh",
		"srv123.hstgr.cloud":                    "hostinger",
		"cloud.locaweb.com.br":                  "locaweb",
		"vm.magalu.cloud":                       "magalu",
		"droplet.digitalocean.com":              "digitalocean",
	} {
		p := DetectProvider(name)
		if p == nil || p.ID != id {
			t.Errorf("%s: %+v, quero %s", name, p, id)
		}
	}
	if DetectProvider("mail.example.com", "") != nil {
		t.Error("não deveria detectar provedor")
	}
	for _, p := range providers {
		if p.PTRHow == "" || p.Port25How == "" || p.Port25 == "" {
			t.Errorf("provedor %s sem textos", p.ID)
		}
	}
}

func TestSMTPChecks(t *testing.T) {
	pool, cert := testPKI(t, 90*24*time.Hour, tHost)
	_, otherCert := testPKI(t, 90*24*time.Hour, "outro.test")
	_, shortCert := testPKI(t, 5*24*time.Hour, tHost)
	_, expired := testPKI(t, -time.Minute, tHost)
	cases := []struct {
		name string
		srv  mailSrv
		st   State
		sub  string
	}{
		{"ok", mailSrv{banner: tHost, ehlo: tHost, starttls: true, cert: cert}, OK, "válido"},
		{"nome errado no certificado", mailSrv{banner: tHost, ehlo: tHost, starttls: true, cert: otherCert}, Warn, "não é válido"},
		{"vence logo", mailSrv{banner: tHost, ehlo: tHost, starttls: true, cert: shortCert}, Warn, "vence em"},
		{"vencido", mailSrv{banner: tHost, ehlo: tHost, starttls: true, cert: expired}, Warn, "venceu"},
		{"sem starttls", mailSrv{banner: tHost, ehlo: tHost, cert: cert}, Error, "STARTTLS"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			in, _ := world(t)
			in.Roots = pool
			in.Dialer = &fakeDialer{routes: map[string]string{tIP + ":25": listen(t, c.srv)}}
			_, tl := checkSMTP25(context.Background(), &in)
			if tl.State != c.st || !strings.Contains(tl.Detail, c.sub) {
				t.Errorf("%s %q", tl.State, tl.Detail)
			}
		})
	}

	// Implicit TLS: a wrong certificate is an error (this is the port users connect to).
	in, _ := world(t)
	in.Roots = pool
	in.Dialer = &fakeDialer{routes: map[string]string{tIP + ":465": listen(t, mailSrv{implicit: true, banner: tHost, ehlo: tHost, cert: otherCert})}}
	if it := checkImplicitTLS(context.Background(), &in, 465, "tls465", "x"); it.State != Error || !strings.Contains(it.Detail, "outro.test") {
		t.Errorf("465: %+v", it)
	}
	in.Dialer = &fakeDialer{}
	if it := checkImplicitTLS(context.Background(), &in, 993, "tls993", "x"); it.State != Error || !strings.Contains(it.Fix, "firewall") {
		t.Errorf("993 fechada: %+v", it)
	}

	// HELO different from the host name; port 25 closed.
	in, _ = world(t)
	in.Roots = pool
	in.Dialer = &fakeDialer{routes: map[string]string{tIP + ":25": listen(t, mailSrv{banner: "localhost", ehlo: "localhost", starttls: true, cert: cert})}}
	if h, _ := checkSMTP25(context.Background(), &in); h.State != Warn || !strings.Contains(h.Detail, "localhost") {
		t.Errorf("helo: %+v", h)
	}
	in.Dialer = &fakeDialer{}
	if h, tl := checkSMTP25(context.Background(), &in); h.State != Error || tl.State != Skip {
		t.Errorf("25 fechada: %+v %+v", h, tl)
	}
}

func TestOpenRelay(t *testing.T) {
	in, _ := world(t)
	in.Dialer = &fakeDialer{routes: map[string]string{tIP + ":25": listen(t, mailSrv{banner: tHost, ehlo: tHost, openRelay: true})}}
	if it := checkOpenRelay(context.Background(), &in); it.State != Error || !strings.Contains(it.Detail, "spam") {
		t.Errorf("aberto: %+v", it)
	}
	in.Dialer = &fakeDialer{routes: map[string]string{tIP + ":25": listen(t, mailSrv{banner: tHost, ehlo: tHost})}}
	if it := checkOpenRelay(context.Background(), &in); it.State != OK {
		t.Errorf("fechado: %+v", it)
	}
	// Through Check, only when asked.
	in.OpenRelay = true
	if find(t, Check(context.Background(), in), "open-relay").State != OK {
		t.Error("Check deveria rodar o teste de relay")
	}
}

func TestMTASTS(t *testing.T) {
	serve := func(h http.HandlerFunc) Input {
		in, _ := world(t)
		srv := httptest.NewTLSServer(h)
		t.Cleanup(srv.Close)
		in.HTTP = mtaSTSClient(srv)
		return in
	}
	txtOf := func(body, ct string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", ct)
			_, _ = w.Write([]byte(body))
		}
	}
	good := "version: STSv1\nmode: enforce\nmx: " + tHost + "\nmax_age: 604800\n"
	cases := []struct {
		name string
		h    http.HandlerFunc
		st   State
		sub  string
	}{
		{"ok enforce", txtOf(good, "text/plain; charset=utf-8"), OK, "enforce"},
		{"curinga", txtOf(strings.Replace(good, tHost, "*.example.com", 1), "text/plain"), OK, ""},
		{"content-type errado", txtOf(good, "text/html"), Error, "text/plain"},
		{"mx não bate", txtOf(strings.Replace(good, tHost, "outro.example.net", 1), "text/plain"), Error, "outro.example.net"},
		{"incompleto", txtOf("mode: enforce\n", "text/plain"), Error, "incompleto"},
		{"404", func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) }, Error, "404"},
		{"redirecionamento", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/outro", http.StatusFound) }, Error, "302"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			in := serve(c.h)
			it := checkMTASTS(context.Background(), &in)
			if it.State != c.st || !strings.Contains(it.Detail, c.sub) {
				t.Errorf("%s %q", it.State, it.Detail)
			}
		})
	}
	in, dns := world(t)
	delete(dns.txt, "_mta-sts."+tDomain)
	if it := checkMTASTS(context.Background(), &in); it.State != Warn || !it.Optional {
		t.Errorf("sem MTA-STS: %+v", it)
	}
}

func TestDNSErrorsBecomeSkip(t *testing.T) {
	in, dns := world(t)
	dns.err = &net.DNSError{Err: "server misbehaving", IsTemporary: true}
	r := Check(context.Background(), in)
	for _, id := range []string{"spf", "dmarc", "mta-sts", "tls-rpt"} {
		if st := find(t, r, id).State; st != Skip {
			t.Errorf("%s: %s (um erro de DNS não pode virar 'não configurado')", id, st)
		}
	}
}

func TestProbeTarget(t *testing.T) {
	banner := listen(t, mailSrv{banner: "smtp.test", ehlo: "smtp.test"})
	silent, _ := net.Listen("tcp", "127.0.0.1:0")
	t.Cleanup(func() { silent.Close() })
	go func() {
		for {
			c, err := silent.Accept()
			if err != nil {
				return
			}
			go func() { time.Sleep(8 * time.Second); c.Close() }()
		}
	}()
	ctx := context.Background()
	d := &fakeDialer{routes: map[string]string{"gmail-smtp-in.l.google.com:25": banner}}
	if r, err := ProbeTarget(ctx, d, TargetGmail); err != nil || r.State != ProbeOpen || !strings.HasPrefix(r.Banner, "220 smtp.test") || r.Port != 25 {
		t.Errorf("aberta: %+v %v", r, err)
	}
	if r, _ := ProbeTarget(ctx, d, TargetOutlook); r.State != ProbeBlocked {
		t.Errorf("recusada: %+v", r)
	}
	d = &fakeDialer{fail: &net.DNSError{Err: "no such host", IsNotFound: true}}
	if r, _ := ProbeTarget(ctx, d, TargetControl); r.State != ProbeInconclusive || !strings.Contains(r.Detail, "DNS") {
		t.Errorf("dns: %+v", r)
	}
	d = &fakeDialer{fail: &net.OpError{Op: "dial", Err: syscall.ENETUNREACH}}
	if r, _ := ProbeTarget(ctx, d, TargetControl); r.State != ProbeBlocked {
		t.Errorf("rede: %+v", r)
	}
	// Destinations are fixed: nothing but the three names is ever dialed.
	d = &fakeDialer{}
	for _, bad := range []string{"", "evil.example:25", "gmail;reboot", "GMAIL", "127.0.0.1:22", "gmail-smtp-in.l.google.com:25", "../x"} {
		if _, err := ProbeTarget(ctx, d, bad); err == nil || ValidTarget(bad) {
			t.Errorf("%q aceito", bad)
		}
	}
	if len(d.dialed) != 0 {
		t.Errorf("discou algo para alvo inválido: %v", d.dialed)
	}
}
