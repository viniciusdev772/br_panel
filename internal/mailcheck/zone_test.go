package mailcheck

import (
	"strings"
	"testing"
)

func TestSplitTXT(t *testing.T) {
	for _, n := range []int{0, 1, 254, 255, 256, 510, 511, 900} {
		s := strings.Repeat("a", n)
		parts := SplitTXT(s)
		if strings.Join(parts, "") != s {
			t.Errorf("%d: perdeu texto", n)
		}
		for _, p := range parts {
			if len(p) > 255 {
				t.Errorf("%d: pedaço com %d bytes", n, len(p))
			}
		}
		if want := max(1, (n+254)/255); len(parts) != want {
			t.Errorf("%d: %d pedaços, quero %d", n, len(parts), want)
		}
	}
}

func TestQuoteTXT(t *testing.T) {
	if got := QuoteTXT(`a"b\c`); got != `"a\"b\\c"` {
		t.Errorf("escape: %s", got)
	}
	q := QuoteTXT(strings.Repeat("x", 300))
	if strings.Count(q, `" "`) != 1 {
		t.Errorf("deveria ter 2 pedaços: %s", q)
	}
}

func TestBindZone(t *testing.T) {
	z := BindZone([]Record{
		{Type: "MX", Name: "example.com", Value: "mail.example.com", Priority: 10},
		{Type: "A", Name: "mail.example.com", Value: "192.0.2.10"},
		{Type: "TXT", Name: "_dmarc.example.com", Value: "v=DMARC1; p=none"},
		{Type: "TXT", Name: "k._domainkey.example.com", Value: strings.Repeat("k", 300)},
		{Type: "SRV", Name: "_imaps._tcp.example.com", Value: "0 1 993 mail.example.com"},
		{Type: "CNAME", Name: "autoconfig.example.com", Value: "mail.example.com"},
		{Type: "TXT", Name: "x.example.com", Value: "linha\nquebrada"},
		{Type: "NS", Name: "example.com", Value: "ns.example.com"},
	}, 0)
	for _, w := range []string{
		"example.com. 3600 IN MX 10 mail.example.com.\n",
		"mail.example.com. 3600 IN A 192.0.2.10\n",
		`_dmarc.example.com. 3600 IN TXT "v=DMARC1; p=none"` + "\n",
		"_imaps._tcp.example.com. 3600 IN SRV 0 1 993 mail.example.com.\n",
		"autoconfig.example.com. 3600 IN CNAME mail.example.com.\n",
	} {
		if !strings.Contains(z, w) {
			t.Errorf("falta %q em:\n%s", w, z)
		}
	}
	if strings.Contains(z, "quebrada") || strings.Contains(z, " NS ") {
		t.Errorf("registro inválido entrou:\n%s", z)
	}
	if n := strings.Count(z, "\n"); n != 6 {
		t.Errorf("%d linhas, quero 6 (um registro por linha)", n)
	}
}
