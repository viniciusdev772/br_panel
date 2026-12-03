package mailserver

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func baseConfig() Config {
	return Config{Hostname: "mail.example.com", Domain: "example.com", CertFile: "/etc/stalwart/tls/fullchain.pem", KeyFile: "/etc/stalwart/tls/privkey.pem",
		CertReady: true, BackupDir: "/var/backups/stalwart", PublicIP: "203.0.113.10"}
}

func states(r *Result) map[string]string {
	m := map[string]string{}
	for _, s := range r.Steps {
		m[s.Name] = s.State
	}
	return m
}

func TestProvisionFromScratchAndAgain(t *testing.T) {
	f := newFake(t)
	c := f.client()
	res, err := c.Provision(context.Background(), baseConfig())
	if err != nil {
		t.Fatal(err)
	}
	if res.Failed() {
		t.Fatalf("passos com erro: %+v", res.Steps)
	}
	// What the server must now hold.
	dom := f.byName("Domain", "example.com")
	if dom == nil {
		t.Fatal("sem domínio")
	}
	dk := dom.obj("dkimManagement")
	if dk.str("@type") != "Automatic" || dk.str("rsaKeySize") != "rsa2048" || dk.obj("algorithms")["Dkim1RsaSha256"] != true {
		t.Errorf("DKIM: %+v", dk)
	}
	if dom.str("reportAddressUri") != "mailto:postmaster@example.com" {
		t.Errorf("relatórios: %v", dom["reportAddressUri"])
	}
	if f.singles["SystemSettings"].str("defaultHostname") != "mail.example.com" || f.singles["SystemSettings"].str("defaultDomainId") != dom.str("id") {
		t.Errorf("sistema: %+v", f.singles["SystemSettings"])
	}
	if sm := f.singles["SystemSettings"].obj("services").obj("smtp"); sm["cleartext"] != true {
		t.Errorf("submission anunciada: %+v", sm)
	}
	if f.singles["SystemSettings"].obj("services").obj("imap")["cleartext"] != false {
		t.Error("o outro serviço não pode mudar")
	}
	cert := f.Objects("Certificate")
	if len(cert) != 1 {
		t.Fatalf("certificados: %d", len(cert))
	}
	for _, raw := range cert {
		o := object(raw)
		if o.obj("certificate").str("@type") != "File" || o.obj("certificate").str("filePath") != "/etc/stalwart/tls/fullchain.pem" || o.obj("privateKey").str("filePath") != "/etc/stalwart/tls/privkey.pem" {
			t.Errorf("certificado: %+v", o)
		}
		if f.singles["SystemSettings"].str("defaultCertificateId") != o.str("id") {
			t.Error("certificado padrão")
		}
	}
	sub := f.byName("NetworkListener", "submission")
	if sub == nil || sub.str("protocol") != "smtp" || sub.obj("bind")["[::]:587"] != true || sub["implicitTls"] != false {
		t.Errorf("listener 587: %+v", sub)
	}
	if !res.RestartNeeded {
		t.Error("um listener novo pode pedir reinício")
	}
	if f.singles["Http"].str("clientIpSource") != "xForwardedFor" {
		t.Error("clientIpSource")
	}
	// The webmail (Bulwark) calls JMAP from another address: without this the browser blocks it.
	if v, _ := f.singles["Http"]["usePermissiveCors"].(bool); !v {
		t.Errorf("usePermissiveCors: %+v", f.singles["Http"])
	}
	if bt := f.singles["DataRetention"].obj("backupTarget"); bt.str("@type") != "FileSystem" || bt.str("path") != "/var/backups/stalwart" {
		t.Errorf("backup: %+v", bt)
	}
	if f.singles["MtaSts"].str("mode") != "testing" {
		t.Error("MTA-STS")
	}
	pm := f.byName("Account", "postmaster")
	if pm == nil || len(res.Postmaster) != 24 || !hasAliasNamed(pm, "abuse") {
		t.Errorf("postmaster: %+v senha=%d", pm, len(res.Postmaster))
	}
	if res.PTR == nil || res.PTR.IP != "203.0.113.10" || res.PTR.Name != "mail.example.com" {
		t.Errorf("PTR: %+v", res.PTR)
	}
	if !HasRSA2048(res.DKIM) {
		t.Errorf("DKIM lido: %+v", res.DKIM)
	}

	// Second run: nothing is created twice, nothing changes, no new password.
	before := map[string]int{}
	for _, typ := range []string{"Domain", "Certificate", "NetworkListener", "Account", "MtaRoute"} {
		before[typ] = f.count(typ)
	}
	res2, err := c.Provision(context.Background(), baseConfig())
	if err != nil || res2.Failed() {
		t.Fatalf("segunda execução: %v %+v", err, res2)
	}
	for typ, n := range before {
		if f.count(typ) != n {
			t.Errorf("%s: %d -> %d", typ, n, f.count(typ))
		}
	}
	for name, st := range states(res2) {
		if st == StateCreated || st == StateUpdated {
			t.Errorf("a segunda execução mexeu em %q (%s)", name, st)
		}
	}
	if res2.Postmaster != "" || res2.RestartNeeded {
		t.Errorf("segunda execução: senha=%q reinício=%v", res2.Postmaster, res2.RestartNeeded)
	}
	// The administrator password only ever travels in the Authorization header, never in a body.
	for _, b := range f.requests() {
		if strings.Contains(b, f.Password) {
			t.Fatal("a senha do administrador apareceu no corpo de um pedido")
		}
	}
}

func TestProvisionRecords(t *testing.T) {
	f := newFake(t)
	res, err := f.client().Provision(context.Background(), baseConfig())
	if err != nil {
		t.Fatal(err)
	}
	by := map[string][]Record{}
	for _, r := range res.Records {
		by[r.Purpose] = append(by[r.Purpose], r)
	}
	if mx := by[PurposeMX]; len(mx) != 1 || mx[0].Name != "example.com" || mx[0].Value != "mail.example.com" || mx[0].Priority != 10 {
		t.Errorf("MX: %+v", mx)
	}
	spf := by[PurposeSPF]
	if len(spf) != 2 || spf[0].Name != "example.com" || spf[0].Value != "v=spf1 mx -all" || spf[1].Name != "mail.example.com" {
		t.Errorf("SPF: %+v", spf)
	}
	dkim := by[PurposeDKIM]
	if len(dkim) != 1 || dkim[0].Name != "rsa2026._domainkey.example.com" || !strings.HasPrefix(dkim[0].Value, "v=DKIM1; k=rsa; p=") {
		t.Fatalf("DKIM: %+v", dkim)
	}
	// A 2048-bit key does not fit one 255-byte string: it is handed over already split, and
	// joined it is the same text.
	if len(dkim[0].Chunks) < 2 || strings.Join(dkim[0].Chunks, "") != dkim[0].Value {
		t.Errorf("TXT dividido: %d pedaços", len(dkim[0].Chunks))
	}
	for _, ch := range dkim[0].Chunks {
		if len(ch) > 255 {
			t.Errorf("pedaço de %d bytes", len(ch))
		}
	}
	if d := by[PurposeDMARC]; len(d) != 1 || d[0].Name != "_dmarc.example.com" || !strings.Contains(d[0].Value, "rua=mailto:postmaster@example.com") {
		t.Errorf("DMARC: %+v", d)
	}
	if len(by[PurposeMTASTS]) != 1 || len(by[PurposeTLSRPT]) != 1 || len(by[PurposeSRV]) != 1 || len(by[PurposeAutoconf]) != 1 {
		t.Errorf("registros: %+v", by)
	}
	if s := by[PurposeSRV][0]; s.Name != "_imaps._tcp.example.com" || s.Value != "1 993 mail.example.com" || s.Priority != 0 {
		t.Errorf("SRV: %+v", s)
	}
	if k := res.DKIM[0]; k.Algorithm != "rsa" || k.Bits != 2048 || k.Selector != "rsa2026" {
		t.Errorf("chave: %+v", k)
	}
}

func TestProvisionCertificatePendingThenReady(t *testing.T) {
	f := newFake(t)
	c := f.client()
	cfg := baseConfig()
	cfg.CertReady = false
	res, err := c.Provision(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	if st := states(res)["Certificado TLS"]; st != StatePending {
		t.Errorf("sem certificado: %s", st)
	}
	if res.Failed() || f.count("Certificate") != 0 {
		t.Errorf("sem certificado nada falha nem é criado: %+v", res.Steps)
	}
	if _, ok := f.singles["SystemSettings"]["defaultCertificateId"]; ok {
		t.Error("sem certificado não há padrão")
	}
	cfg.CertReady = true
	res, err = c.Provision(context.Background(), cfg)
	if err != nil || states(res)["Certificado TLS"] != StateCreated || f.count("Certificate") != 1 {
		t.Errorf("com certificado: %v %+v", err, res.Steps)
	}
}

func TestProvisionRelay(t *testing.T) {
	f := newFake(t)
	c := f.client()
	cfg := baseConfig()
	cfg.Relay = &Relay{Host: "smtp.relay.example", Port: 587, User: "apikey", PasswordEnv: "MAIL_RELAY_PASSWORD"}
	if res, err := c.Provision(context.Background(), cfg); err != nil || res.Failed() {
		t.Fatalf("%v %+v", err, res)
	}
	rt := f.byName("MtaRoute", "smarthost")
	if rt == nil || rt.str("@type") != "Relay" || rt.str("host") != "smtp.relay.example" || rt["port"] != float64(587) {
		t.Fatalf("rota: %+v", rt)
	}
	au := rt.obj("auth")
	if au.str("@type") != "Basic" || au.str("username") != "apikey" || au.obj("secret").str("@type") != "EnvironmentVariable" || au.obj("secret").str("variableName") != "MAIL_RELAY_PASSWORD" {
		t.Errorf("auth: %+v", au)
	}
	if !strings.Contains(string(mustJSON(f.singles["MtaOutboundStrategy"]["route"])), "'smarthost'") {
		t.Errorf("estratégia: %+v", f.singles["MtaOutboundStrategy"])
	}
	// Again: nothing new.
	routes := f.count("MtaRoute")
	res, _ := c.Provision(context.Background(), cfg)
	if f.count("MtaRoute") != routes || states(res)["Relay de saída"] != StateOK {
		t.Errorf("repetição: %+v", states(res))
	}
	// Port changed: the route is updated, not duplicated.
	cfg.Relay.Port = 465
	res, _ = c.Provision(context.Background(), cfg)
	if f.count("MtaRoute") != routes || states(res)["Relay de saída"] != StateUpdated || f.byName("MtaRoute", "smarthost")["implicitTls"] != true {
		t.Errorf("troca de porta: %+v %+v", states(res), f.byName("MtaRoute", "smarthost"))
	}
	// The secret itself is never sent: only the name of the variable.
	for _, b := range f.requests() {
		if strings.Contains(b, "senha-do-relay") {
			t.Fatal("a senha do relay foi enviada")
		}
	}
	// Relay removed: delivery goes back to direct.
	cfg.Relay = nil
	res, _ = c.Provision(context.Background(), cfg)
	if states(res)["Relay de saída"] != StateUpdated || strings.Contains(string(mustJSON(f.singles["MtaOutboundStrategy"]["route"])), "smarthost") {
		t.Errorf("relay desligado: %+v", states(res))
	}
}

func TestProvisionKeepsCustomOutboundRoutes(t *testing.T) {
	f := newFake(t)
	custom := map[string]any{"else": "'other'"}
	f.singles["MtaOutboundStrategy"]["route"] = custom
	cfg := baseConfig()
	cfg.Relay = &Relay{Host: "smtp.relay.example"}
	res, err := f.client().Provision(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	if states(res)["Relay de saída"] != StateWarning || !strings.Contains(string(mustJSON(f.singles["MtaOutboundStrategy"]["route"])), "other") {
		t.Errorf("a regra personalizada precisa ficar: %+v", states(res))
	}
}

func TestProvisionNeverLowersMTASTS(t *testing.T) {
	f := newFake(t)
	f.singles["MtaSts"]["mode"] = "enforce"
	if _, err := f.client().Provision(context.Background(), baseConfig()); err != nil {
		t.Fatal(err)
	}
	if f.singles["MtaSts"].str("mode") != "enforce" {
		t.Error("o modo enforce foi rebaixado")
	}
	f.singles["MtaSts"]["mode"] = "disabled"
	if _, err := f.client().Provision(context.Background(), baseConfig()); err != nil {
		t.Fatal(err)
	}
	if f.singles["MtaSts"].str("mode") != "testing" {
		t.Error("desligado deveria passar a testing")
	}
}

func TestProvisionRepairsWeakDKIM(t *testing.T) {
	f := newFake(t)
	f.add("Domain", object{"name": "example.com", "dkimManagement": map[string]any{"@type": "Automatic", "algorithms": map[string]any{"Dkim1Ed25519Sha256": true}}})
	res, err := f.client().Provision(context.Background(), baseConfig())
	if err != nil {
		t.Fatal(err)
	}
	if f.count("Domain") != 1 {
		t.Fatalf("domínio duplicado: %d", f.count("Domain"))
	}
	dk := f.byName("Domain", "example.com").obj("dkimManagement")
	if dk.obj("algorithms")["Dkim1RsaSha256"] != true || dk.str("rsaKeySize") != "rsa2048" {
		t.Errorf("RSA não foi ligado: %+v", dk)
	}
	_ = res
}

func TestProvisionExistingListener587AndAbuseAccount(t *testing.T) {
	f := newFake(t)
	f.add("NetworkListener", object{"name": "mine", "protocol": "smtp", "bind": map[string]any{"0.0.0.0:587": true}})
	res, err := f.client().Provision(context.Background(), baseConfig())
	if err != nil {
		t.Fatal(err)
	}
	if f.byName("NetworkListener", "submission") != nil || res.RestartNeeded {
		t.Error("já havia um listener na 587")
	}
}

func TestProvisionStepErrorsAreReportedAndTheRestContinues(t *testing.T) {
	f := newFake(t)
	f.FailCreate["NetworkListener"] = true
	res, err := f.client().Provision(context.Background(), baseConfig())
	if err != nil {
		t.Fatal(err)
	}
	if !res.Failed() || states(res)["Porta 587 (envio dos programas de e-mail)"] != StateError {
		t.Fatalf("o erro precisa aparecer: %+v", res.Steps)
	}
	if f.byName("Account", "postmaster") == nil || len(res.Records) == 0 {
		t.Error("os passos seguintes precisam rodar")
	}
}

func TestProvisionAuthAndReachability(t *testing.T) {
	f := newFake(t)
	bad, err := New(f.srvURL, "admin", "outra-senha", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := bad.Provision(context.Background(), baseConfig()); !errors.Is(err, ErrAuth) {
		t.Errorf("senha errada: %v", err)
	}
	dead := httptest.NewServer(http.NotFoundHandler())
	url := dead.URL
	dead.Close()
	c, _ := New(url, "admin", "x-senha", nil)
	if _, err := c.Provision(context.Background(), baseConfig()); err == nil || !strings.Contains(err.Error(), "sem resposta") {
		t.Errorf("servidor parado: %v", err)
	}
}

func TestNewRefusesNonInternalAddresses(t *testing.T) {
	for name, u := range map[string]string{
		"https":         "https://127.0.0.1:8080",
		"internet":      "http://203.0.113.9:8080",
		"nome":          "http://mail.example.com:8080",
		"localhost":     "http://localhost:8080",
		"userinfo":      "http://admin:x@127.0.0.1:8080",
		"caminho":       "http://127.0.0.1:8080/admin",
		"consulta":      "http://127.0.0.1:8080/?a=b",
		"vazio":         "",
		"outro esquema": "ftp://127.0.0.1",
		"metadados":     "http://169.254.169.254",
	} {
		if _, err := New(u, "admin", "senha-de-exemplo", nil); err == nil {
			t.Errorf("%s: aceitou %q", name, u)
		}
	}
	for _, ok := range []string{"http://127.0.0.1:3200", "http://10.77.0.2:3200", "http://[::1]:3200", "http://192.168.1.5:8080"} {
		if _, err := New(ok, "admin", "senha-de-exemplo", nil); err != nil {
			t.Errorf("recusou %s: %v", ok, err)
		}
	}
	for name, cred := range map[string][2]string{"sem usuário": {"", "x"}, "sem senha": {"admin", ""}, "dois pontos": {"ad:min", "x"}, "quebra": {"admin", "a\nb"}} {
		if _, err := New("http://127.0.0.1:1", cred[0], cred[1], nil); err == nil {
			t.Errorf("%s: aceitou", name)
		}
	}
}

// A redirect must never carry the credential to another place.
func TestClientDoesNotFollowRedirects(t *testing.T) {
	var hit atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hit.Add(1)
	}))
	defer target.Close()
	redir := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/jmap/", http.StatusTemporaryRedirect)
	}))
	defer redir.Close()
	c, err := New(redir.URL, "admin", "senha-de-exemplo", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Provision(context.Background(), baseConfig()); err == nil {
		t.Error("um redirecionamento não é uma resposta válida")
	}
	if hit.Load() != 0 {
		t.Error("o redirecionamento foi seguido")
	}
}

func TestConfigValidateRefusesHostileValues(t *testing.T) {
	bad := map[string]func(*Config){
		"host com aspas":      func(c *Config) { c.Hostname = `mail.example.com"; x` },
		"host com quebra":     func(c *Config) { c.Hostname = "mail.example.com\nX" },
		"host maiúsculo":      func(c *Config) { c.Hostname = "MAIL.example.com" },
		"host sem ponto":      func(c *Config) { c.Hostname = "localhost" },
		"domínio com barra":   func(c *Config) { c.Domain = "example.com/../x" },
		"domínio vazio":       func(c *Config) { c.Domain = "" },
		"cert relativo":       func(c *Config) { c.CertFile = "tls/fullchain.pem" },
		"cert com ..":         func(c *Config) { c.CertFile = "/etc/../root/x" },
		"backup relativo":     func(c *Config) { c.BackupDir = "backup" },
		"relay host inválido": func(c *Config) { c.Relay = &Relay{Host: "a b;c"} },
		"relay porta":         func(c *Config) { c.Relay = &Relay{Host: "smtp.example.net", Port: 70000} },
		"relay env":           func(c *Config) { c.Relay = &Relay{Host: "smtp.example.net", User: "u", PasswordEnv: "x; rm"} },
		"relay usuário":       func(c *Config) { c.Relay = &Relay{Host: "smtp.example.net", User: "u\nv", PasswordEnv: "A"} },
	}
	for name, mut := range bad {
		cfg := baseConfig()
		mut(&cfg)
		if err := cfg.Validate(); err == nil {
			t.Errorf("%s: aceitou %+v", name, cfg)
		}
	}
	if err := baseConfig().Validate(); err != nil {
		t.Errorf("config válida: %v", err)
	}
	f := newFake(t)
	cfg := baseConfig()
	cfg.Hostname = "mail.example.com\"}"
	if _, err := f.client().Provision(context.Background(), cfg); err == nil || len(f.requests()) != 0 {
		t.Error("nada pode chegar ao servidor com valores inválidos")
	}
}

func TestMailboxes(t *testing.T) {
	f := newFake(t)
	c := f.client()
	if _, err := c.ListMailboxes(context.Background(), "example.com"); !errors.Is(err, ErrNoDomain) {
		t.Errorf("sem domínio: %v", err)
	}
	if _, err := c.Provision(context.Background(), baseConfig()); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	mb, err := c.CreateMailbox(ctx, "example.com", "ana.silva", "senha-de-exemplo-1")
	if err != nil || mb.Email != "ana.silva@example.com" {
		t.Fatalf("criar: %+v %v", mb, err)
	}
	o := f.byName("Account", "ana.silva")
	if o == nil || o.str("@type") != "User" || o.obj("credentials").obj("0").str("secret") != "senha-de-exemplo-1" || o.obj("credentials").obj("0").str("@type") != "Password" {
		t.Errorf("conta: %+v", o)
	}
	if _, err := c.CreateMailbox(ctx, "example.com", "ana.silva", "senha-de-exemplo-1"); !errors.Is(err, ErrMailboxExist) {
		t.Errorf("repetida: %v", err)
	}
	if _, err := c.CreateMailbox(ctx, "example.com", "abuse", "senha-de-exemplo-1"); !errors.Is(err, ErrMailboxExist) {
		t.Errorf("abuse é alias do postmaster: %v", err)
	}
	list, err := c.ListMailboxes(ctx, "example.com")
	if err != nil || len(list) != 2 || list[0].Name != "ana.silva" || list[1].Name != "postmaster" || !list[1].Protected {
		t.Errorf("lista: %+v %v", list, err)
	}
	if err := c.DeleteMailbox(ctx, "example.com", "postmaster"); err == nil {
		t.Error("postmaster não se apaga")
	}
	if err := c.DeleteMailbox(ctx, "example.com", "ana.silva"); err != nil || f.byName("Account", "ana.silva") != nil {
		t.Errorf("apagar: %v", err)
	}
	if err := c.DeleteMailbox(ctx, "example.com", "ana.silva"); !errors.Is(err, ErrMailboxGone) {
		t.Errorf("apagar de novo: %v", err)
	}
	calls := len(f.requests())
	for _, local := range []string{"", "A", "a b", "a@b.com", "a+b", "../x", "a\nb", "a\"b", ".a", "a.", "a..b", strings.Repeat("a", 65), "a;b", "a/b", "é"} {
		if _, err := c.CreateMailbox(ctx, "example.com", local, "senha-de-exemplo-1"); err == nil {
			t.Errorf("aceitou o nome %q", local)
		}
		if err := c.DeleteMailbox(ctx, "example.com", local); err == nil {
			t.Errorf("apagar aceitou %q", local)
		}
	}
	for _, pw := range []string{"", "curta", "9caracter", "com\nquebra-longa-ok", strings.Repeat("a", 129), "tab\tna-senha-longa"} {
		if _, err := c.CreateMailbox(ctx, "example.com", "joao", pw); err == nil {
			t.Errorf("aceitou a senha %q", pw)
		}
	}
	if len(f.requests()) != calls {
		t.Error("entradas inválidas não podem chegar ao servidor")
	}
	for _, dom := range []string{"", "a b.com", "../x", "e.com\"x"} {
		if _, err := c.ListMailboxes(ctx, dom); err == nil {
			t.Errorf("domínio %q", dom)
		}
	}
}

func TestParseZoneEdgeCases(t *testing.T) {
	zone := strings.Join([]string{
		"; comentário",
		"$ORIGIN example.com.",
		"$TTL 3600",
		"@ IN MX 10 mail ; relativo",
		`@ IN TXT "v=spf1 mx -all"`,
		`_dmarc IN TXT "v=DMARC1; p=none; rua=mailto:a@example.com" ; ponto e vírgula entre aspas`,
		"x IN SRV 0 1 993 mail.example.com.",
		"y IN UNKNOWN foo",
		"lixo",
		"",
	}, "\n")
	recs := ParseZone(zone, "example.com")
	if len(recs) != 4 {
		t.Fatalf("registros: %+v", recs)
	}
	if recs[0].Value != "mail.example.com" || recs[0].Name != "example.com" {
		t.Errorf("MX relativo: %+v", recs[0])
	}
	if recs[2].Value != "v=DMARC1; p=none; rua=mailto:a@example.com" || recs[2].Purpose != PurposeDMARC {
		t.Errorf("DMARC: %+v", recs[2])
	}
	if got := (Record{Type: "TXT", Name: "a.example.com", Value: "x"}).String(); got != `a.example.com TXT "x"` {
		t.Errorf("linha: %q", got)
	}
	if ReversePTR("10.0.0.1", "mail.example.com") != nil || ReversePTR("127.0.0.1", "m.example.com") != nil || ReversePTR("lixo", "m.example.com") != nil {
		t.Error("PTR só para IP público")
	}
}

func mustJSON(v any) []byte { return []byte(strings.TrimSpace(fmtJSON(v))) }
