package mailcheck

import (
	"fmt"
	"strings"
)

// maxTXTString is the longest single character-string of a TXT record (RFC 1035).
const maxTXTString = 255

// SplitTXT cuts a long TXT value (a DKIM key, for instance) into strings of at most 255 bytes, in
// order. Joined again by the resolver they give back the original text. An empty value gives one
// empty string.
func SplitTXT(s string) []string {
	if len(s) <= maxTXTString {
		return []string{s}
	}
	var out []string
	for len(s) > maxTXTString {
		out = append(out, s[:maxTXTString])
		s = s[maxTXTString:]
	}
	return append(out, s)
}

// QuoteTXT renders a TXT value as quoted strings separated by a space, ready to paste in DNS panels
// that ask for the pieces one by one ("v=DKIM1; k=rsa; p=..." "...rest"). Quotes and backslashes
// are escaped.
func QuoteTXT(s string) string {
	parts := SplitTXT(s)
	for i, p := range parts {
		p = strings.ReplaceAll(p, `\`, `\\`)
		p = strings.ReplaceAll(p, `"`, `\"`)
		parts[i] = `"` + p + `"`
	}
	return strings.Join(parts, " ")
}

// BindZone renders records as a BIND zone-file fragment (absolute names, explicit TTL). TXT values
// are split in 255-byte strings. Records with an unknown type or a line break in a field are
// skipped, so the output is always one record per line.
func BindZone(recs []Record, ttl int) string {
	if ttl <= 0 {
		ttl = 3600
	}
	var b strings.Builder
	for _, r := range recs {
		if strings.ContainsAny(r.Name+r.Value, "\r\n") {
			continue
		}
		name := fqdn(r.Name)
		switch strings.ToUpper(r.Type) {
		case "A", "AAAA", "CNAME":
			v := r.Value
			if strings.EqualFold(r.Type, "CNAME") {
				v = fqdn(v)
			}
			fmt.Fprintf(&b, "%s %d IN %s %s\n", name, ttl, strings.ToUpper(r.Type), v)
		case "MX":
			fmt.Fprintf(&b, "%s %d IN MX %d %s\n", name, ttl, r.Priority, fqdn(r.Value))
		case "TXT":
			fmt.Fprintf(&b, "%s %d IN TXT %s\n", name, ttl, QuoteTXT(r.Value))
		case "SRV":
			// Value is "priority weight port target".
			f := strings.Fields(r.Value)
			if len(f) == 4 {
				fmt.Fprintf(&b, "%s %d IN SRV %s %s %s %s\n", name, ttl, f[0], f[1], f[2], fqdn(f[3]))
			}
		}
	}
	return b.String()
}

func fqdn(s string) string {
	if s == "" || strings.HasSuffix(s, ".") {
		return s
	}
	return s + "."
}
