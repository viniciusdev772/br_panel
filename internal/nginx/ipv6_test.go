package nginx

import (
	"strings"
	"testing"
)

// A server without IPv6 (the kernel lacks the address family) must get no "listen [::]" line:
// nginx -t fails on it. With IPv6 every block listens on both families, as before.
func TestVhostListensOnIPv6OnlyWhenTheMachineHasIt(t *testing.T) {
	site := Site{Key: "loja", Domain: "loja.example.com", Upstream: "127.0.0.1:3000",
		Extras: []Extra{{Domain: "shop.example.com"}, {Domain: "velho.example.com", To: "loja.example.com"}}}
	maint := site
	maint.Maintenance = &Maintenance{Title: "t"}
	for name, s := range map[string]Site{"app": site, "manutenção": maint} {
		for _, tls := range []bool{false, true} {
			with := renderVhost(s, testEnv("/acme", tls))
			env := testEnv("/acme", tls)
			env.NoIPv6 = true
			without := renderVhost(s, env)
			if strings.Contains(without, "[::]") {
				t.Errorf("%s tls=%v: sem IPv6 não pode haver [::]:\n%s", name, tls, without)
			}
			if strings.Count(with, "listen [::]:80;") != 3 || strings.Count(with, "listen 80;") != 3 {
				t.Errorf("%s tls=%v: com IPv6, cada domínio escuta nas duas famílias:\n%s", name, tls, with)
			}
			if tls && (strings.Count(with, "listen [::]:443 ssl;") != 3 || strings.Count(without, "listen 443 ssl;") != 3) {
				t.Errorf("%s: HTTPS nas duas famílias só com IPv6:\n%s\n---\n%s", name, with, without)
			}
			if strings.ReplaceAll(strings.ReplaceAll(with, "    listen [::]:80;\n", ""), "    listen [::]:443 ssl;\n", "") != without {
				t.Errorf("%s tls=%v: a única diferença deve ser as linhas [::]", name, tls)
			}
		}
	}
}

func TestManagerAsksWhetherTheMachineHasIPv6(t *testing.T) {
	for _, has := range []bool{true, false} {
		m := &Manager{Dir: t.TempDir(), IPv6: func() bool { return has }}
		if m.env().NoIPv6 == has {
			t.Errorf("IPv6=%v, NoIPv6=%v", has, m.env().NoIPv6)
		}
	}
	if !strings.Contains(commonConf, "map") || strings.Contains(commonConf, "listen") {
		t.Error("o arquivo comum não deve ter listen")
	}
}
