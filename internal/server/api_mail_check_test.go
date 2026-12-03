package server

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/viniciusdev772/br_panel/internal/cloudflare"
	"github.com/viniciusdev772/br_panel/internal/mailcheck"
)

// emptyDNS is a resolver where nothing exists.
type emptyDNS struct{}

func nxd(n string) error { return &net.DNSError{Err: "no such host", Name: n, IsNotFound: true} }

func (emptyDNS) LookupTXT(_ context.Context, n string) ([]string, error)  { return nil, nxd(n) }
func (emptyDNS) LookupMX(_ context.Context, n string) ([]*net.MX, error)  { return nil, nxd(n) }
func (emptyDNS) LookupHost(_ context.Context, n string) ([]string, error) { return nil, nxd(n) }
func (emptyDNS) LookupAddr(_ context.Context, n string) ([]string, error) { return nil, nxd(n) }
func (emptyDNS) LookupCNAME(_ context.Context, n string) (string, error)  { return "", nxd(n) }
func (emptyDNS) LookupSRV(_ context.Context, _, _, n string) (string, []*net.SRV, error) {
	return "", nil, nxd(n)
}

type refusingDialer struct{}

func (refusingDialer) DialContext(context.Context, string, string) (net.Conn, error) {
	return nil, &net.OpError{Op: "dial", Err: context.DeadlineExceeded}
}

type refusingTransport struct{}

func (refusingTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, context.DeadlineExceeded
}

// fakeCF is a tiny Cloudflare API: one zone (example.com) with records kept in memory.
type fakeCF struct {
	*httptest.Server
	mu   sync.Mutex
	recs []map[string]any
	next int
}

func newFakeCF(t *testing.T) *fakeCF {
	f := &fakeCF{}
	f.Server = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.Close)
	return f
}

func (f *fakeCF) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := func(v any) {
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": v})
	}
	switch {
	case r.Method == "GET" && r.URL.Path == "/zones":
		if r.URL.Query().Get("name") == "example.com" {
			out([]map[string]string{{"id": "z1"}})
			return
		}
		out([]map[string]string{})
	case r.Method == "GET" && strings.HasSuffix(r.URL.Path, "/dns_records"):
		q := r.URL.Query()
		list := []map[string]any{}
		for _, x := range f.recs {
			if x["type"] == q.Get("type") && x["name"] == q.Get("name") {
				list = append(list, x)
			}
		}
		out(list)
	case r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/dns_records"):
		var x map[string]any
		_ = json.NewDecoder(r.Body).Decode(&x)
		f.next++
		x["id"] = "r" + strconv.Itoa(f.next)
		f.recs = append(f.recs, x)
		out(x)
	case r.Method == "PUT":
		var x map[string]any
		_ = json.NewDecoder(r.Body).Decode(&x)
		id := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
		for i := range f.recs {
			if f.recs[i]["id"] == id {
				x["id"] = id
				f.recs[i] = x
			}
		}
		out(x)
	default:
		http.NotFound(w, r)
	}
}

func (f *fakeCF) has(typ, name string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, x := range f.recs {
		if x["type"] == typ && x["name"] == name {
			return true
		}
	}
	return false
}

func (f *fakeCF) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.recs)
}

func mailCheckRig(t *testing.T) (*Server, http.Handler, *http.Cookie, string) {
	s, h, c, csrf, _ := mailRig(t)
	set := s.settings()
	set.PublicIP = "192.0.2.10"
	if err := s.applySettings(set); err != nil {
		t.Fatal(err)
	}
	s.mailTune = func(in *mailcheck.Input) {
		in.Resolver = emptyDNS{}
		in.Dialer = refusingDialer{}
		in.HTTP = &http.Client{Transport: refusingTransport{}}
		in.Outbound = func(_ context.Context, target string) (mailcheck.ProbeResult, error) {
			st := mailcheck.ProbeBlocked
			if target == mailcheck.TargetControl {
				st = mailcheck.ProbeOpen
			}
			return mailcheck.ProbeResult{Target: target, State: st}, nil
		}
	}
	return s, h, c, csrf
}

func TestMailCheckAndDNSRoutesNeedSessionAndCSRF(t *testing.T) {
	_, h, c, _ := mailCheckRig(t)
	for _, p := range []string{"/apps/mail/mail/dns", "/apps/mail/mail/extras"} {
		if w := do(h, "POST", p, url.Values{}); w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/login" {
			t.Errorf("%s sem sessão: %d", p, w.Code)
		}
		if w := do(h, "POST", p, url.Values{}, c); w.Code != http.StatusForbidden {
			t.Errorf("%s sem CSRF: %d", p, w.Code)
		}
		if w := do(h, "GET", p, nil, c); w.Code == http.StatusOK {
			t.Errorf("GET %s não pode agir", p)
		}
	}
	for _, p := range []string{"/api/v1/apps/mail/mail/check", "/api/v1/apps/mail/mail/zone"} {
		if w := do(h, "GET", p, nil); w.Code != http.StatusSeeOther {
			t.Errorf("%s sem sessão: %d", p, w.Code)
		}
	}
}

func TestMailCheckIsCachedAndForced(t *testing.T) {
	_, h, c, csrf := mailCheckRig(t)
	mailPost(h, c, csrf, "/apps/mail/mail/provision", nil)

	get := func(q string) mailCheckReply {
		w := do(h, "GET", "/api/v1/apps/mail/mail/check"+q, nil, c)
		var v mailCheckReply
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &v) != nil {
			t.Fatalf("check%s: %d %s", q, w.Code, w.Body.String())
		}
		return v
	}
	first := get("")
	if first.Cached || first.Host != "mail.example.com" || first.Domain != "example.com" || len(first.Items) < 15 {
		t.Fatalf("primeira: %+v", first)
	}
	byID := map[string]mailcheck.Item{}
	for _, it := range first.Items {
		byID[it.ID] = it
	}
	if byID["outbound25"].State != mailcheck.Error {
		t.Errorf("porta 25 bloqueada pelo teste: %+v", byID["outbound25"])
	}
	if byID["dkim"].State == mailcheck.Skip {
		t.Errorf("o DKIM esperado vem do servidor: %+v", byID["dkim"])
	}
	if first.Summary.Ready {
		t.Error("com a porta 25 bloqueada não está pronto")
	}
	if second := get(""); !second.Cached {
		t.Error("a segunda leitura vem do cache")
	}
	if forced := get("?force=1"); forced.Cached {
		t.Error("force=1 confere de novo")
	}
}

func TestMailCheckNeedsPublicIP(t *testing.T) {
	s, h, c, _, _ := mailRig(t)
	_ = s
	if w := do(h, "GET", "/api/v1/apps/mail/mail/check", nil, c); w.Code != http.StatusUnprocessableEntity {
		t.Errorf("sem IP público: %d %s", w.Code, w.Body.String())
	}
}

func TestMailDNSNeedsCloudflare(t *testing.T) {
	s, h, c, csrf := mailCheckRig(t)
	mailPost(h, c, csrf, "/apps/mail/mail/provision", nil)
	s.mailCFClient = func() *cloudflare.Client { return nil }
	r := mailPost(h, c, csrf, "/apps/mail/mail/dns", nil)
	if r.Code != http.StatusUnprocessableEntity || !strings.Contains(r.Body, "Cloudflare") {
		t.Errorf("sem Cloudflare: %d %s", r.Code, r.Body)
	}
}

func TestMailDNSCreatesRecordsInCloudflare(t *testing.T) {
	s, h, c, csrf := mailCheckRig(t)
	mailPost(h, c, csrf, "/apps/mail/mail/provision", nil)
	cf := newFakeCF(t)
	s.mailCFClient = func() *cloudflare.Client {
		cl := cloudflare.New("", "token-de-exemplo-123")
		cl.Base = cf.URL
		return cl
	}
	type reply struct {
		OK    bool
		Error string
		Items []mailDNSItem
	}
	run := func() reply {
		r := mailPost(h, c, csrf, "/apps/mail/mail/dns", nil)
		var v reply
		if err := json.Unmarshal([]byte(r.Body), &v); err != nil || r.Code != http.StatusOK || !v.OK {
			t.Fatalf("dns: %d %s", r.Code, r.Body)
		}
		return v
	}
	v := run()
	states := map[string]int{}
	for _, it := range v.Items {
		states[it.State]++
		if it.Type == "PTR" {
			t.Error("PTR nunca é criado")
		}
	}
	if states["created"] < 8 || states["refused"] != 0 {
		t.Errorf("primeira vez: %v", states)
	}
	for _, want := range [][2]string{{"MX", "example.com"}, {"A", "mail.example.com"}, {"TXT", "example.com"}, {"TXT", "_dmarc.example.com"}, {"CNAME", "mta-sts.example.com"}} {
		if !cf.has(want[0], want[1]) {
			t.Errorf("faltou %v na Cloudflare", want)
		}
	}
	n := cf.count()
	v = run()
	for _, it := range v.Items {
		if it.State != "ok" {
			t.Errorf("segunda vez deveria estar tudo certo: %+v", it)
		}
	}
	if cf.count() != n {
		t.Errorf("a segunda vez não cria nada: %d -> %d", n, cf.count())
	}
}

func TestMailDNSRefusesForeignZone(t *testing.T) {
	s, h, c, csrf := mailCheckRig(t)
	mailPost(h, c, csrf, "/apps/mail/mail/provision", nil)
	cf := newFakeCF(t)
	s.mailCFClient = func() *cloudflare.Client {
		cl := cloudflare.New("", "token-de-exemplo-123")
		cl.Base = cf.URL
		return cl
	}
	// The mail domain is not a zone of the account.
	a, _ := s.store.Get("mail")
	a.Env = strings.Replace(a.Env, "MAIL_DOMAIN=example.com", "MAIL_DOMAIN=example.org", 1)
	a.Domain = "mail.example.org"
	if err := s.store.UpdateConfig(a); err != nil {
		t.Fatal(err)
	}
	r := mailPost(h, c, csrf, "/apps/mail/mail/dns", nil)
	if r.Code == http.StatusOK && !strings.Contains(r.Body, "refused") {
		t.Errorf("zona de outra conta: %d %s", r.Code, r.Body)
	}
	if cf.count() != 0 {
		t.Error("nada pode ser criado")
	}
}

func TestMailExtrasAddsDomains(t *testing.T) {
	s, h, c, csrf := mailCheckRig(t)
	mailPost(h, c, csrf, "/apps/mail/mail/provision", nil)
	s.mailCFClient = func() *cloudflare.Client { return nil }

	r := mailPost(h, c, csrf, "/apps/mail/mail/extras", nil)
	if r.Code != http.StatusOK {
		t.Fatalf("extras: %d %s", r.Code, r.Body)
	}
	a, _ := s.store.Get("mail")
	if !a.Web.HasDomain("mta-sts.example.com") || a.Web.HasDomain("autoconfig.example.com") {
		t.Errorf("só o mta-sts: %+v", a.Web.Domains)
	}
	if !strings.Contains(r.Body, "CNAME") {
		t.Errorf("avisa do DNS: %s", r.Body)
	}
	r = mailPost(h, c, csrf, "/apps/mail/mail/extras", url.Values{"autoconfig": {"on"}})
	a, _ = s.store.Get("mail")
	if r.Code != http.StatusOK || !a.Web.HasDomain("autoconfig.example.com") || !a.Web.HasDomain("autodiscover.example.com") || len(a.Web.Domains) != 3 {
		t.Errorf("autoconfig: %d %+v", r.Code, a.Web.Domains)
	}
	r = mailPost(h, c, csrf, "/apps/mail/mail/extras", url.Values{"autoconfig": {"on"}})
	if !strings.Contains(r.Body, "já estavam") {
		t.Errorf("repetir não muda nada: %s", r.Body)
	}
	var v mailView
	w := do(h, "GET", "/api/v1/apps/mail/mail", nil, c)
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil || len(v.Extras) != 3 || !v.Extras[0].Added {
		t.Errorf("a leitura mostra os extras: %s", w.Body.String())
	}
	foundCNAME := false
	for _, rec := range v.Records {
		if rec.Type == "CNAME" && rec.Name == "mta-sts.example.com" && rec.Value == "mail.example.com." {
			foundCNAME = true
		}
	}
	if !foundCNAME {
		t.Error("a lista de registros tem o CNAME do mta-sts")
	}
}

func TestMailZoneFile(t *testing.T) {
	_, h, c, csrf := mailCheckRig(t)
	mailPost(h, c, csrf, "/apps/mail/mail/provision", nil)
	w := do(h, "GET", "/api/v1/apps/mail/mail/zone", nil, c)
	body := w.Body.String()
	if w.Code != http.StatusOK || !strings.Contains(w.Header().Get("Content-Disposition"), "example.com.zone") ||
		!strings.Contains(body, "example.com. 3600 IN MX 10 mail.example.com.") || !strings.Contains(body, "mail.example.com. 3600 IN A 192.0.2.10") {
		t.Errorf("zona: %d %s", w.Code, body)
	}
}

func TestSPFMechanisms(t *testing.T) {
	got := spfMechanisms("v=spf1 mx a:x.example.com include:amazonses.com ~all")
	if strings.Join(got, ",") != "mx,a:x.example.com,include:amazonses.com" {
		t.Errorf("%v", got)
	}
	if relaySPFInclude("email-smtp.sa-east-1.amazonaws.com") != "amazonses.com" || relaySPFInclude("evil.com") != "" {
		t.Error("include do relay")
	}
}
