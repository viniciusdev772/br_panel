package validate

import "testing"

func TestAutoDomain(t *testing.T) {
	d, err := AutoDomain("loja", "192.0.2.10")
	if err != nil || d != "loja.192-0-2-10.sslip.io" || !IsAutoDomain(d) || Domain(d) != nil {
		t.Fatalf("%q %v", d, err)
	}
	for name, c := range map[string][2]string{
		"sem IP":            {"loja", ""},
		"IP privado":        {"loja", "10.0.0.5"},
		"loopback":          {"loja", "127.0.0.1"},
		"CGNAT":             {"loja", "100.64.0.1"},
		"IPv6":              {"loja", "2001:db8::10"},
		"lixo no IP":        {"loja", "192.0.2.10;rm"},
		"nome com ponto":    {"lo.ja", "192.0.2.10"},
		"nome injetado":     {"a b", "192.0.2.10"},
		"nome em maiúscula": {"Loja", "192.0.2.10"},
	} {
		if d, err := AutoDomain(c[0], c[1]); err == nil {
			t.Errorf("%s: aceitou %q", name, d)
		}
	}
	for ip, ok := range map[string]bool{"": true, "192.0.2.10": true, "198.51.100.4": true, "192.168.0.1": false, "172.16.3.4": false,
		"100.100.1.1": false, "0.0.0.0": false, "255.255.255.255": false, "224.0.0.1": false, "192.0.2.010": false, " 192.0.2.10": false, "::1": false} {
		if (PublicIPv4(ip) == nil) != ok {
			t.Errorf("PublicIPv4(%q): esperado ok=%v", ip, ok)
		}
	}
	if IsAutoDomain("loja.example.com") || !IsAutoDomain("a.192-0-2-10.SSLIP.IO") || IsAutoDomain("sslip.io.example.com") {
		t.Error("IsAutoDomain")
	}
}
