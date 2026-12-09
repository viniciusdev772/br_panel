package cloudflare

import (
	"context"
	"slices"
	"strings"
	"testing"
)

func TestSetACreatesUpdatesRemovesOnlyOwnedRecords(t *testing.T) {
	ctx := context.Background()
	// Pre-existing zone records:
	//   - a1: third-party A record (no panel comment) — MUST stay untouched
	//   - a2: panel-owned stale A record — MUST be deleted when removed from ips
	//   - a3: existing A record matching one of the desired IPs (e.g. from EnsureA) — adopted with TTL + comment
	//   - txt1: TXT record on the same domain — MUST stay untouched
	c, z := newZone(t,
		record{ID: "a1", Type: "A", Name: "app.example.com", Content: "192.0.2.99", TTL: 300},
		record{ID: "a2", Type: "A", Name: "app.example.com", Content: "192.0.2.50", TTL: 120, Comment: ownedAMarker},
		record{ID: "a3", Type: "A", Name: "app.example.com", Content: "192.0.2.10", TTL: 1},
		record{ID: "txt1", Type: "TXT", Name: "app.example.com", Content: "google-site-verification=abc", TTL: 1},
	)

	res, err := c.SetA(ctx, "app.example.com", []string{"192.0.2.10", "192.0.2.20"}, 120)
	if err != nil {
		t.Fatalf("SetA: %v", err)
	}
	if res != "atualizado" {
		t.Errorf("res = %q, want atualizado", res)
	}
	if z.deletes != 1 {
		t.Errorf("deletes = %d, want 1 (only stale owned a2)", z.deletes)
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
		t.Errorf("registro antigo do painel não foi removido: %+v", gotA)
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

	// Idempotent second call makes zero writes.
	writesBefore := len(z.writes)
	res, err = c.SetA(ctx, "app.example.com", []string{"192.0.2.10", "192.0.2.20", "192.0.2.10"}, 120)
	if err != nil || res != "já estava correto" {
		t.Fatalf("segunda chamada: res=%q err=%v", res, err)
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
	res, err := c.SetA(context.Background(), "api.example.com.", []string{"192.0.2.11", "192.0.2.12"}, 0)
	if err != nil {
		t.Fatalf("SetA: %v", err)
	}
	if res != "criado" {
		t.Errorf("res = %q, want criado", res)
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
		if _, err := c.SetA(ctx, tc.domain, tc.ips, tc.ttl); err == nil {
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
