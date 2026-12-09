package cloudflare

import (
	"context"
	"slices"
	"strings"
	"testing"
)

func TestSetACreatesUpdatesRemovesOwnedAndAdoptedLeavesForeign(t *testing.T) {
	ctx := context.Background()
	// Pre-existing zone records:
	//   - a1: third-party A record (no marker, IP not in adopt) — MUST stay untouched and be reported in foreign
	//   - a2: panel-owned stale A record (ownedAMarker) — MUST be deleted
	//   - a3: existing unmarked A record for a desired IP (in adopt) — adopted with TTL + ownedAMarker
	//   - a4: legacy unmarked A record for the panel itself (in adopt, NOT in ips) — MUST be deleted
	//   - txt1: TXT record on the same domain — MUST stay untouched and NOT appear in foreign
	c, z := newZone(t,
		record{ID: "a1", Type: "A", Name: "app.example.com", Content: "192.0.2.99", TTL: 300},
		record{ID: "a2", Type: "A", Name: "app.example.com", Content: "192.0.2.50", TTL: 120, Comment: ownedAMarker},
		record{ID: "a3", Type: "A", Name: "app.example.com", Content: "192.0.2.10", TTL: 1},
		record{ID: "a4", Type: "A", Name: "app.example.com", Content: "192.0.2.1", TTL: 1},
		record{ID: "txt1", Type: "TXT", Name: "app.example.com", Content: "google-site-verification=abc", TTL: 1},
	)

	adopt := []string{"192.0.2.1", "192.0.2.10", "192.0.2.20"}
	res, foreign, err := c.SetA(ctx, "app.example.com", []string{"192.0.2.10", "192.0.2.20"}, adopt, 120)
	if err != nil {
		t.Fatalf("SetA: %v", err)
	}
	if res != "atualizado" {
		t.Errorf("res = %q, want atualizado", res)
	}
	if !slices.Equal(foreign, []string{"192.0.2.99"}) {
		t.Errorf("foreign = %v, want [192.0.2.99]", foreign)
	}
	if z.deletes != 2 {
		t.Errorf("deletes = %d, want 2 (stale owned a2 + legacy panel a4)", z.deletes)
	}

	gotA := map[string]record{}
	foundTXT := false
	for _, r := range z.recs {
		switch r.Type {
		case "A":
			gotA[r.Content] = r
		case "TXT":
			foundTXT = r.ID == "txt1" && r.Content == "google-site-verification=abc"
		}
	}
	if !foundTXT {
		t.Errorf("TXT alheio foi alterado: %+v", z.recs)
	}
	if _, ok := gotA["192.0.2.50"]; ok {
		t.Errorf("registro antigo marcado do painel não foi removido: %+v", gotA)
	}
	if _, ok := gotA["192.0.2.1"]; ok {
		t.Errorf("registro legado sem marcador do painel (em adopt) não foi removido: %+v", gotA)
	}
	if r, ok := gotA["192.0.2.99"]; !ok || r.Comment != "" || r.TTL != 300 {
		t.Errorf("registro A de terceiros foi alterado: %+v", r)
	}
	for _, wantIP := range []string{"192.0.2.10", "192.0.2.20"} {
		r, ok := gotA[wantIP]
		if !ok {
			t.Fatalf("IP esperado %s ausente: %+v", wantIP, gotA)
		}
		if r.TTL != 120 || ownedKind(r.Comment) != ownedAMarker {
			t.Errorf("%s: TTL=%d comment=%q", wantIP, r.TTL, r.Comment)
		}
	}

	// Idempotent second call makes zero writes and still reports the foreign A record.
	writesBefore := len(z.writes)
	res, foreign, err = c.SetA(ctx, "app.example.com", []string{"192.0.2.10", "192.0.2.20", "192.0.2.10"}, adopt, 120)
	if err != nil || res != "já estava correto" {
		t.Fatalf("segunda chamada: res=%q err=%v", res, err)
	}
	if !slices.Equal(foreign, []string{"192.0.2.99"}) {
		t.Errorf("segunda chamada foreign = %v, want [192.0.2.99]", foreign)
	}
	if len(z.writes) != writesBefore {
		t.Errorf("segunda chamada não deveria escrever: %v", z.writes[writesBefore:])
	}

	// ListA reports all current A records for the domain.
	ips, err := c.ListA(ctx, "app.example.com")
	if err != nil {
		t.Fatalf("ListA: %v", err)
	}
	slices.Sort(ips)
	wantList := []string{"192.0.2.10", "192.0.2.20", "192.0.2.99"}
	if !slices.Equal(ips, wantList) {
		t.Errorf("ListA = %v, want %v", ips, wantList)
	}
}

func TestSetACreatesFromEmptyAndDefaultTTL(t *testing.T) {
	c, z := newZone(t)
	res, foreign, err := c.SetA(context.Background(), "api.example.com.", []string{"192.0.2.11", "192.0.2.12"}, nil, 0)
	if err != nil {
		t.Fatalf("SetA: %v", err)
	}
	if res != "criado" || len(foreign) != 0 {
		t.Errorf("res=%q foreign=%v", res, foreign)
	}
	if len(z.recs) != 2 {
		t.Fatalf("recs = %+v", z.recs)
	}
	for _, r := range z.recs {
		if r.Name != "api.example.com" || r.TTL != 120 || r.Comment != ownedAMarker || r.Proxied {
			t.Errorf("registro inesperado: %+v", r)
		}
	}
}

func TestSetARejectsEmptyAndInvalidInputs(t *testing.T) {
	c, z := newZone(t, record{ID: "a1", Type: "A", Name: "app.example.com", Content: "192.0.2.10", TTL: 120, Comment: ownedAMarker})
	ctx := context.Background()

	cases := []struct {
		name   string
		domain string
		ips    []string
		ttl    int
	}{
		{"lista vazia", "app.example.com", nil, 120},
		{"slice vazio", "app.example.com", []string{}, 120},
		{"domínio inválido", "a b.example.com", []string{"192.0.2.10"}, 120},
		{"ipv6", "app.example.com", []string{"2001:db8::1"}, 120},
		{"ip malformado", "app.example.com", []string{"192.0.2.10; rm"}, 120},
		{"ttl baixo demais", "app.example.com", []string{"192.0.2.10"}, 30},
		{"ttl alto demais", "app.example.com", []string{"192.0.2.10"}, 90000},
	}
	for _, tc := range cases {
		if _, _, err := c.SetA(ctx, tc.domain, tc.ips, nil, tc.ttl); err == nil {
			t.Errorf("%s: deveria falhar", tc.name)
		}
	}
	if len(z.writes) != 0 || z.deletes != 0 {
		t.Errorf("não deve alterar DNS em entrada inválida: writes=%v deletes=%d", z.writes, z.deletes)
	}
	if len(z.recs) != 1 || z.recs[0].Content != "192.0.2.10" {
		t.Errorf("registro existente foi perdido: %+v", z.recs)
	}
	if _, err := c.ListA(ctx, "bad domain"); err == nil || !strings.Contains(err.Error(), "inválido") {
		t.Errorf("ListA aceitou domínio inválido: %v", err)
	}
}
