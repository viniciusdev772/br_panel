package mailserver

import (
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"fmt"
	"net/netip"
	"strconv"
	"strings"
)

// Purposes of a DNS record, for grouping on screen.
const (
	PurposeMX       = "mx"
	PurposeSPF      = "spf"
	PurposeDKIM     = "dkim"
	PurposeDMARC    = "dmarc"
	PurposeMTASTS   = "mta-sts"
	PurposeTLSRPT   = "tls-rpt"
	PurposeSRV      = "srv"
	PurposeAutoconf = "autoconfig"
	PurposeCAA      = "caa"
	PurposeOther    = "other"
)

// Record is one DNS record to create, read from the zone file the server generates (the
// "dnsZoneFile" of the Domain object). Name and Value are absolute and ready to copy.
type Record struct {
	Type     string   `json:"type"`
	Name     string   `json:"name"`
	Value    string   `json:"value"`              // TXT: the whole text; MX: the target; SRV: "weight port target"
	Priority int      `json:"priority,omitempty"` // MX and SRV
	Chunks   []string `json:"chunks,omitempty"`   // TXT longer than 255 bytes, split the way DNS stores it
	Purpose  string   `json:"purpose"`
}

// PTR is the reverse DNS the person must ask the hosting provider for; no panel can create it.
type PTR struct {
	IP   string `json:"ip"`
	Name string `json:"name"`
}

// DKIMKey is a DKIM public key found in the zone.
type DKIMKey struct {
	Selector  string `json:"selector"`
	Algorithm string `json:"algorithm"` // rsa | ed25519
	Bits      int    `json:"bits,omitempty"`
}

// maxTXTChunk is the longest string of one TXT record.
const maxTXTChunk = 255

// ParseZone reads a BIND-style zone file (what Stalwart returns in dnsZoneFile) for domain. It
// is tolerant: comments, $ORIGIN/$TTL lines, relative and absolute names, quoted TXT strings
// that are already split. Lines it does not understand are skipped, never guessed.
func ParseZone(zone, domain string) []Record {
	origin := strings.ToLower(strings.TrimSuffix(domain, "."))
	var out []Record
	last := origin
	for _, line := range strings.Split(strings.ReplaceAll(zone, "\r\n", "\n"), "\n") {
		line = stripComment(line)
		if strings.TrimSpace(line) == "" {
			continue
		}
		if strings.HasPrefix(line, "$") {
			f := strings.Fields(line)
			if len(f) == 2 && strings.EqualFold(f[0], "$ORIGIN") {
				origin = strings.ToLower(strings.TrimSuffix(f[1], "."))
			}
			continue
		}
		owner := last
		toks := tokenize(line)
		if !startsBlank(line) && len(toks) > 0 {
			owner = absName(toks[0], origin)
			toks = toks[1:]
		}
		// [ttl] [class] type rdata...
		for len(toks) > 0 {
			t := strings.ToUpper(toks[0])
			if _, err := strconv.Atoi(toks[0]); err == nil || t == "IN" {
				toks = toks[1:]
				continue
			}
			break
		}
		if len(toks) < 2 {
			continue
		}
		last = owner
		rtype := strings.ToUpper(toks[0])
		r := Record{Type: rtype, Name: owner}
		rd := toks[1:]
		switch rtype {
		case "MX":
			if len(rd) != 2 {
				continue
			}
			p, err := strconv.Atoi(rd[0])
			if err != nil {
				continue
			}
			r.Priority, r.Value = p, absName(rd[1], origin)
		case "SRV":
			if len(rd) != 4 {
				continue
			}
			p, err := strconv.Atoi(rd[0])
			if err != nil {
				continue
			}
			r.Priority, r.Value = p, rd[1]+" "+rd[2]+" "+absName(rd[3], origin)
		case "CNAME":
			r.Value = absName(strings.Join(rd, " "), origin)
		case "TXT":
			r.Value = strings.Join(rd, "")
			if len(r.Value) > maxTXTChunk {
				r.Chunks = SplitTXT(r.Value)
			}
		case "CAA", "A", "AAAA", "TLSA":
			r.Value = strings.Join(rd, " ")
		default:
			continue
		}
		r.Purpose = classify(r)
		out = append(out, r)
	}
	return out
}

// SplitTXT cuts a long TXT value into the 255-byte strings DNS stores; the receiver joins them
// back, so the value is the same.
func SplitTXT(v string) []string {
	var out []string
	for len(v) > maxTXTChunk {
		out = append(out, v[:maxTXTChunk])
		v = v[maxTXTChunk:]
	}
	return append(out, v)
}

func classify(r Record) string {
	n := strings.ToLower(r.Name)
	switch {
	case r.Type == "MX":
		return PurposeMX
	case r.Type == "SRV":
		return PurposeSRV
	case r.Type == "CAA":
		return PurposeCAA
	case r.Type == "TXT" && strings.HasPrefix(strings.ToLower(r.Value), "v=spf1"):
		return PurposeSPF
	case r.Type == "TXT" && strings.Contains(n, "._domainkey."):
		return PurposeDKIM
	case r.Type == "TXT" && strings.HasPrefix(n, "_dmarc."):
		return PurposeDMARC
	case r.Type == "TXT" && strings.HasPrefix(n, "_mta-sts."):
		return PurposeMTASTS
	case r.Type == "TXT" && strings.HasPrefix(n, "_smtp._tls."):
		return PurposeTLSRPT
	case r.Type == "CNAME" && (strings.HasPrefix(n, "autoconfig.") || strings.HasPrefix(n, "autodiscover.") || strings.HasPrefix(n, "ua-auto-config.")):
		return PurposeAutoconf
	case r.Type == "A" || r.Type == "AAAA" || r.Type == "CNAME":
		return PurposeOther
	}
	return PurposeOther
}

// DKIMKeys reads the public keys of the DKIM records: the algorithm and, for RSA, the size.
func DKIMKeys(recs []Record) []DKIMKey {
	var out []DKIMKey
	for _, r := range recs {
		if r.Purpose != PurposeDKIM {
			continue
		}
		sel, _, _ := strings.Cut(r.Name, "._domainkey.")
		tags := parseTags(r.Value)
		k := DKIMKey{Selector: sel, Algorithm: strings.ToLower(tags["k"])}
		if k.Algorithm == "" {
			k.Algorithm = "rsa"
		}
		if k.Algorithm == "rsa" {
			if der, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(tags["p"], " ", "")); err == nil {
				if pub, err := x509.ParsePKIXPublicKey(der); err == nil {
					if rk, ok := pub.(*rsa.PublicKey); ok {
						k.Bits = rk.N.BitLen()
					}
				}
			}
		}
		out = append(out, k)
	}
	return out
}

// HasRSA2048 reports whether the zone publishes an RSA DKIM key of at least 2048 bits. Gmail,
// Microsoft 365 and Yahoo do not verify Ed25519, so a domain with only that key fails DKIM there.
func HasRSA2048(keys []DKIMKey) bool {
	for _, k := range keys {
		if k.Algorithm == "rsa" && k.Bits >= 2048 {
			return true
		}
	}
	return false
}

// ReversePTR is the PTR the server's IP needs: ip -> hostname. An invalid IP gives nil (the
// panel does not know the address; the screen then asks for it).
func ReversePTR(ip, hostname string) *PTR {
	a, err := netip.ParseAddr(strings.TrimSpace(ip))
	if err != nil || a.IsLoopback() || a.IsPrivate() || a.IsUnspecified() {
		return nil
	}
	return &PTR{IP: a.String(), Name: strings.TrimSuffix(strings.ToLower(hostname), ".")}
}

// ---- parsing helpers ----

func parseTags(v string) map[string]string {
	out := map[string]string{}
	for _, part := range strings.Split(v, ";") {
		k, val, ok := strings.Cut(strings.TrimSpace(part), "=")
		if ok {
			out[strings.ToLower(strings.TrimSpace(k))] = strings.TrimSpace(val)
		}
	}
	return out
}

func startsBlank(line string) bool { return line[0] == ' ' || line[0] == '\t' }

// stripComment drops a ";" comment that is outside quotes.
func stripComment(line string) string {
	in := false
	for i := 0; i < len(line); i++ {
		switch line[i] {
		case '\\':
			i++
		case '"':
			in = !in
		case ';':
			if !in {
				return line[:i]
			}
		}
	}
	return line
}

// tokenize splits on blanks; a quoted string is one token without its quotes.
func tokenize(line string) []string {
	var out []string
	var cur strings.Builder
	in, has := false, false
	flush := func() {
		if has {
			out = append(out, cur.String())
			cur.Reset()
			has = false
		}
	}
	for i := 0; i < len(line); i++ {
		c := line[i]
		switch {
		case c == '\\' && in && i+1 < len(line):
			i++
			cur.WriteByte(line[i])
			has = true
		case c == '"':
			in = !in
			has = true
		case (c == ' ' || c == '\t') && !in:
			flush()
		case (c == '(' || c == ')') && !in:
			flush()
		default:
			cur.WriteByte(c)
			has = true
		}
	}
	flush()
	return out
}

// absName makes a zone name absolute and lower case, without the final dot ("@" is the origin).
func absName(n, origin string) string {
	n = strings.TrimSpace(n)
	switch {
	case n == "@" || n == "":
		return origin
	case strings.HasSuffix(n, "."):
		return strings.ToLower(strings.TrimSuffix(n, "."))
	}
	return strings.ToLower(n) + "." + origin
}

// String is the record as one zone line, for the "copy" button of the screen.
func (r Record) String() string {
	switch r.Type {
	case "MX":
		return fmt.Sprintf("%s MX %d %s.", r.Name, r.Priority, r.Value)
	case "TXT":
		parts := r.Chunks
		if len(parts) == 0 {
			parts = []string{r.Value}
		}
		return fmt.Sprintf("%s TXT \"%s\"", r.Name, strings.Join(parts, "\" \""))
	case "CNAME":
		return fmt.Sprintf("%s CNAME %s.", r.Name, r.Value)
	case "SRV":
		return fmt.Sprintf("%s SRV %d %s", r.Name, r.Priority, r.Value)
	}
	return fmt.Sprintf("%s %s %s", r.Name, r.Type, r.Value)
}
