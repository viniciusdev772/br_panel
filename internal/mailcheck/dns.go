package mailcheck

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
)

func isNotFound(err error) bool {
	var d *net.DNSError
	return errors.As(err, &d) && d.IsNotFound
}

// txt looks up TXT records; a name that does not exist is "no records", not an error.
func txt(ctx context.Context, r Resolver, name string) ([]string, error) {
	out, err := r.LookupTXT(ctx, name)
	if err != nil && isNotFound(err) {
		return nil, nil
	}
	return out, err
}

func lower(s string) string { return strings.ToLower(strings.TrimSuffix(strings.TrimSpace(s), ".")) }

func hasIP(addrs []string, ip string) bool {
	want := net.ParseIP(ip)
	for _, a := range addrs {
		if p := net.ParseIP(a); p != nil && want != nil && p.Equal(want) {
			return true
		}
	}
	return false
}

func checkAddress(ctx context.Context, in *Input) Item {
	it := Item{ID: "dns-a", Title: "Endereço do servidor de e-mail (registro A)"}
	addrs, err := in.Resolver.LookupHost(ctx, in.Host)
	switch {
	case err != nil && !isNotFound(err):
		it.State, it.Detail = Skip, "Não foi possível consultar o DNS agora: "+err.Error()
		it.Fix = "Tente conferir de novo em alguns minutos."
	case len(addrs) == 0:
		it.State = Error
		it.Detail = fmt.Sprintf("%s ainda não aponta para nenhum endereço.", in.Host)
		it.Fix = fmt.Sprintf("Crie no DNS do domínio um registro A de %s apontando para %s. Sem ele ninguém consegue entregar e-mail para você.", in.Host, in.IPv4)
	case !hasIP(addrs, in.IPv4):
		it.State = Error
		it.Detail = fmt.Sprintf("%s aponta para %s, mas este servidor é %s.", in.Host, strings.Join(addrs, ", "), in.IPv4)
		it.Fix = fmt.Sprintf("Corrija o registro A de %s para %s. Se o domínio usa a nuvem laranja da Cloudflare, desligue o proxy (deixe só DNS): e-mail não passa por ele.", in.Host, in.IPv4)
	default:
		it.State = OK
		it.Detail = fmt.Sprintf("%s aponta para %s.", in.Host, in.IPv4)
		if in.IPv6 != "" && !hasIP(addrs, in.IPv6) {
			it.State = Warn
			it.Detail += fmt.Sprintf(" Falta o registro AAAA para %s.", in.IPv6)
			it.Fix = "Crie o AAAA (e o DNS reverso do IPv6) ou desligue o envio por IPv6; um IPv6 sem registros piora a reputação."
		}
	}
	return it
}

func checkMX(ctx context.Context, in *Input) Item {
	it := Item{ID: "mx", Title: "Para onde o e-mail do domínio é entregue (MX)"}
	mxs, err := in.Resolver.LookupMX(ctx, in.Domain)
	if err != nil && !isNotFound(err) {
		// Go reports "no MX" for some resolvers as an error that is not NotFound; treat other errors as unknown.
		it.State, it.Detail = Skip, "Não foi possível consultar o DNS agora: "+err.Error()
		return it
	}
	if len(mxs) == 0 {
		it.State = Error
		it.Detail = fmt.Sprintf("%s não tem registro MX: ninguém sabe onde entregar o e-mail.", in.Domain)
		it.Fix = fmt.Sprintf("Crie um registro MX em %s com prioridade 10 apontando para %s.", in.Domain, in.Host)
		return it
	}
	found := false
	var bad []string
	for _, m := range mxs {
		h := lower(m.Host)
		if net.ParseIP(h) != nil {
			bad = append(bad, h+" é um número de IP; o MX precisa ser um nome")
			continue
		}
		if c, err := in.Resolver.LookupCNAME(ctx, h); err == nil && lower(c) != "" && lower(c) != h {
			bad = append(bad, h+" é um apelido (CNAME); o MX precisa apontar direto para um nome com registro A")
			continue
		}
		if h == lower(in.Host) {
			found = true
		}
	}
	switch {
	case len(bad) > 0:
		it.State = Error
		it.Detail = "MX inválido: " + strings.Join(bad, "; ") + "."
		it.Fix = fmt.Sprintf("Aponte o MX de %s para %s (nome com registro A).", in.Domain, in.Host)
	case !found:
		it.State = Warn
		names := make([]string, 0, len(mxs))
		for _, m := range mxs {
			names = append(names, lower(m.Host))
		}
		it.Detail = fmt.Sprintf("O MX de %s aponta para %s, não para este servidor (%s).", in.Domain, strings.Join(names, ", "), in.Host)
		it.Fix = fmt.Sprintf("Se este servidor deve receber o e-mail do domínio, troque o MX para %s. Se o e-mail continua em outro lugar de propósito, ignore este aviso.", in.Host)
	default:
		it.State = OK
		it.Detail = fmt.Sprintf("O MX de %s aponta para %s.", in.Domain, in.Host)
	}
	return it
}

// checkPTR validates the reverse DNS of the IPv4 and returns the names it found, which the
// caller uses to guess the VPS provider.
func checkPTR(ctx context.Context, in *Input) (Item, []string) {
	it := Item{ID: "ptr", Title: "DNS reverso do IP (PTR)"}
	names, err := in.Resolver.LookupAddr(ctx, in.IPv4)
	if err != nil && !isNotFound(err) {
		it.State, it.Detail = Skip, "Não foi possível consultar o DNS reverso agora: "+err.Error()
		return it, nil
	}
	for i := range names {
		names[i] = lower(names[i])
	}
	host := lower(in.Host)
	fix := fmt.Sprintf("Peça ao provedor da VPS que o DNS reverso de %s seja %s (o registro A precisa existir antes).", in.IPv4, in.Host)
	switch {
	case len(names) == 0:
		it.State = Error
		it.Detail = fmt.Sprintf("O IP %s não tem DNS reverso. O Gmail e a maioria dos servidores recusam ou mandam para o spam e-mail vindo de IP sem ele.", in.IPv4)
		it.Fix = fix
	case !contains(names, host):
		it.State = Error
		it.Detail = fmt.Sprintf("O DNS reverso de %s é %s, mas deveria ser %s.", in.IPv4, strings.Join(names, ", "), in.Host)
		if genericPTR(names[0], in.IPv4) {
			it.Detail += " Esse é o nome padrão do provedor, que serviços de e-mail tratam como suspeito."
		}
		it.Fix = fix
	default:
		// FCrDNS: the name must resolve back to this IP.
		addrs, _ := in.Resolver.LookupHost(ctx, host)
		if !hasIP(addrs, in.IPv4) {
			it.State = Error
			it.Detail = fmt.Sprintf("O DNS reverso é %s, mas esse nome não aponta de volta para %s (o \"confere nos dois sentidos\" falhou).", in.Host, in.IPv4)
			it.Fix = fmt.Sprintf("Crie o registro A de %s apontando para %s.", in.Host, in.IPv4)
		} else {
			it.State = OK
			it.Detail = fmt.Sprintf("%s ↔ %s: o reverso e o nome conferem nos dois sentidos.", in.IPv4, in.Host)
		}
	}
	if in.IPv6 != "" && it.State == OK {
		n6, err := in.Resolver.LookupAddr(ctx, in.IPv6)
		if (err != nil && !isNotFound(err)) || !contains(lowerAll(n6), host) {
			it.State = Warn
			it.Detail += fmt.Sprintf(" Mas o IPv6 %s não tem o mesmo DNS reverso.", in.IPv6)
			it.Fix = "Peça também o DNS reverso do IPv6, ou desligue o envio por IPv6."
		}
	}
	return it, names
}

func lowerAll(ss []string) []string {
	out := make([]string, len(ss))
	for i, s := range ss {
		out[i] = lower(s)
	}
	return out
}

func contains(ss []string, s string) bool {
	for _, x := range ss {
		if x == s {
			return true
		}
	}
	return false
}
