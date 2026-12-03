package server

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/viniciusdev772/br_panel/internal/cloudflare"
	"github.com/viniciusdev772/br_panel/internal/mailcheck"
	"github.com/viniciusdev772/br_panel/internal/mailserver"
	"github.com/viniciusdev772/br_panel/internal/node"
	"github.com/viniciusdev772/br_panel/internal/store"
)

// The mail server screen's diagnosis and DNS helpers: the checklist (internal/mailcheck, cached
// for a minute so the DNS is not hammered), "create the records in Cloudflare" and the extra
// domains MTA-STS and autoconfig need on the app's Nginx.

const (
	mailCheckTTL     = time.Minute
	mailCheckTimeout = 45 * time.Second
	mailDNSTimeout   = 2 * time.Minute
)

// mailCheckCache keeps the last report of each mail server app for mailCheckTTL.
type mailCheckCache struct {
	mu sync.Mutex
	m  map[string]cachedMailCheck
}

type cachedMailCheck struct {
	rep mailcheck.Report
	at  time.Time
}

func (c *mailCheckCache) get(app string, now time.Time) (mailcheck.Report, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.m[app]
	if !ok || now.Sub(e.at) > mailCheckTTL {
		return mailcheck.Report{}, false
	}
	return e.rep, true
}

func (c *mailCheckCache) put(app string, rep mailcheck.Report, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.m == nil {
		c.m = map[string]cachedMailCheck{}
	}
	c.m[app] = cachedMailCheck{rep: rep, at: now}
}

func (c *mailCheckCache) forget(app string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.m, app)
}

// mailExtraNames are the names (relative to the mail domain) served by the app's Nginx for MTA-STS
// and the mail client auto-configuration.
const (
	extraMTASTS     = "mta-sts"
	extraAutoconfig = "autoconfig"
	extraAutodisc   = "autodiscover"
)

// mailExtra is one extra domain of the screen and whether the app already serves it.
type mailExtra struct {
	Name    string `json:"name"`
	Purpose string `json:"purpose"`
	Added   bool   `json:"added"`
}

func (m mailApp) extraDomain(prefix string) string { return prefix + "." + m.domain }

// mailExtras lists the three extra domains and which of them the app already has.
func (m mailApp) mailExtras() []mailExtra {
	out := make([]mailExtra, 0, 3)
	for _, p := range []string{extraMTASTS, extraAutoconfig, extraAutodisc} {
		purpose := mailserver.PurposeAutoconf
		if p == extraMTASTS {
			purpose = mailserver.PurposeMTASTS
		}
		n := m.extraDomain(p)
		out = append(out, mailExtra{Name: n, Purpose: purpose, Added: m.app.Web.HasDomain(n)})
	}
	return out
}

// mailAllRecords is what the person must publish: the zone of the server plus what only the
// panel knows (the address of the server and the names of the extra domains).
func (s *Server) mailAllRecords(m mailApp, zone []mailserver.Record, ip string) []mailserver.Record {
	var out []mailserver.Record
	seen := map[string]bool{}
	add := func(r mailserver.Record) {
		k := strings.ToLower(r.Type + "|" + r.Name + "|" + r.Value)
		if !seen[k] {
			seen[k] = true
			out = append(out, r)
		}
	}
	if a, err := netIP(ip); err == nil {
		t := "A"
		if a.To4() == nil {
			t = "AAAA"
		}
		add(mailserver.Record{Type: t, Name: m.hostname, Value: a.String(), Purpose: mailserver.PurposeOther})
	}
	for _, r := range zone {
		add(r)
	}
	has := func(name string) bool {
		for _, r := range out {
			if strings.EqualFold(r.Name, name) && (r.Type == "CNAME" || r.Type == "A") {
				return true
			}
		}
		return false
	}
	for _, p := range []string{extraMTASTS, extraAutoconfig, extraAutodisc} {
		n := m.extraDomain(p)
		purpose := mailserver.PurposeAutoconf
		if p == extraMTASTS {
			purpose = mailserver.PurposeMTASTS
		}
		if !has(n) {
			add(mailserver.Record{Type: "CNAME", Name: n, Value: m.hostname + ".", Purpose: purpose})
		}
	}
	return out
}

func netIP(s string) (net.IP, error) {
	ip := net.ParseIP(strings.TrimSpace(s))
	if ip == nil || ip.IsLoopback() || ip.IsPrivate() || ip.IsUnspecified() {
		return nil, errors.New("sem IP público")
	}
	return ip, nil
}

// mailZone reads the records from the mail server. It reports whether the server is reachable
// and configured through the error (mailserver.ErrNoDomain when it is not set up yet).
func (s *Server) mailZone(ctx context.Context, m mailApp) ([]mailserver.Record, error) {
	c, err := s.mailClient(m)
	if err != nil {
		return nil, err
	}
	return c.ReadRecords(ctx, m.domain)
}

// mailNode is the server the app runs on.
func (s *Server) mailNode(a store.App) node.Node {
	if !a.Remote() {
		return node.Local{}
	}
	return s.serverNode(a.Node)
}

// relayHosts maps the hosts of well-known relays to what their SPF include is.
var relayHosts = []struct{ suffix, include string }{
	{"amazonaws.com", "amazonses.com"},
	{"sendgrid.net", "sendgrid.net"},
	{"brevo.com", "spf.brevo.com"},
	{"sendinblue.com", "spf.brevo.com"},
	{"mailgun.org", "mailgun.org"},
	{"resend.com", "amazonses.com"},
	{"smtp2go.com", "spf.smtp2go.com"},
	{"postmarkapp.com", "spf.mtasv.net"},
}

func relaySPFInclude(host string) string {
	host = strings.ToLower(host)
	for _, h := range relayHosts {
		if host == h.suffix || strings.HasSuffix(host, "."+h.suffix) {
			return h.include
		}
	}
	return ""
}

func toCheckRecords(recs []mailserver.Record) []mailcheck.Record {
	out := make([]mailcheck.Record, 0, len(recs))
	for _, r := range recs {
		c := mailcheck.Record{Type: r.Type, Name: r.Name, Value: r.Value, Priority: r.Priority}
		if r.Type == "SRV" {
			c.Value = fmt.Sprintf("%d %s", r.Priority, r.Value)
		}
		out = append(out, c)
	}
	return out
}

func (s *Server) mailResolver() mailcheck.Resolver { return net.DefaultResolver }

// mailCheckReply is the report plus whether it came from the one-minute cache.
type mailCheckReply struct {
	mailcheck.Report
	Cached bool   `json:"cached"`
	IP     string `json:"ip"`
}

// handleMailCheck runs the checklist (GET /api/v1/apps/{name}/mail/check[?force=1]).
func (s *Server) handleMailCheck(w http.ResponseWriter, r *http.Request) {
	m, ok := s.mailFor(w, r)
	if !ok {
		return
	}
	ip := s.mailPublicIP(m.app)
	if _, err := netIP(ip); err != nil {
		writeJSONStatus(w, http.StatusUnprocessableEntity, map[string]string{"error": "Não sei o IP público do servidor desta aplicação. Informe-o em Configurações (IP público do servidor) e tente de novo."})
		return
	}
	force := r.URL.Query().Get("force") == "1"
	if !force {
		if rep, ok := s.mailChecks.get(m.app.Name, time.Now()); ok {
			writeJSON(w, mailCheckReply{Report: rep, Cached: true, IP: ip})
			return
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), mailCheckTimeout)
	defer cancel()
	// Without the server's answer the DKIM item says so by itself (no expected records).
	zone, _ := s.mailZone(ctx, m)
	in := mailcheck.Input{Domain: m.domain, Host: m.hostname, IPv4: ip, Expected: toCheckRecords(s.mailAllRecords(m, zone, ip)), Resolver: s.mailResolver()}
	if m.relay != nil {
		in.Relay = &mailcheck.Relay{Host: m.relay.Host, SPFInclude: relaySPFInclude(m.relay.Host)}
	}
	if n := s.mailNode(m.app); n != nil {
		if mp, ok := n.(node.MailProber); ok {
			in.Outbound = mp.MailProbe
		}
	}
	if in.Outbound == nil && m.app.Remote() {
		in.Outbound = func(context.Context, string) (mailcheck.ProbeResult, error) {
			return mailcheck.ProbeResult{}, errors.New("o servidor da aplicação está desconectado")
		}
	}
	if s.mailTune != nil {
		s.mailTune(&in)
	}
	rep := mailcheck.Check(ctx, in)
	s.mailChecks.put(m.app.Name, rep, time.Now())
	writeJSON(w, mailCheckReply{Report: rep, IP: ip})
}

// handleMailZone serves the records as a BIND zone file to import in a DNS panel.
func (s *Server) handleMailZone(w http.ResponseWriter, r *http.Request) {
	m, ok := s.mailFor(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	zone, err := s.mailZone(ctx, m)
	if err != nil {
		http.Error(w, "o servidor de e-mail ainda não informou os registros: "+err.Error(), http.StatusConflict)
		return
	}
	all := s.mailAllRecords(m, zone, s.mailPublicIP(m.app))
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+m.domain+`.zone"`)
	fmt.Fprintf(w, "; Registros de %s (gerados pelo painel). Importe no DNS do domínio.\n$ORIGIN %s.\n", m.domain, m.domain)
	_, _ = w.Write([]byte(mailcheck.BindZone(toCheckRecords(all), 3600)))
}

// ---- Cloudflare ----

// mailDNSItem is one line of the answer of "create the records in Cloudflare".
type mailDNSItem struct {
	Type   string `json:"type"`
	Name   string `json:"name"`
	State  string `json:"state"` // created | updated | ok | refused
	Detail string `json:"detail,omitempty"`
}

type mailDNSReply struct {
	result
	Items []mailDNSItem `json:"items"`
}

// cloudflare is the client of the integration, nil when it is off.
func (s *Server) mailCF() *cloudflare.Client {
	if s.mailCFClient != nil {
		return s.mailCFClient()
	}
	set := s.settings()
	return cloudflare.New(set.CloudflareEmail, set.CloudflareToken)
}

// spfMechanisms are the terms of an SPF policy that grant something (everything but the final "all").
func spfMechanisms(policy string) []string {
	var out []string
	for _, f := range strings.Fields(policy)[1:] {
		l := strings.ToLower(strings.TrimLeft(f, "+-~?"))
		if l == "all" || strings.HasPrefix(l, "redirect=") {
			continue
		}
		out = append(out, f)
	}
	return out
}

func dnsState(res string) string {
	switch res {
	case "criado":
		return "created"
	case "atualizado":
		return "updated"
	}
	return "ok"
}

// pushRecords writes the records through the Cloudflare client and says what happened to each.
// It never deletes and never creates a second SPF (see cloudflare.EnsureSPF).
func (s *Server) pushRecords(ctx context.Context, cf *cloudflare.Client, m mailApp, recs []mailserver.Record) []mailDNSItem {
	var out []mailDNSItem
	count := func(policy string) (int, error) { return mailcheck.SPFLookups(ctx, s.mailResolver(), policy) }
	for _, r := range recs {
		it := mailDNSItem{Type: r.Type, Name: r.Name}
		var err error
		res := ""
		switch {
		case r.Type == "TXT" && strings.HasPrefix(strings.ToLower(r.Value), "v=spf1"):
			mechs := spfMechanisms(r.Value)
			if m.relay != nil && strings.EqualFold(r.Name, m.domain) {
				if inc := relaySPFInclude(m.relay.Host); inc != "" {
					mechs = append(mechs, "include:"+inc)
				}
			}
			res = "já estava correto"
			for _, mech := range mechs {
				var one string
				if one, err = cf.EnsureSPF(ctx, r.Name, mech, count); err != nil {
					break
				}
				if one != "já estava correto" && (res == "já estava correto" || one == "criado") {
					res = one
				}
			}
		default:
			dr := cloudflare.DNSRecord{Type: r.Type, Name: r.Name, Value: strings.TrimSuffix(r.Value, "."), Priority: r.Priority}
			switch r.Type {
			case "TXT":
				dr.Value = r.Value
			case "SRV":
				dr.Value = fmt.Sprintf("%d %s", r.Priority, strings.TrimSuffix(r.Value, "."))
			}
			res, err = cf.Upsert(ctx, dr)
		}
		if err != nil {
			it.State, it.Detail = "refused", err.Error()
		} else {
			it.State = dnsState(res)
		}
		out = append(out, it)
	}
	return out
}

// handleMailDNS creates the records in Cloudflare (POST /apps/{name}/mail/dns).
func (s *Server) handleMailDNS(w http.ResponseWriter, r *http.Request) {
	m, ok := s.mailFor(w, r)
	if !ok {
		return
	}
	fail := func(status int, msg string) {
		w.WriteHeader(status)
		s.render(w, r, page{Error: msg})
	}
	cf := s.mailCF()
	if cf == nil {
		fail(http.StatusUnprocessableEntity, "A integração com a Cloudflare não está ligada. Ligue em Configurações (e-mail e token da Cloudflare) ou crie os registros no painel do seu DNS, copiando da tela.")
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), mailDNSTimeout)
	defer cancel()
	zone, err := s.mailZone(ctx, m)
	if err != nil {
		fail(http.StatusUnprocessableEntity, "O servidor de e-mail ainda não informou os registros ("+err.Error()+"). Use \"Configurar\" primeiro.")
		return
	}
	all := s.mailAllRecords(m, zone, s.mailPublicIP(m.app))
	items := s.pushRecords(ctx, cf, m, all)
	s.mailChecks.forget(m.app.Name)
	var created, updated, refused int
	for _, it := range items {
		switch it.State {
		case "created":
			created++
		case "updated":
			updated++
		case "refused":
			refused++
		}
	}
	reply := mailDNSReply{Items: items}
	reply.OK = refused == 0
	switch {
	case refused == len(items):
		reply.Error = "A Cloudflare não aceitou nenhum registro: " + firstRefusal(items)
	case refused > 0:
		reply.Message = fmt.Sprintf("%d criados, %d atualizados; %d não puderam ser criados (veja o motivo na lista).", created, updated, refused)
	default:
		reply.Message = fmt.Sprintf("Registros na Cloudflare: %d criados, %d atualizados, %d já estavam certos. O PTR (DNS reverso) não é da Cloudflare: peça ao provedor do servidor.", created, updated, len(items)-created-updated)
	}
	s.store.AddEvent("app", m.app.Name, "Registros de e-mail enviados à Cloudflare: "+fmt.Sprint(created)+" criados, "+fmt.Sprint(updated)+" atualizados")
	if reply.Error != "" {
		w.WriteHeader(http.StatusUnprocessableEntity)
	}
	writeJSON(w, reply)
}

func firstRefusal(items []mailDNSItem) string {
	for _, it := range items {
		if it.State == "refused" {
			return it.Detail
		}
	}
	return ""
}

// ---- extra domains (MTA-STS, autoconfig) ----

// handleMailExtras adds mta-sts.<domain> (always) and, when asked, autoconfig.<domain> and
// autodiscover.<domain> as extra domains of the app, so the Nginx of the panel serves them (with a
// certificate) on the Stalwart port: the server answers the MTA-STS policy and the autoconfig file.
func (s *Server) handleMailExtras(w http.ResponseWriter, r *http.Request) {
	m, ok := s.mailFor(w, r)
	if !ok {
		return
	}
	fail := func(status int, msg string) {
		w.WriteHeader(status)
		s.render(w, r, page{Error: msg})
	}
	wanted := []string{extraMTASTS}
	if r.PostFormValue("autoconfig") == "on" {
		wanted = append(wanted, extraAutoconfig, extraAutodisc)
	}
	a := m.app
	web := a.Web
	web.Domains = slices.Clone(web.Domains)
	var added, problems []string
	for _, p := range wanted {
		name := m.extraDomain(p)
		if web.HasDomain(name) {
			continue
		}
		if err := s.addDomain(a, &web, name, "", false, false); err != nil {
			problems = append(problems, name+": "+err.Error())
			continue
		}
		added = append(added, name)
	}
	if len(added) == 0 {
		if len(problems) > 0 {
			fail(http.StatusUnprocessableEntity, "Não adicionei os domínios. "+strings.Join(problems, "; "))
			return
		}
		writeJSON(w, result{OK: true, Message: "Esses domínios já estavam na aplicação."})
		return
	}
	// The DNS must exist before the certificate can be issued: with Cloudflare on, create it now.
	dnsNote := " Crie antes, no DNS do domínio, um CNAME de cada nome apontando para " + m.hostname + " (a tela de e-mail mostra os registros): sem isso o certificado não sai."
	if cf := s.mailCF(); cf != nil {
		ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
		var recs []mailserver.Record
		for _, n := range added {
			recs = append(recs, mailserver.Record{Type: "CNAME", Name: n, Value: m.hostname + "."})
		}
		items := s.pushRecords(ctx, cf, m, recs)
		cancel()
		dnsNote = " Os registros CNAME foram criados na Cloudflare."
		if firstRefusal(items) != "" {
			dnsNote = " Não consegui criar o DNS na Cloudflare (" + firstRefusal(items) + "): crie um CNAME de cada nome apontando para " + m.hostname + "."
		}
	}
	a.Web = web
	applied, err := s.dep.ApplySite(a, true)
	if err != nil {
		fail(http.StatusUnprocessableEntity, "O Nginx recusou a configuração e nada foi salvo: "+err.Error())
		return
	}
	if err := s.store.SetWeb(a.Name, web); err != nil {
		fail(http.StatusInternalServerError, "Falha ao salvar: "+err.Error())
		return
	}
	s.mailChecks.forget(a.Name)
	s.store.AddEvent("app", a.Name, "Domínios de e-mail adicionados: "+strings.Join(added, ", "))
	msg := "Domínios adicionados: " + strings.Join(added, ", ") + "."
	if applied {
		msg += " O certificado é emitido em segundo plano (alguns minutos)."
	} else {
		msg += " Valem a partir do próximo deploy."
	}
	if len(problems) > 0 {
		msg += " Não adicionei: " + strings.Join(problems, "; ") + "."
	}
	writeJSON(w, result{OK: true, Message: msg + dnsNote})
}
