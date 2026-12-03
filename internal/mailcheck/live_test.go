//go:build live

package mailcheck

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Run by hand against public DNS and servers: go test -tags live -run Live -v ./internal/mailcheck
// It is not part of make check (no build tag there, and it needs the network).
//
// dohResolver answers from Google's public DNS-over-HTTPS JSON API, for machines (like CI sandboxes)
// where raw UDP/53 is not available. It is a stand-in for net.Resolver only in this test.
type dohResolver struct{ hc *http.Client }

func (d dohResolver) query(ctx context.Context, name, typ string) ([]string, error) {
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "https://dns.google/resolve?name="+url.QueryEscape(name)+"&type="+typ, nil)
	resp, err := d.hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var out struct {
		Status int
		Answer []struct {
			Type int
			Data string
		}
	}
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, err
	}
	if out.Status == 3 {
		return nil, &net.DNSError{Err: "no such host", Name: name, IsNotFound: true}
	}
	if out.Status != 0 {
		return nil, fmt.Errorf("dns status %d", out.Status)
	}
	want := map[string]int{"TXT": 16, "MX": 15, "A": 1, "AAAA": 28, "PTR": 12, "CNAME": 5, "SRV": 33}[typ]
	var res []string
	for _, a := range out.Answer {
		if a.Type == want {
			res = append(res, a.Data)
		}
	}
	if len(res) == 0 {
		return nil, &net.DNSError{Err: "no such host", Name: name, IsNotFound: true}
	}
	return res, nil
}

func (d dohResolver) LookupTXT(ctx context.Context, n string) ([]string, error) {
	rs, err := d.query(ctx, n, "TXT")
	for i, r := range rs {
		if strings.HasPrefix(r, `"`) { // several strings: join them like a resolver does
			var b strings.Builder
			for _, p := range strings.Split(r, `" "`) {
				b.WriteString(strings.Trim(p, `"`))
			}
			rs[i] = b.String()
		}
	}
	return rs, err
}

func (d dohResolver) LookupMX(ctx context.Context, n string) ([]*net.MX, error) {
	rs, err := d.query(ctx, n, "MX")
	var out []*net.MX
	for _, r := range rs {
		var pref int
		var host string
		fmt.Sscanf(r, "%d %s", &pref, &host)
		out = append(out, &net.MX{Host: host, Pref: uint16(pref)})
	}
	return out, err
}

func (d dohResolver) LookupHost(ctx context.Context, n string) ([]string, error) {
	a, err := d.query(ctx, n, "A")
	aaaa, err6 := d.query(ctx, n, "AAAA")
	if len(a)+len(aaaa) > 0 {
		return append(a, aaaa...), nil
	}
	if err != nil {
		return nil, err
	}
	return nil, err6
}

func (d dohResolver) LookupAddr(ctx context.Context, ip string) ([]string, error) {
	p := net.ParseIP(ip).To4()
	if p == nil {
		return nil, fmt.Errorf("only IPv4 in this test")
	}
	return d.query(ctx, fmt.Sprintf("%d.%d.%d.%d.in-addr.arpa", p[3], p[2], p[1], p[0]), "PTR")
}

func (d dohResolver) LookupCNAME(ctx context.Context, n string) (string, error) {
	rs, err := d.query(ctx, n, "CNAME")
	if err != nil {
		return n + ".", nil
	}
	return rs[0], nil
}

func (d dohResolver) LookupSRV(ctx context.Context, s, p, n string) (string, []*net.SRV, error) {
	rs, err := d.query(ctx, "_"+s+"._"+p+"."+n, "SRV")
	var out []*net.SRV
	for _, r := range rs {
		var pr, w, port int
		var t string
		fmt.Sscanf(r, "%d %d %d %s", &pr, &w, &port, &t)
		out = append(out, &net.SRV{Priority: uint16(pr), Weight: uint16(w), Port: uint16(port), Target: t})
	}
	return "", out, err
}

func liveInput(domain, host string) Input {
	in := Input{Domain: domain, Host: host, IPv4: "192.0.2.10"}
	in.defaults()
	in.Resolver = dohResolver{hc: &http.Client{Timeout: 15 * time.Second}}
	return in
}

func TestLiveGoogleDNS(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	in := liveInput("google.com", "mail.google.com")
	spf := checkSPF(ctx, &in)
	t.Logf("spf google.com: %s | %s", spf.State, spf.Detail)
	if spf.State == Skip {
		t.Skip("DNS indisponível: " + spf.Detail)
	}
	res := walkSPF(ctx, in.Resolver, "google.com", "74.125.0.1")
	t.Logf("spf google.com: %d consultas, %d vazias, autoriza 74.125.0.1=%v, all=%q err=%v", res.Lookups, res.Voids, res.Authorize, res.All, res.Err)
	if res.Lookups == 0 || res.Lookups > 10 || res.Err != nil || !res.Authorize {
		t.Errorf("consultas = %d, err = %v", res.Lookups, res.Err)
	}
	// Google's own policy can be re-counted from its text, and agrees with the walk.
	recs, _ := in.Resolver.LookupTXT(ctx, "google.com")
	for _, r := range spfRecords(recs) {
		n, err := SPFLookups(ctx, in.Resolver, r)
		t.Logf("SPFLookups(%q) = %d %v", r, n, err)
		if err != nil || n != res.Lookups {
			t.Errorf("SPFLookups = %d, %v; esperado %d", n, err, res.Lookups)
		}
	}

	dm := checkDMARC(ctx, &in)
	t.Logf("dmarc google.com: %s | %s", dm.State, dm.Detail)
	if dm.State != OK {
		t.Errorf("DMARC do google.com deveria estar ok: %+v", dm)
	}

	gm := liveInput("gmail.com", "gmail-smtp-in.l.google.com")
	mx := checkMX(ctx, &gm)
	t.Logf("mx gmail.com: %s | %s", mx.State, mx.Detail)
	if mx.State != OK {
		t.Errorf("MX do gmail.com: %+v", mx)
	}
	sts := checkMTASTS(ctx, &gm)
	t.Logf("mta-sts gmail.com: %s | %s", sts.State, sts.Detail)
	if sts.State != OK {
		t.Errorf("MTA-STS do gmail.com: %+v", sts)
	}
	rpt := checkTLSRPT(ctx, &gm)
	t.Logf("tls-rpt gmail.com: %s | %s", rpt.State, rpt.Detail)
	if rpt.State != OK {
		t.Errorf("TLS-RPT do gmail.com: %+v", rpt)
	}

	// DKIM: take the published key of a Google selector as "expected": it exercises the joining
	// of the 255-byte strings and the RSA size reading against a real record.
	found := false
	for _, sel := range []string{"s1024", "s2048"} {
		name := sel + "._domainkey.yahoo.com"
		recs, err := in.Resolver.LookupTXT(ctx, name)
		if err != nil || len(recs) == 0 {
			continue
		}
		in.Expected = []Record{{Type: "TXT", Name: name, Value: recs[0]}}
		dk := checkDKIM(ctx, &in)
		t.Logf("dkim %s: %s | %s (TXT de %d bytes, RSA %d bits)", name, dk.State, dk.Detail, len(recs[0]), rsaBits(parseTags(recs[0])["p"]))
		// s1024 is a real 1024-bit key: it must be read as RSA and flagged as below 2048.
		if sel == "s1024" && (dk.State != Warn || !strings.Contains(dk.Detail, "1024 bits")) {
			t.Errorf("DKIM %s: %+v", name, dk)
		}
		if dk.State == Error || dk.State == Skip {
			t.Errorf("DKIM %s: %+v", name, dk)
		}
		found = true
	}
	if !found {
		t.Log("nenhum seletor DKIM do yahoo.com respondeu")
	}
}

func TestLivePTRAndProvider(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	in := liveInput("example.com", "mail.example.com")
	names, err := in.Resolver.LookupAddr(ctx, "142.250.125.27")
	t.Logf("PTR de um IP do Google: %v %v", names, err)
	// 1e100.net is Google's own infrastructure, not a rentable VPS: no provider must be guessed.
	if p := DetectProvider(names...); p != nil {
		t.Errorf("provedor = %+v", p)
	}
	if g := genericPTR(strings.TrimSuffix(names[0], "."), "142.250.125.27"); g {
		t.Logf("genericPTR considerou genérico: %s", names[0])
	}
}

func TestLiveProbe(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	for _, target := range ProbeTargets() {
		r, err := ProbeTarget(ctx, &net.Dialer{}, target)
		t.Logf("%s: state=%s %s detail=%q (%d ms) %v", target, r.State, strconv.Quote(r.Banner), r.Detail, r.Millis, err)
	}
}
