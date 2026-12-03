package mailcheck

import (
	"context"
	"fmt"
	"net"
	"strconv"
	"strings"
)

const (
	spfMaxLookups = 10 // RFC 7208 section 4.6.4
	spfMaxVoids   = 2
	spfMaxDepth   = 12
	spfHardStop   = 30 // stop resolving once the record is clearly over the limit
)

// spfRecords returns the TXT records of name that are SPF policies.
func spfRecords(recs []string) []string {
	var out []string
	for _, r := range recs {
		t := strings.TrimSpace(r)
		l := strings.ToLower(t)
		if l == "v=spf1" || strings.HasPrefix(l, "v=spf1 ") {
			out = append(out, t)
		}
	}
	return out
}

// spfResult is what walking one SPF policy found.
type spfResult struct {
	Lookups   int
	Voids     int
	Authorize bool            // some mechanism with the "pass" qualifier matches the IP
	Includes  map[string]bool // every include: and redirect= domain seen, lower case
	All       string          // qualifier of the top record's "all" ("" when absent)
	Truncated bool            // stopped early: too many lookups or too deep
	Err       error           // DNS failure other than "not found"
}

type spfWalk struct {
	ctx  context.Context
	r    Resolver
	ip   net.IP
	res  *spfResult
	seen map[string]bool
}

// walkSPF resolves the policy of domain recursively and counts the DNS-querying terms, the way a
// receiving server would, to tell whether the IP is authorized and whether the limit of 10 is blown.
func walkSPF(ctx context.Context, r Resolver, domain, ip string) spfResult {
	res := spfResult{Includes: map[string]bool{}}
	w := &spfWalk{ctx: ctx, r: r, ip: net.ParseIP(ip), res: &res, seen: map[string]bool{}}
	w.eval(lower(domain), 0, true)
	return res
}

func (w *spfWalk) void() { w.res.Voids++ }

func (w *spfWalk) eval(domain string, depth int, top bool) {
	if depth > spfMaxDepth || w.res.Lookups > spfHardStop {
		w.res.Truncated = true
		return
	}
	if w.seen[domain] {
		return // loop; the receiver would stop here too
	}
	w.seen[domain] = true
	recs, err := txt(w.ctx, w.r, domain)
	if err != nil {
		w.res.Err = err
		return
	}
	spf := spfRecords(recs)
	if len(spf) != 1 {
		w.void()
		return
	}
	w.policy(domain, spf[0], depth, top)
}

// SPFLookups counts the DNS-querying terms a policy text would need when published (includes are
// followed on the network through r). Callers use it before writing an SPF record, to refuse one
// that passes the limit of 10.
func SPFLookups(ctx context.Context, r Resolver, policy string) (int, error) {
	res := spfResult{Includes: map[string]bool{}}
	w := &spfWalk{ctx: ctx, r: r, res: &res, seen: map[string]bool{}}
	w.policy("", policy, 0, true)
	return res.Lookups, res.Err
}

// policy evaluates the terms of one SPF record; domain is the name that owns it.
func (w *spfWalk) policy(domain, record string, depth int, top bool) {
	for _, term := range strings.Fields(record)[1:] {
		q := byte('+')
		if strings.IndexByte("+-~?", term[0]) >= 0 {
			q, term = term[0], term[1:]
		}
		low := strings.ToLower(term)
		name, arg, _ := strings.Cut(low, ":")
		cidr := ""
		if i := strings.IndexByte(name, '/'); i >= 0 { // "a/24", "mx/24"
			name, cidr = name[:i], name[i:]
		}
		if j := strings.IndexByte(arg, '/'); j >= 0 {
			arg, cidr = arg[:j], arg[j:]
		}
		pass := q == '+'
		switch {
		case name == "all":
			if top {
				w.res.All = string(q)
			}
		case name == "ip4" || name == "ip6":
			if pass && w.ipMatch(arg+cidr) {
				w.res.Authorize = true
			}
		case name == "include":
			w.res.Lookups++
			w.res.Includes[arg] = true
			w.eval(arg, depth+1, false)
		case strings.HasPrefix(name, "redirect="):
			w.res.Lookups++
			target := strings.TrimPrefix(name, "redirect=")
			w.res.Includes[target] = true
			w.eval(target, depth+1, top)
		case name == "a" || name == "mx":
			w.res.Lookups++
			target := arg
			if target == "" {
				target = domain
			}
			if pass && w.hostMatch(name == "mx", target, cidr) {
				w.res.Authorize = true
			}
		case name == "ptr" || name == "exists":
			w.res.Lookups++
		}
	}
}

// hostMatch resolves an a/mx mechanism and compares the addresses with the IP.
func (w *spfWalk) hostMatch(mx bool, target, cidr string) bool {
	hosts := []string{target}
	if mx {
		mxs, err := w.r.LookupMX(w.ctx, target)
		if err != nil || len(mxs) == 0 {
			w.void()
			return false
		}
		hosts = nil
		for _, m := range mxs {
			hosts = append(hosts, lower(m.Host))
		}
	}
	for _, h := range hosts {
		addrs, err := w.r.LookupHost(w.ctx, h)
		if err != nil || len(addrs) == 0 {
			if !mx {
				w.void()
			}
			continue
		}
		for _, a := range addrs {
			if w.ipMatch(a + cidr) {
				return true
			}
		}
	}
	return false
}

// ipMatch compares the IP with "addr" or "addr/bits".
func (w *spfWalk) ipMatch(s string) bool {
	if w.ip == nil {
		return false
	}
	if !strings.Contains(s, "/") {
		p := net.ParseIP(s)
		return p != nil && p.Equal(w.ip)
	}
	_, n, err := net.ParseCIDR(s)
	if err != nil {
		// "a/24" style without a usable address: ignore.
		return false
	}
	return n.Contains(w.ip)
}

func checkSPF(ctx context.Context, in *Input) Item {
	it := Item{ID: "spf", Title: "SPF: quem pode enviar e-mail pelo domínio"}
	recs, err := txt(ctx, in.Resolver, in.Domain)
	if err != nil {
		it.State, it.Detail = Skip, "Não foi possível consultar o DNS agora: "+err.Error()
		return it
	}
	spf := spfRecords(recs)
	suggest := "v=spf1 mx -all"
	if in.Relay != nil && in.Relay.SPFInclude != "" {
		suggest = "v=spf1 mx include:" + in.Relay.SPFInclude + " -all"
	}
	switch {
	case len(spf) == 0:
		it.State = Error
		it.Detail = fmt.Sprintf("%s não tem registro SPF. Sem ele, Gmail e Outlook desconfiam de tudo que você envia.", in.Domain)
		it.Fix = fmt.Sprintf("Crie um registro TXT em %s com o valor: %s", in.Domain, suggest)
		return it
	case len(spf) > 1:
		it.State = Error
		it.Detail = fmt.Sprintf("%s tem %d registros SPF. Quando há mais de um, o SPF inteiro é considerado inválido.", in.Domain, len(spf))
		it.Fix = "Junte tudo em um único registro TXT que comece com v=spf1 e apague os outros."
		return it
	}
	res := walkSPF(ctx, in.Resolver, in.Domain, in.IPv4)
	switch {
	case res.Err != nil:
		it.State, it.Detail = Skip, "Não foi possível resolver todo o SPF agora: "+res.Err.Error()
	case res.Lookups > spfMaxLookups:
		n := strconv.Itoa(res.Lookups)
		if res.Truncated {
			n = "mais de " + n
		}
		it.State = Error
		it.Detail = fmt.Sprintf("O SPF faz %s consultas de DNS; o limite é %d. Acima disso ele falha (permerror) e o e-mail pode ser rejeitado.", n, spfMaxLookups)
		it.Fix = "Troque includes por endereços ip4:/ip6: ou remova serviços que você não usa mais."
	case in.Relay != nil && in.Relay.SPFInclude != "" && !res.Includes[strings.ToLower(in.Relay.SPFInclude)]:
		it.State = Error
		it.Detail = fmt.Sprintf("O e-mail sai pelo relay %s, mas o SPF não inclui %s.", in.Relay.Host, in.Relay.SPFInclude)
		it.Fix = fmt.Sprintf("Acrescente include:%s ao SPF: %s", in.Relay.SPFInclude, suggest)
	case (in.Relay == nil || in.Relay.SPFInclude == "") && !res.Authorize:
		it.State = Error
		it.Detail = fmt.Sprintf("O SPF de %s não autoriza o IP deste servidor (%s).", in.Domain, in.IPv4)
		it.Fix = fmt.Sprintf("Acrescente ip4:%s (ou mx) ao SPF. Exemplo: %s", in.IPv4, suggest)
	case res.All == "+" || res.All == "?" || res.All == "":
		it.State = Warn
		it.Detail = "O SPF não termina com -all ou ~all, então não diz o que fazer com remetentes não autorizados."
		it.Fix = "Termine o registro com -all (ou ~all enquanto você ainda está testando)."
	case res.Voids > spfMaxVoids:
		it.State = Warn
		it.Detail = fmt.Sprintf("O SPF consulta %d nomes que não existem; mais de %d causa erro em alguns receptores.", res.Voids, spfMaxVoids)
		it.Fix = "Remova do SPF os includes e nomes que não existem mais."
	default:
		it.State = OK
		it.Detail = fmt.Sprintf("Um único registro SPF, %d de %d consultas, autoriza este servidor.", res.Lookups, spfMaxLookups)
		if res.All == "~" {
			it.Detail += " Termina com ~all (tolerante); troque por -all quando tudo estiver funcionando."
		}
	}
	if it.State == OK && in.IPv6 != "" && in.Relay == nil {
		if r6 := walkSPF(ctx, in.Resolver, in.Domain, in.IPv6); !r6.Authorize {
			it.State = Warn
			it.Detail += fmt.Sprintf(" Mas o IPv6 %s não está autorizado.", in.IPv6)
			it.Fix = fmt.Sprintf("Acrescente ip6:%s ao SPF ou desligue o envio por IPv6.", in.IPv6)
		}
	}
	return it
}

// checkSPFHelo looks at the SPF of the host name itself, which receivers consult for the HELO.
func checkSPFHelo(ctx context.Context, in *Input) Item {
	it := Item{ID: "spf-helo", Title: "SPF do nome do servidor (HELO)", Optional: true}
	recs, err := txt(ctx, in.Resolver, in.Host)
	if err != nil {
		it.State, it.Detail = Skip, "Não foi possível consultar o DNS agora: "+err.Error()
		return it
	}
	if len(spfRecords(recs)) == 0 {
		it.State = Warn
		it.Detail = fmt.Sprintf("%s não tem SPF próprio. Alguns receptores conferem o nome com que o servidor se apresenta.", in.Host)
		it.Fix = fmt.Sprintf("Crie um TXT em %s com o valor: v=spf1 a -all", in.Host)
		return it
	}
	it.State = OK
	it.Detail = fmt.Sprintf("%s tem SPF próprio.", in.Host)
	return it
}
