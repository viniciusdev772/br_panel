package cloudflare

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

// DNSRecord is a record to create or update. Value follows the zone-file order of the data:
//   - A / AAAA: the address; CNAME: the target name;
//   - MX: the target name (Priority holds the preference);
//   - SRV: "priority weight port target";
//   - TXT: the whole text (a long value is sent as 255-byte strings, see Upsert).
type DNSRecord struct {
	Type     string
	Name     string
	Value    string
	Priority int // MX only
}

type srvData struct {
	Priority int    `json:"priority"`
	Weight   int    `json:"weight"`
	Port     int    `json:"port"`
	Target   string `json:"target"`
}

var (
	hostRe = regexp.MustCompile(`^(?:[a-z0-9_](?:[a-z0-9_-]{0,61}[a-z0-9_])?\.)+[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)
	// SPF mechanisms the panel adds itself; anything else is refused instead of written to the zone.
	spfMechRe = regexp.MustCompile(`^(?:mx|a|include:[a-z0-9._-]{1,253}|ip4:[0-9.]{7,15}(?:/[0-9]{1,2})?|ip6:[0-9a-f:.]{2,45}(?:/[0-9]{1,3})?)$`)
)

// ownedAMarker marks DNS A records managed by the panel's DNS load balancer (docs/adr/0011) in
// Cloudflare's record comment field, so SetA removes stale panel records without touching A
// records created manually or by other services.
const ownedAMarker = "brpanel:lb"

// ownedPrefixes identify records managed by the panel: TXT values for mail records (so upserting
// replaces the record of the same kind and leaves other TXT records alone) and the comment marker
// on panel-managed A records.
var ownedPrefixes = []string{"v=dkim1", "v=dmarc1", "v=stsv1", "v=tlsrptv1", ownedAMarker}

func ownedKind(txt string) string {
	l := strings.ToLower(strings.TrimSpace(txt))
	for _, p := range ownedPrefixes {
		if strings.HasPrefix(l, p) {
			return p
		}
	}
	return ""
}

func cleanName(s string) string {
	return strings.ToLower(strings.TrimSuffix(strings.TrimSpace(s), "."))
}

// validate normalizes the record and refuses anything that is not plain DNS data.
func (r DNSRecord) validate() (DNSRecord, error) {
	r.Type = strings.ToUpper(strings.TrimSpace(r.Type))
	r.Name = cleanName(r.Name)
	if !hostRe.MatchString(r.Name) {
		return r, fmt.Errorf("nome de registro inválido: %q", r.Name)
	}
	for _, c := range r.Value {
		if c < 0x20 && c != '\t' || c == 0x7f {
			return r, errors.New("o valor do registro tem caracteres de controle")
		}
	}
	switch r.Type {
	case "A":
		if ip := net.ParseIP(r.Value); ip == nil || ip.To4() == nil || strings.Contains(r.Value, ":") {
			return r, fmt.Errorf("IPv4 inválido: %q", r.Value)
		}
	case "AAAA":
		if ip := net.ParseIP(r.Value); ip == nil || !strings.Contains(r.Value, ":") {
			return r, fmt.Errorf("IPv6 inválido: %q", r.Value)
		}
	case "CNAME":
		r.Value = cleanName(r.Value)
		if !hostRe.MatchString(r.Value) {
			return r, fmt.Errorf("destino do CNAME inválido: %q", r.Value)
		}
	case "MX":
		r.Value = cleanName(r.Value)
		if !hostRe.MatchString(r.Value) {
			return r, fmt.Errorf("destino do MX inválido: %q", r.Value)
		}
		if r.Priority < 0 || r.Priority > 65535 {
			return r, errors.New("prioridade do MX inválida")
		}
	case "SRV":
		if _, err := parseSRV(r.Value); err != nil {
			return r, err
		}
	case "TXT":
		if strings.TrimSpace(r.Value) == "" || len(r.Value) > 2048 {
			return r, errors.New("TXT vazio ou maior que 2048 bytes")
		}
	default:
		return r, fmt.Errorf("tipo de registro não suportado: %q", r.Type)
	}
	return r, nil
}

func parseSRV(v string) (srvData, error) {
	f := strings.Fields(v)
	if len(f) != 4 {
		return srvData{}, fmt.Errorf("SRV inválido (use \"prioridade peso porta destino\"): %q", v)
	}
	var n [3]int
	for i := range n {
		x, err := strconv.Atoi(f[i])
		if err != nil || x < 0 || x > 65535 {
			return srvData{}, fmt.Errorf("SRV inválido: %q", v)
		}
		n[i] = x
	}
	t := cleanName(f[3])
	if !hostRe.MatchString(t) {
		return srvData{}, fmt.Errorf("destino do SRV inválido: %q", f[3])
	}
	return srvData{Priority: n[0], Weight: n[1], Port: n[2], Target: t}, nil
}

// txtContent is the API value of a TXT: plain up to 255 bytes, otherwise quoted strings of at most
// 255 bytes separated by a space, which Cloudflare stores as one record with several strings.
func txtContent(v string) string {
	if len(v) <= 255 {
		return v
	}
	var parts []string
	for len(v) > 255 {
		parts = append(parts, quote(v[:255]))
		v = v[255:]
	}
	return strings.Join(append(parts, quote(v)), " ")
}

func quote(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	return `"` + strings.ReplaceAll(s, `"`, `\"`) + `"`
}

// unquoteTXT reads a TXT as the API returns it: plain text, or one or more quoted strings that are
// joined (the way a resolver presents them).
func unquoteTXT(s string) string {
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, `"`) {
		return s
	}
	var b strings.Builder
	in := false
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case in && c == '\\' && i+1 < len(s):
			i++
			b.WriteByte(s[i])
		case c == '"':
			in = !in
		case in:
			b.WriteByte(c)
		}
	}
	return b.String()
}

func (c *Client) list(ctx context.Context, zone, typ, name string) ([]record, error) {
	var recs []record
	q := "/zones/" + zone + "/dns_records?per_page=100&type=" + url.QueryEscape(typ) + "&name=" + url.QueryEscape(name)
	err := c.do(ctx, http.MethodGet, q, nil, &recs)
	return recs, err
}

func (c *Client) write(ctx context.Context, zone, id string, rec record) error {
	if id == "" {
		return c.do(ctx, http.MethodPost, "/zones/"+zone+"/dns_records", rec, nil)
	}
	if !idRe.MatchString(id) {
		return errors.New("cloudflare: identificador de registro inesperado na resposta")
	}
	return c.do(ctx, http.MethodPut, "/zones/"+zone+"/dns_records/"+id, rec, nil)
}

func (c *Client) remove(ctx context.Context, zone, id string) error {
	if !idRe.MatchString(id) {
		return errors.New("cloudflare: identificador de registro inesperado na resposta")
	}
	return c.do(ctx, http.MethodDelete, "/zones/"+zone+"/dns_records/"+id, nil, nil)
}

// ListA returns the IPv4 addresses currently published as A records for domain.
func (c *Client) ListA(ctx context.Context, domain string) ([]string, error) {
	domain = cleanName(domain)
	if !hostRe.MatchString(domain) {
		return nil, fmt.Errorf("nome de registro inválido: %q", domain)
	}
	zone, err := c.zoneID(ctx, domain)
	if err != nil {
		return nil, err
	}
	have, err := c.list(ctx, zone, "A", domain)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(have))
	for _, r := range have {
		if ip := net.ParseIP(strings.TrimSpace(r.Content)); ip != nil && ip.To4() != nil {
			out = append(out, ip.To4().String())
		}
	}
	return out, nil
}

// SetA reconciles the set of panel-owned A records for domain to match ips with the given TTL
// (defaults to 120 s when ttl is 0). Missing IPs are created with the panel ownership comment
// (ownedAMarker, recognized by ownedKind) and existing matching IPs are updated to the requested
// TTL and ownership marker. Stale A records are deleted when they carry ownedAMarker OR when they
// have no marker but their IP appears in adopt (known panel/node public IPs left behind by an
// earlier EnsureA/EnsureServerA before load balancing existed).
//
// Unmarked A records whose IP is outside both ips and adopt belong to third parties: they are left
// intact and their IPs are returned in foreign so callers can warn the operator. All other record
// types are untouched. An empty ips list is refused so a domain is never left without any A record.
func (c *Client) SetA(ctx context.Context, domain string, ips, adopt []string, ttl int) (result string, foreign []string, err error) {
	domain = cleanName(domain)
	if !hostRe.MatchString(domain) {
		return "", nil, fmt.Errorf("nome de registro inválido: %q", domain)
	}
	if len(ips) == 0 {
		return "", nil, errors.New("a lista de IPs não pode ficar vazia (o domínio ficaria sem registro A)")
	}
	if ttl == 0 {
		ttl = 120
	}
	if ttl != 1 && (ttl < 60 || ttl > 86400) {
		return "", nil, fmt.Errorf("TTL inválido (%d s): use 1 (automático) ou entre 60 e 86400", ttl)
	}
	wantIPs := make([]string, 0, len(ips))
	wantSet := make(map[string]bool, len(ips))
	for _, raw := range ips {
		raw = strings.TrimSpace(raw)
		ip := net.ParseIP(raw)
		if ip == nil || ip.To4() == nil || strings.Contains(raw, ":") {
			return "", nil, fmt.Errorf("IPv4 inválido: %q", raw)
		}
		norm := ip.To4().String()
		if !wantSet[norm] {
			wantSet[norm] = true
			wantIPs = append(wantIPs, norm)
		}
	}
	adoptSet := make(map[string]bool, len(adopt))
	for _, raw := range adopt {
		raw = strings.TrimSpace(raw)
		if ip := net.ParseIP(raw); ip != nil && ip.To4() != nil && !strings.Contains(raw, ":") {
			adoptSet[ip.To4().String()] = true
		}
	}

	zone, err := c.zoneID(ctx, domain)
	if err != nil {
		return "", nil, err
	}
	have, err := c.list(ctx, zone, "A", domain)
	if err != nil {
		return "", nil, err
	}

	// Index existing A records by IPv4; keep the first match per IP, schedule stale panel/adopted
	// records for deletion after creates/updates succeed, and collect untouched foreign IPs.
	kept := make(map[string]record, len(have))
	var toDelete []record
	foreignSeen := map[string]bool{}
	for _, r := range have {
		if wantSet[r.Content] {
			if _, ok := kept[r.Content]; !ok {
				kept[r.Content] = r
				continue
			}
		}
		if ownedKind(r.Comment) == ownedAMarker || adoptSet[r.Content] {
			toDelete = append(toDelete, r)
			continue
		}
		if !wantSet[r.Content] && r.Content != "" && !foreignSeen[r.Content] {
			foreignSeen[r.Content] = true
			foreign = append(foreign, r.Content)
		}
	}

	// Create or update desired records first so a mid-flight failure never leaves the domain empty.
	created, updated, deleted := 0, 0, 0
	for _, ip := range wantIPs {
		cur, exists := kept[ip]
		want := record{
			Type:    "A",
			Name:    domain,
			Content: ip,
			TTL:     ttl,
			Comment: ownedAMarker,
		}
		if !exists {
			if err := c.write(ctx, zone, "", want); err != nil {
				return "", foreign, err
			}
			created++
			continue
		}
		want.Proxied = cur.Proxied
		if cur.TTL == ttl && ownedKind(cur.Comment) == ownedAMarker {
			continue
		}
		if err := c.write(ctx, zone, cur.ID, want); err != nil {
			return "", foreign, err
		}
		updated++
	}
	for _, r := range toDelete {
		if err := c.remove(ctx, zone, r.ID); err != nil {
			return "", foreign, err
		}
		deleted++
	}

	switch {
	case created == 0 && updated == 0 && deleted == 0:
		return "já estava correto", foreign, nil
	case updated == 0 && deleted == 0:
		return "criado", foreign, nil
	default:
		return "atualizado", foreign, nil
	}
}

// Upsert creates the record, or updates the one that is "the same record" in the sense below, and
// does nothing when it is already right. It never deletes anything and never touches records of
// other services that share the name:
//   - A, AAAA, CNAME: one per name; the existing one is updated (the orange-cloud choice is kept);
//   - MX: matched by name and target; a different target is a new record (a second MX);
//   - SRV: matched by name and target;
//   - TXT: a DKIM/DMARC/MTA-STS/TLS-RPT value replaces the record of that kind at the name; any other
//     text is matched exactly and created when absent. For SPF use EnsureSPF.
//
// The result is "criado", "atualizado" or "já estava correto".
func (c *Client) Upsert(ctx context.Context, in DNSRecord) (string, error) {
	rec, err := in.validate()
	if err != nil {
		return "", err
	}
	if rec.Type == "TXT" && strings.HasPrefix(strings.ToLower(strings.TrimSpace(rec.Value)), "v=spf1") {
		return "", errors.New("registros SPF devem ser criados com EnsureSPF, que junta com o que já existe")
	}
	zone, err := c.zoneID(ctx, rec.Name)
	if err != nil {
		return "", err
	}
	have, err := c.list(ctx, zone, rec.Type, rec.Name)
	if err != nil {
		return "", err
	}
	want := record{Type: rec.Type, Name: rec.Name, TTL: 1}
	var match *record
	switch rec.Type {
	case "A", "AAAA", "CNAME":
		want.Content = rec.Value
		if len(have) > 0 {
			match = &have[0]
			want.Proxied = match.Proxied
		}
	case "MX":
		want.Content, want.Priority = rec.Value, &rec.Priority
		for i := range have {
			if cleanName(have[i].Content) == rec.Value {
				match = &have[i]
			}
		}
	case "SRV":
		d, _ := parseSRV(rec.Value)
		want.Data = &d
		for i := range have {
			if have[i].Data != nil && cleanName(have[i].Data.Target) == d.Target {
				match = &have[i]
			}
		}
	case "TXT":
		want.Content = txtContent(rec.Value)
		kind := ownedKind(rec.Value)
		for i := range have {
			cur := unquoteTXT(have[i].Content)
			if cur == rec.Value || (kind != "" && ownedKind(cur) == kind) {
				match = &have[i]
				if cur == rec.Value {
					break // an exact match wins over a record of the same kind
				}
			}
		}
	}
	if match == nil {
		return "criado", c.write(ctx, zone, "", want)
	}
	if sameRecord(*match, want) {
		return "já estava correto", nil
	}
	return "atualizado", c.write(ctx, zone, match.ID, want)
}

func sameRecord(have, want record) bool {
	switch want.Type {
	case "TXT":
		return unquoteTXT(have.Content) == unquoteTXT(want.Content)
	case "MX":
		return cleanName(have.Content) == want.Content && have.Priority != nil && *have.Priority == *want.Priority
	case "SRV":
		return have.Data != nil && want.Data != nil && cleanName(have.Data.Target) == want.Data.Target &&
			have.Data.Priority == want.Data.Priority && have.Data.Weight == want.Data.Weight && have.Data.Port == want.Data.Port
	case "CNAME":
		return cleanName(have.Content) == want.Content
	}
	return have.Content == want.Content
}

// MergeSPF adds one mechanism (mx, a, include:x, ip4:x, ip6:x) to an existing SPF policy and returns
// the new text, keeping every other term and the final "all". changed is false when the mechanism
// is already there. A policy that ends in redirect= is refused: mechanisms added to it would be
// ignored by receivers.
func MergeSPF(existing, mech string) (merged string, changed bool, err error) {
	mech = strings.ToLower(strings.TrimSpace(mech))
	if !spfMechRe.MatchString(mech) {
		return "", false, fmt.Errorf("mecanismo SPF inválido: %q", mech)
	}
	f := strings.Fields(strings.TrimSpace(existing))
	if len(f) == 0 || !strings.EqualFold(f[0], "v=spf1") {
		return "", false, errors.New("o registro existente não é um SPF")
	}
	terms := f[1:]
	var all string
	for i, t := range terms {
		l := strings.ToLower(t)
		if strings.HasPrefix(l, "redirect=") {
			return "", false, errors.New("o SPF atual termina com redirect=; mecanismos acrescentados seriam ignorados. Edite o SPF à mão")
		}
		if strings.TrimLeft(l, "+-~?") == "all" {
			all = t
			terms = append(append([]string{}, terms[:i]...), terms[i+1:]...)
			break
		}
	}
	for _, t := range terms {
		if strings.EqualFold(strings.TrimPrefix(t, "+"), mech) {
			return existing, false, nil
		}
	}
	out := append([]string{"v=spf1"}, terms...)
	out = append(out, mech)
	if all != "" {
		out = append(out, all)
	}
	return strings.Join(out, " "), true, nil
}

// EnsureSPF makes the SPF of name allow mech without ever creating a second v=spf1 record:
//   - no SPF yet: creates "v=spf1 <mech> -all";
//   - one SPF: merges the mechanism into it (see MergeSPF) and updates that record;
//   - more than one SPF: refuses (the zone is already invalid and merging would be a guess).
//
// count, when not nil, returns how many DNS-querying terms a policy needs (mailcheck.SPFLookups);
// a merge that would pass 10 is refused with an explanation and nothing is written.
func (c *Client) EnsureSPF(ctx context.Context, name, mech string, count func(policy string) (int, error)) (string, error) {
	name = cleanName(name)
	if !hostRe.MatchString(name) {
		return "", fmt.Errorf("nome de registro inválido: %q", name)
	}
	zone, err := c.zoneID(ctx, name)
	if err != nil {
		return "", err
	}
	have, err := c.list(ctx, zone, "TXT", name)
	if err != nil {
		return "", err
	}
	var spf []record
	for _, r := range have {
		if l := strings.ToLower(unquoteTXT(r.Content)); l == "v=spf1" || strings.HasPrefix(l, "v=spf1 ") {
			spf = append(spf, r)
		}
	}
	if len(spf) > 1 {
		return "", fmt.Errorf("%s já tem %d registros SPF; deixe só um e tente de novo (com mais de um, o SPF é inválido)", name, len(spf))
	}
	var text string
	var id string
	if len(spf) == 0 {
		var changed bool
		text, changed, err = MergeSPF("v=spf1 -all", mech)
		if err != nil || !changed {
			return "", err
		}
	} else {
		id = spf[0].ID
		var changed bool
		text, changed, err = MergeSPF(unquoteTXT(spf[0].Content), mech)
		if err != nil {
			return "", err
		}
		if !changed {
			return "já estava correto", nil
		}
	}
	if count != nil {
		n, err := count(text)
		if err != nil {
			return "", fmt.Errorf("não consegui contar as consultas do SPF: %w", err)
		}
		if n > 10 {
			return "", fmt.Errorf("com %s o SPF de %s faria %d consultas de DNS e o limite é 10: ele deixaria de valer e o e-mail seria rejeitado. Nada foi alterado; troque includes por ip4:/ip6: ou remova serviços que não usa", mech, name, n)
		}
	}
	res := "atualizado"
	if id == "" {
		res = "criado"
	}
	return res, c.write(ctx, zone, id, record{Type: "TXT", Name: name, Content: txtContent(text), TTL: 1})
}
