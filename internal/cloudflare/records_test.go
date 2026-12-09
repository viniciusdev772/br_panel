package cloudflare

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// zoneAPI is a small stateful Cloudflare: one zone "example.com", records filtered by type and
// name, POST/PUT applied to its list, DELETE counted (it must stay zero).
type zoneAPI struct {
	mu      sync.Mutex
	recs    []record
	next    int
	writes  []string
	deletes int
}

func (z *zoneAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	z.mu.Lock()
	defer z.mu.Unlock()
	reply := func(v any) {
		b, _ := json.Marshal(v)
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": json.RawMessage(b)})
	}
	p := r.URL.Path
	switch {
	case p == "/zones":
		if r.URL.Query().Get("name") == "example.com" {
			reply([]map[string]string{{"id": "z1"}})
		} else {
			reply([]map[string]string{})
		}
	case p == "/zones/z1/dns_records" && r.Method == http.MethodGet:
		q := r.URL.Query()
		out := []record{}
		for _, rec := range z.recs {
			if rec.Type == q.Get("type") && rec.Name == q.Get("name") {
				out = append(out, rec)
			}
		}
		reply(out)
	case strings.HasPrefix(p, "/zones/z1/dns_records"):
		if r.Method == http.MethodDelete {
			id := strings.TrimPrefix(p, "/zones/z1/dns_records/")
			z.deletes++
			kept := z.recs[:0]
			for _, rec := range z.recs {
				if rec.ID != id {
					kept = append(kept, rec)
				}
			}
			z.recs = kept
			z.writes = append(z.writes, "DELETE "+id)
			reply(map[string]string{})
			return
		}
		var rec record
		_ = json.NewDecoder(r.Body).Decode(&rec)
		if r.Method == http.MethodPost {
			z.next++
			rec.ID = "n" + strconv.Itoa(z.next)
			z.recs = append(z.recs, rec)
			z.writes = append(z.writes, "POST "+rec.Type+" "+rec.Name)
		} else {
			id := strings.TrimPrefix(p, "/zones/z1/dns_records/")
			for i := range z.recs {
				if z.recs[i].ID == id {
					rec.ID = id
					z.recs[i] = rec
				}
			}
			z.writes = append(z.writes, "PUT "+rec.Type+" "+rec.Name)
		}
		reply(rec)
	default:
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "errors": []map[string]string{{"message": "nope"}}})
	}
}

func newZone(t *testing.T, recs ...record) (*Client, *zoneAPI) {
	z := &zoneAPI{recs: recs}
	srv := httptest.NewServer(z)
	t.Cleanup(srv.Close)
	return &Client{Token: "tok", Base: srv.URL}, z
}

func ip(n int) *int { return &n }

func TestUpsertCreatesEachType(t *testing.T) {
	c, z := newZone(t)
	ctx := context.Background()
	for _, r := range []DNSRecord{
		{Type: "A", Name: "mail.example.com", Value: "192.0.2.10"},
		{Type: "AAAA", Name: "mail.example.com", Value: "2001:db8::10"},
		{Type: "MX", Name: "example.com", Value: "mail.example.com.", Priority: 10},
		{Type: "CNAME", Name: "autoconfig.example.com", Value: "mail.example.com"},
		{Type: "SRV", Name: "_imaps._tcp.example.com", Value: "0 1 993 mail.example.com."},
		{Type: "TXT", Name: "_dmarc.example.com", Value: "v=DMARC1; p=none"},
	} {
		if got, err := c.Upsert(ctx, r); err != nil || got != "criado" {
			t.Fatalf("%s: %q %v", r.Type, got, err)
		}
	}
	byType := map[string]record{}
	for _, r := range z.recs {
		byType[r.Type] = r
	}
	if mx := byType["MX"]; mx.Content != "mail.example.com" || mx.Priority == nil || *mx.Priority != 10 {
		t.Errorf("MX: %+v", mx)
	}
	if s := byType["SRV"]; s.Data == nil || s.Data.Port != 993 || s.Data.Target != "mail.example.com" || s.Content != "" {
		t.Errorf("SRV: %+v", s)
	}
	if byType["A"].Proxied || byType["CNAME"].Proxied {
		t.Error("registros de e-mail não podem ser proxied")
	}
	// Running it again changes nothing.
	n := len(z.writes)
	if got, _ := c.Upsert(ctx, DNSRecord{Type: "MX", Name: "example.com", Value: "mail.example.com", Priority: 10}); got != "já estava correto" {
		t.Errorf("repetido: %q", got)
	}
	if len(z.writes) != n {
		t.Error("escreveu de novo")
	}
}

func TestUpsertTXTLongIsSplit(t *testing.T) {
	c, z := newZone(t)
	key := "v=DKIM1; k=rsa; p=" + strings.Repeat("A", 400)
	if _, err := c.Upsert(context.Background(), DNSRecord{Type: "TXT", Name: "mail2026._domainkey.example.com", Value: key}); err != nil {
		t.Fatal(err)
	}
	got := z.recs[0].Content
	parts := strings.Split(got, `" "`)
	if len(parts) != 2 || !strings.HasPrefix(got, `"`) || !strings.HasSuffix(got, `"`) {
		t.Fatalf("conteúdo: %.60s...", got)
	}
	if len(parts[0])-1 != 255 || unquoteTXT(got) != key {
		t.Errorf("primeiro pedaço com %d bytes; ida e volta: %v", len(parts[0])-1, unquoteTXT(got) == key)
	}
	// The API echoes it quoted: that must count as "already right".
	if res, _ := c.Upsert(context.Background(), DNSRecord{Type: "TXT", Name: "mail2026._domainkey.example.com", Value: key}); res != "já estava correto" {
		t.Errorf("segunda vez: %q", res)
	}
}

func TestUpsertTXTOnlyTouchesItsOwnKind(t *testing.T) {
	other := record{ID: "o1", Type: "TXT", Name: "example.com", Content: "google-site-verification=abc"}
	spf := record{ID: "s1", Type: "TXT", Name: "example.com", Content: "v=spf1 include:_spf.google.com ~all"}
	oldDmarc := record{ID: "d1", Type: "TXT", Name: "_dmarc.example.com", Content: `"v=DMARC1; p=none"`}
	c, z := newZone(t, other, spf, oldDmarc)
	ctx := context.Background()

	if got, err := c.Upsert(ctx, DNSRecord{Type: "TXT", Name: "_dmarc.example.com", Value: "v=DMARC1; p=quarantine"}); err != nil || got != "atualizado" {
		t.Fatalf("dmarc: %q %v", got, err)
	}
	if z.recs[2].ID != "d1" || !strings.Contains(z.recs[2].Content, "quarantine") || len(z.recs) != 3 {
		t.Errorf("dmarc não foi trocado no lugar: %+v", z.recs)
	}
	// A plain TXT next to others is created, the others untouched.
	if got, _ := c.Upsert(ctx, DNSRecord{Type: "TXT", Name: "example.com", Value: "outra-coisa=1"}); got != "criado" {
		t.Errorf("txt novo: %q", got)
	}
	if z.recs[0].Content != other.Content || z.recs[1].Content != spf.Content {
		t.Errorf("mexeu em registro alheio: %+v", z.recs)
	}
	// SPF goes through EnsureSPF only.
	if _, err := c.Upsert(ctx, DNSRecord{Type: "TXT", Name: "example.com", Value: "v=spf1 mx -all"}); err == nil {
		t.Error("Upsert aceitou criar SPF")
	}
	if z.deletes != 0 {
		t.Error("apagou algo")
	}
}

func TestUpsertMXKeepsOtherMX(t *testing.T) {
	old := record{ID: "m1", Type: "MX", Name: "example.com", Content: "alt.outro.net", Priority: ip(20)}
	c, z := newZone(t, old)
	if got, _ := c.Upsert(context.Background(), DNSRecord{Type: "MX", Name: "example.com", Value: "mail.example.com", Priority: 10}); got != "criado" {
		t.Errorf("got %q", got)
	}
	if len(z.recs) != 2 || z.recs[0].Content != "alt.outro.net" {
		t.Errorf("o MX de outro serviço foi mexido: %+v", z.recs)
	}
	// Changing the priority of ours updates it in place.
	if got, _ := c.Upsert(context.Background(), DNSRecord{Type: "MX", Name: "example.com", Value: "mail.example.com", Priority: 5}); got != "atualizado" || len(z.recs) != 2 {
		t.Errorf("got %q %+v", got, z.recs)
	}
}

func TestUpsertAKeepsProxiedChoice(t *testing.T) {
	c, z := newZone(t, record{ID: "a1", Type: "A", Name: "mail.example.com", Content: "9.9.9.9", Proxied: true})
	if got, _ := c.Upsert(context.Background(), DNSRecord{Type: "A", Name: "mail.example.com", Value: "192.0.2.10"}); got != "atualizado" || !z.recs[0].Proxied {
		t.Errorf("got %q %+v", got, z.recs[0])
	}
}

func TestUpsertRejectsBadInput(t *testing.T) {
	c := &Client{Token: "tok", Base: "http://unused.invalid"}
	for name, r := range map[string]DNSRecord{
		"tipo":            {Type: "NS", Name: "example.com", Value: "ns.example.com"},
		"nome com espaço": {Type: "A", Name: "a b.example.com", Value: "1.2.3.4"},
		"nome com barra":  {Type: "A", Name: "a/../x.example.com", Value: "1.2.3.4"},
		"nome com query":  {Type: "A", Name: "x.example.com?proxied=true", Value: "1.2.3.4"},
		"nome vazio":      {Type: "A", Name: "", Value: "1.2.3.4"},
		"ip no A":         {Type: "A", Name: "a.example.com", Value: "::1"},
		"texto no A":      {Type: "A", Name: "a.example.com", Value: "1.2.3.4; x"},
		"ipv4 no AAAA":    {Type: "AAAA", Name: "a.example.com", Value: "1.2.3.4"},
		"mx com ip":       {Type: "MX", Name: "example.com", Value: "mail.example.com; x", Priority: 10},
		"mx prioridade":   {Type: "MX", Name: "example.com", Value: "mail.example.com", Priority: -1},
		"srv curto":       {Type: "SRV", Name: "_a._tcp.example.com", Value: "0 1 993"},
		"srv porta":       {Type: "SRV", Name: "_a._tcp.example.com", Value: "0 1 99999 mail.example.com"},
		"srv alvo":        {Type: "SRV", Name: "_a._tcp.example.com", Value: "0 1 993 mail example.com"},
		"txt vazio":       {Type: "TXT", Name: "x.example.com", Value: "  "},
		"txt enorme":      {Type: "TXT", Name: "x.example.com", Value: strings.Repeat("a", 2049)},
		"txt com quebra":  {Type: "TXT", Name: "x.example.com", Value: "a\nb"},
	} {
		if got, err := c.Upsert(context.Background(), r); err == nil {
			t.Errorf("%s: aceito (%q)", name, got)
		}
	}
	// A zone outside the account is explained, not guessed.
	c2, _ := newZone(t)
	if _, err := c2.Upsert(context.Background(), DNSRecord{Type: "A", Name: "a.outro.org", Value: "1.2.3.4"}); err == nil || !strings.Contains(err.Error(), "nenhuma zona") {
		t.Errorf("err = %v", err)
	}
}

func TestMergeSPF(t *testing.T) {
	cases := []struct {
		have, mech, want string
		changed          bool
		err              bool
	}{
		{"v=spf1 include:_spf.google.com ~all", "mx", "v=spf1 include:_spf.google.com mx ~all", true, false},
		{"v=spf1 mx -all", "include:amazonses.com", "v=spf1 mx include:amazonses.com -all", true, false},
		{"v=spf1 mx include:amazonses.com -all", "include:amazonses.com", "v=spf1 mx include:amazonses.com -all", false, false},
		{"V=SPF1 MX -all", "mx", "V=SPF1 MX -all", false, false},
		{"v=spf1 +mx -all", "mx", "v=spf1 +mx -all", false, false},
		{"v=spf1 ip4:192.0.2.1", "ip4:192.0.2.10", "v=spf1 ip4:192.0.2.1 ip4:192.0.2.10", true, false},
		{"v=spf1 redirect=_spf.example.net", "mx", "", false, true},
		{"v=spf1 mx -all", "include:x.com; drop", "", false, true},
		{"v=spf1 mx -all", "all", "", false, true},
		{"v=spf1 mx -all", "include:x y", "", false, true},
		{"v=spf1 mx -all", "redirect=x.com", "", false, true},
		{"google-site-verification=1", "mx", "", false, true},
	}
	for _, c := range cases {
		got, changed, err := MergeSPF(c.have, c.mech)
		if (err != nil) != c.err || got != c.want || changed != c.changed {
			t.Errorf("%q + %q = %q, %v, %v", c.have, c.mech, got, changed, err)
		}
	}
}

func TestEnsureSPF(t *testing.T) {
	ctx := context.Background()
	spf := func(id, v string) record { return record{ID: id, Type: "TXT", Name: "example.com", Content: v} }
	other := spf("o1", "google-site-verification=abc")

	t.Run("cria quando não existe", func(t *testing.T) {
		c, z := newZone(t, other)
		if got, err := c.EnsureSPF(ctx, "example.com", "mx", nil); err != nil || got != "criado" {
			t.Fatalf("%q %v", got, err)
		}
		if z.recs[1].Content != "v=spf1 mx -all" || z.recs[0].Content != other.Content {
			t.Errorf("%+v", z.recs)
		}
	})
	t.Run("mescla no existente sem criar um segundo", func(t *testing.T) {
		c, z := newZone(t, other, spf("s1", `"v=spf1 include:_spf.google.com ~all"`))
		if got, err := c.EnsureSPF(ctx, "example.com", "include:amazonses.com", nil); err != nil || got != "atualizado" {
			t.Fatalf("%q %v", got, err)
		}
		if len(z.recs) != 2 || z.recs[1].ID != "s1" || z.recs[1].Content != "v=spf1 include:_spf.google.com include:amazonses.com ~all" {
			t.Errorf("%+v", z.recs)
		}
		if got, _ := c.EnsureSPF(ctx, "example.com", "include:amazonses.com", nil); got != "já estava correto" {
			t.Errorf("repetido: %q", got)
		}
	})
	t.Run("recusa quando há dois SPF", func(t *testing.T) {
		c, z := newZone(t, spf("s1", "v=spf1 mx -all"), spf("s2", "v=spf1 a -all"))
		if _, err := c.EnsureSPF(ctx, "example.com", "mx", nil); err == nil || !strings.Contains(err.Error(), "2 registros SPF") {
			t.Errorf("err = %v", err)
		}
		if len(z.writes) != 0 {
			t.Error("escreveu")
		}
	})
	t.Run("recusa passar de 10 consultas", func(t *testing.T) {
		c, z := newZone(t, spf("s1", "v=spf1 include:a.test -all"))
		count := func(p string) (int, error) {
			if strings.Contains(p, "include:amazonses.com") {
				return 11, nil
			}
			return 4, nil
		}
		_, err := c.EnsureSPF(ctx, "example.com", "include:amazonses.com", count)
		if err == nil || !strings.Contains(err.Error(), "11 consultas") || !strings.Contains(err.Error(), "Nada foi alterado") {
			t.Errorf("err = %v", err)
		}
		if len(z.writes) != 0 || z.recs[0].Content != "v=spf1 include:a.test -all" {
			t.Errorf("alterou: %+v %v", z.recs, z.writes)
		}
		if got, err := c.EnsureSPF(ctx, "example.com", "mx", count); err != nil || got != "atualizado" {
			t.Errorf("dentro do limite: %q %v", got, err)
		}
	})
	t.Run("erro ao contar", func(t *testing.T) {
		c, z := newZone(t, spf("s1", "v=spf1 -all"))
		_, err := c.EnsureSPF(ctx, "example.com", "mx", func(string) (int, error) { return 0, fmt.Errorf("dns fora") })
		if err == nil || len(z.writes) != 0 {
			t.Errorf("err = %v writes = %v", err, z.writes)
		}
	})
	t.Run("entrada inválida", func(t *testing.T) {
		c, z := newZone(t)
		for _, m := range []string{"include:x.com; v=spf1", "all", "", "+all", "include:"} {
			if _, err := c.EnsureSPF(ctx, "example.com", m, nil); err == nil {
				t.Errorf("%q aceito", m)
			}
		}
		if _, err := c.EnsureSPF(ctx, "bad name", "mx", nil); err == nil {
			t.Error("nome inválido aceito")
		}
		if len(z.writes) != 0 {
			t.Error("escreveu")
		}
	})
}
