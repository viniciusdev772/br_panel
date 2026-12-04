package notify

import "testing"

// refusePrivate is the dial-time SSRF guard of the hosted channels: every address that is not the
// public internet must be refused, including the ranges netip's predicates leave out.
func TestRefusePrivateCoversReservedRanges(t *testing.T) {
	blocked := []string{
		"127.0.0.1:80", "10.0.0.5:443", "172.16.1.1:443", "192.168.1.1:443", "169.254.169.254:80",
		"0.0.0.0:80", "0.1.2.3:80", "100.64.0.1:443", "100.100.100.200:80", "100.127.255.254:443",
		"192.0.0.8:80", "198.18.0.1:80", "198.19.255.255:80", "240.0.0.1:80", "255.255.255.255:80", "224.0.0.1:80",
		"[::1]:80", "[::]:80", "[fe80::1]:80", "[fc00::1]:80", "[fd12:3456::1]:443", "[ff02::1]:80",
		"[::ffff:127.0.0.1]:80", "[::ffff:10.0.0.1]:80", "[::ffff:169.254.169.254]:80",
		"[64:ff9b::a9fe:a9fe]:80", "[64:ff9b:1::1]:80", "[2002:a9fe:a9fe::1]:80", "[2001:0:4136:e378::1]:80",
		"not-an-ip:80", "10.0.0.1",
	}
	for _, a := range blocked {
		if err := refusePrivate("tcp", a, nil); err == nil {
			t.Errorf("refusePrivate(%q) allowed an internal address", a)
		}
	}
	for _, a := range []string{"1.1.1.1:443", "8.8.8.8:443", "162.159.128.233:443", "100.63.255.255:443", "100.128.0.1:443", "[2606:4700:4700::1111]:443"} {
		if err := refusePrivate("tcp", a, nil); err != nil {
			t.Errorf("refusePrivate(%q) refused a public address: %v", a, err)
		}
	}
}
