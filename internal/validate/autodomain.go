package validate

import (
	"errors"
	"fmt"
	"net/netip"
	"strings"
)

// AutoDomainSuffix is the wildcard DNS service behind the automatic addresses:
// <name>.<a-b-c-d>.sslip.io resolves to a.b.c.d with no DNS setup.
const AutoDomainSuffix = ".sslip.io"

// cgnat is the carrier-grade NAT range (RFC 6598): shared, never the address of one server.
var cgnat = netip.MustParsePrefix("100.64.0.0/10")

// PublicIPv4 accepts an empty value (detect it) or a public IPv4 address.
func PublicIPv4(s string) error {
	if s == "" {
		return nil
	}
	ip, err := netip.ParseAddr(s)
	switch {
	case err != nil || !ip.Is4() || ip.String() != s:
		return errors.New("IP público inválido: use um IPv4 como 192.0.2.10")
	case !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() || cgnat.Contains(ip):
		return fmt.Errorf("o IP %s não é público: informe o IP pelo qual a internet chega a este servidor", s)
	}
	return nil
}

// AutoDomain builds the automatic address of an app: name.a-b-c-d.sslip.io. The dashed form
// keeps the IP in one DNS label (the dotted one also resolves, but reads as four labels).
func AutoDomain(name, ip string) (string, error) {
	if err := Name(name); err != nil {
		return "", err
	}
	if ip == "" {
		return "", errors.New("IP público do servidor desconhecido")
	}
	if err := PublicIPv4(ip); err != nil {
		return "", err
	}
	d := name + "." + strings.ReplaceAll(ip, ".", "-") + AutoDomainSuffix
	if err := Domain(d); err != nil {
		return "", err
	}
	return d, nil
}

// IsAutoDomain reports whether d is an automatic sslip.io address. Those stay on plain HTTP:
// sslip.io is not on the Public Suffix List, so Let's Encrypt counts every sslip.io name in
// the world against one weekly limit and issuance would fail most of the time.
func IsAutoDomain(d string) bool {
	return strings.HasSuffix(strings.ToLower(d), AutoDomainSuffix)
}
