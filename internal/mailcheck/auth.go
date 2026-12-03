package mailcheck

import (
	"context"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
)

// parseTags splits "k=v; k2=v2" into a map (keys lower case, values trimmed).
func parseTags(s string) map[string]string {
	m := map[string]string{}
	for _, part := range strings.Split(s, ";") {
		k, v, ok := strings.Cut(part, "=")
		if !ok {
			continue
		}
		k = strings.ToLower(strings.TrimSpace(k))
		if _, dup := m[k]; !dup {
			m[k] = strings.TrimSpace(v)
		}
	}
	return m
}

func squash(s string) string { return strings.Join(strings.Fields(s), "") }

func (in *Input) expectedNamed(sub string) []Record {
	var out []Record
	for _, r := range in.Expected {
		if strings.EqualFold(r.Type, "TXT") && strings.Contains(strings.ToLower(r.Name), sub) {
			out = append(out, r)
		}
	}
	return out
}

// rsaBits returns the size of the RSA key in a DKIM p= value, or 0 when it is not an RSA key.
func rsaBits(p string) int {
	der, err := base64.StdEncoding.DecodeString(squash(p))
	if err != nil {
		return 0
	}
	pub, err := x509.ParsePKIXPublicKey(der)
	if err != nil {
		return 0
	}
	if k, ok := pub.(*rsa.PublicKey); ok {
		return k.N.BitLen()
	}
	return 0
}

func checkDKIM(ctx context.Context, in *Input) Item {
	it := Item{ID: "dkim", Title: "DKIM: assinatura das mensagens"}
	exp := in.expectedNamed("._domainkey.")
	if len(exp) == 0 {
		it.State = Skip
		it.Detail = "O servidor ainda não informou a chave de assinatura (DKIM) deste domínio."
		it.Fix = "Termine a configuração do servidor de e-mail e confira de novo."
		return it
	}
	var problems, notes []string
	rsaSeen, anyEd := false, false
	for _, e := range exp {
		want := parseTags(e.Value)
		recs, err := txt(ctx, in.Resolver, e.Name)
		if err != nil {
			it.State, it.Detail = Skip, "Não foi possível consultar o DNS agora: "+err.Error()
			return it
		}
		var got map[string]string
		for _, r := range recs {
			if t := parseTags(r); strings.HasPrefix(strings.ToUpper(strings.TrimSpace(r)), "V=DKIM1") || t["p"] != "" {
				got = t
				break
			}
		}
		switch {
		case got == nil:
			problems = append(problems, fmt.Sprintf("%s não existe no DNS", e.Name))
		case squash(got["p"]) != squash(want["p"]):
			problems = append(problems, fmt.Sprintf("a chave publicada em %s é diferente da do servidor (confira se o valor foi colado inteiro, sem cortar o final)", e.Name))
		default:
			if strings.EqualFold(want["k"], "ed25519") {
				anyEd = true
				continue
			}
			rsaSeen = true
			switch bits := rsaBits(got["p"]); {
			case bits == 0:
			case bits < 1024:
				problems = append(problems, fmt.Sprintf("a chave de %s tem só %d bits", e.Name, bits))
			case bits < 2048:
				notes = append(notes, fmt.Sprintf("a chave de %s tem %d bits; o recomendado é 2048", e.Name, bits))
			}
		}
	}
	switch {
	case len(problems) > 0:
		it.State = Error
		it.Detail = "A assinatura DKIM não confere: " + strings.Join(problems, "; ") + "."
		it.Fix = "Copie de novo o registro TXT de DKIM mostrado pelo painel. Se o seu DNS pede o valor em partes de até 255 letras, use \"copiar em partes\"."
	case anyEd && !rsaSeen:
		it.State = Warn
		it.Detail = "Só existe chave DKIM Ed25519. Gmail, Microsoft 365 e Yahoo ainda não verificam esse tipo sozinho, então para eles a mensagem parece não assinada."
		it.Fix = "Mantenha também uma chave RSA de 2048 bits."
	case len(notes) > 0:
		it.State = Warn
		it.Detail = "DKIM publicado e igual ao do servidor, mas " + strings.Join(notes, "; ") + "."
		it.Fix = "Gere uma chave RSA de 2048 bits, publique-a com um novo seletor e remova a antiga."
	default:
		it.State = OK
		it.Detail = "A chave DKIM publicada no DNS é a mesma do servidor."
	}
	return it
}

func checkDMARC(ctx context.Context, in *Input) Item {
	it := Item{ID: "dmarc", Title: "DMARC: o que fazer com e-mail falso do seu domínio"}
	name := "_dmarc." + in.Domain
	recs, err := txt(ctx, in.Resolver, name)
	if err != nil {
		it.State, it.Detail = Skip, "Não foi possível consultar o DNS agora: "+err.Error()
		return it
	}
	var d []string
	for _, r := range recs {
		if strings.HasPrefix(strings.ToUpper(strings.TrimSpace(r)), "V=DMARC1") {
			d = append(d, r)
		}
	}
	rua := "dmarc@" + in.Domain
	suggest := fmt.Sprintf("v=DMARC1; p=none; rua=mailto:%s; adkim=r; aspf=r; fo=1", rua)
	switch {
	case len(d) == 0:
		it.State = Error
		it.Detail = fmt.Sprintf("%s não tem DMARC. Gmail, Yahoo e Outlook pedem esse registro de quem envia muito e ele melhora a nota de qualquer remetente.", in.Domain)
		it.Fix = fmt.Sprintf("Crie um TXT em %s com o valor: %s. Depois de 2 a 4 semanas sem problemas, mude para p=quarantine e depois p=reject.", name, suggest)
		return it
	case len(d) > 1:
		it.State = Error
		it.Detail = fmt.Sprintf("%s tem %d registros DMARC; com mais de um, nenhum vale.", name, len(d))
		it.Fix = "Deixe só um registro."
		return it
	}
	t := parseTags(d[0])
	p := strings.ToLower(t["p"])
	if p != "none" && p != "quarantine" && p != "reject" {
		it.State = Error
		it.Detail = "O DMARC não tem uma política válida (p= deve ser none, quarantine ou reject)."
		it.Fix = "Use: " + suggest
		return it
	}
	// External report addresses must be authorized by the receiving domain (RFC 7489 7.1).
	var unauthorized []string
	for _, a := range strings.Split(t["rua"], ",") {
		a = strings.TrimSpace(a)
		addr, ok := strings.CutPrefix(strings.ToLower(a), "mailto:")
		if !ok {
			continue
		}
		if i := strings.IndexByte(addr, '!'); i >= 0 {
			addr = addr[:i]
		}
		_, dom, ok := strings.Cut(addr, "@")
		if !ok || dom == "" || dom == lower(in.Domain) || strings.HasSuffix(dom, "."+lower(in.Domain)) {
			continue
		}
		auth, err := txt(ctx, in.Resolver, lower(in.Domain)+"._report._dmarc."+dom)
		okAuth := false
		for _, r := range auth {
			if strings.HasPrefix(strings.ToUpper(strings.TrimSpace(r)), "V=DMARC1") {
				okAuth = true
			}
		}
		if err == nil && !okAuth {
			unauthorized = append(unauthorized, addr)
		}
	}
	switch {
	case len(unauthorized) > 0:
		it.State = Warn
		it.Detail = "Os relatórios do DMARC vão para " + strings.Join(unauthorized, ", ") + ", que é de outro domínio e não autorizou receber os seus relatórios; eles serão ignorados."
		it.Fix = fmt.Sprintf("Use um endereço do próprio domínio (como %s) ou peça ao dono do outro domínio para publicar %s._report._dmarc.<domínio deles> com v=DMARC1.", rua, in.Domain)
	case t["rua"] == "":
		it.State = Warn
		it.Detail = "O DMARC não pede relatórios (falta rua=). Sem eles você não vê quem está falsificando o seu domínio."
		it.Fix = "Acrescente rua=mailto:" + rua + " ao registro."
	case p == "none":
		it.State = OK
		it.Detail = "DMARC publicado em modo de observação (p=none). É o certo para começar."
	default:
		it.State = OK
		it.Detail = "DMARC publicado com p=" + p + "."
	}
	return it
}

func checkMTASTS(ctx context.Context, in *Input) Item {
	it := Item{ID: "mta-sts", Title: "MTA-STS: exigir conexão segura ao enviar para você", Optional: true}
	recs, err := txt(ctx, in.Resolver, "_mta-sts."+in.Domain)
	if err != nil {
		it.State, it.Detail = Skip, "Não foi possível consultar o DNS agora: "+err.Error()
		return it
	}
	var sts []string
	for _, r := range recs {
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(r)), "v=stsv1") {
			sts = append(sts, r)
		}
	}
	if len(sts) == 0 {
		it.State = Warn
		it.Detail = "MTA-STS não está configurado. É opcional, mas impede que alguém force o e-mail recebido a trafegar sem criptografia."
		it.Fix = "Crie os registros mostrados na tela de DNS (TXT _mta-sts, o nome mta-sts e o arquivo de política)."
		return it
	}
	if len(sts) > 1 || parseTags(sts[0])["id"] == "" {
		it.State = Error
		it.Detail = "O TXT _mta-sts deve ser único e ter id=."
		it.Fix = "Use: v=STSv1; id=<data, por exemplo 20261203T000000>"
		return it
	}
	url := "https://mta-sts." + in.Domain + "/.well-known/mta-sts.txt"
	c := *in.HTTP
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		it.State, it.Detail = Skip, err.Error()
		return it
	}
	resp, err := c.Do(req)
	if err != nil {
		it.State = Error
		it.Detail = "Não consegui abrir " + url + ": " + err.Error()
		it.Fix = fmt.Sprintf("Crie o registro A de mta-sts.%s apontando para este servidor, com certificado HTTPS válido, e publique o arquivo de política nesse endereço.", in.Domain)
		return it
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	switch {
	case resp.StatusCode != http.StatusOK:
		it.State = Error
		it.Detail = fmt.Sprintf("O arquivo de política respondeu HTTP %d (precisa ser 200, sem redirecionamento).", resp.StatusCode)
		it.Fix = "Sirva o arquivo direto em " + url + "."
		return it
	case !strings.HasPrefix(ct, "text/plain"):
		it.State = Error
		it.Detail = "O arquivo de política deve ter Content-Type text/plain; veio " + strconv.Quote(ct) + "."
		it.Fix = "Configure o tipo text/plain para esse arquivo."
		return it
	}
	pol := map[string][]string{}
	for _, line := range strings.Split(string(body), "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(line), ":")
		if ok {
			k = strings.ToLower(strings.TrimSpace(k))
			pol[k] = append(pol[k], strings.TrimSpace(v))
		}
	}
	mxOK := false
	for _, pat := range pol["mx"] {
		if mxPatternMatches(pat, in.Host) {
			mxOK = true
		}
	}
	age, _ := strconv.Atoi(first(pol["max_age"]))
	mode := first(pol["mode"])
	switch {
	case first(pol["version"]) != "STSv1" || age <= 0 || (mode != "testing" && mode != "enforce" && mode != "none"):
		it.State = Error
		it.Detail = "O arquivo de política está incompleto (precisa de version: STSv1, mode, mx e max_age)."
		it.Fix = "Use: version: STSv1, mode: testing, mx: " + in.Host + ", max_age: 86400."
	case !mxOK:
		it.State = Error
		it.Detail = fmt.Sprintf("A política lista os servidores %s, mas o seu é %s.", strings.Join(pol["mx"], ", "), in.Host)
		it.Fix = "Acrescente uma linha mx: " + in.Host + " à política."
	case mode == "testing":
		it.State = OK
		it.Detail = "MTA-STS publicado em modo de teste. Depois de algumas semanas sem relatórios de falha, passe para enforce."
	default:
		it.State = OK
		it.Detail = "MTA-STS publicado com mode: " + mode + "."
	}
	return it
}

func first(s []string) string {
	if len(s) == 0 {
		return ""
	}
	return s[0]
}

// mxPatternMatches implements the MTA-STS mx matching: exact, or "*.example.com" for one extra label.
func mxPatternMatches(pat, host string) bool {
	pat, host = lower(pat), lower(host)
	if rest, ok := strings.CutPrefix(pat, "*."); ok {
		h, ok := strings.CutSuffix(host, "."+rest)
		return ok && h != "" && !strings.Contains(h, ".")
	}
	return pat == host
}

func checkTLSRPT(ctx context.Context, in *Input) Item {
	it := Item{ID: "tls-rpt", Title: "TLS-RPT: relatórios de falha de criptografia", Optional: true}
	recs, err := txt(ctx, in.Resolver, "_smtp._tls."+in.Domain)
	if err != nil {
		it.State, it.Detail = Skip, "Não foi possível consultar o DNS agora: "+err.Error()
		return it
	}
	for _, r := range recs {
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(r)), "v=tlsrptv1") && strings.Contains(strings.ToLower(r), "rua=") {
			it.State = OK
			it.Detail = "TLS-RPT publicado."
			return it
		}
	}
	it.State = Warn
	it.Detail = "TLS-RPT não está configurado. É opcional; serve para receber avisos quando alguém não consegue falar com você de forma segura."
	it.Fix = fmt.Sprintf("Crie um TXT em _smtp._tls.%s com: v=TLSRPTv1; rua=mailto:tlsrpt@%s", in.Domain, in.Domain)
	return it
}

func checkAutoconfig(ctx context.Context, in *Input) Item {
	it := Item{ID: "srv", Title: "Configuração automática nos aplicativos de e-mail (SRV)", Optional: true}
	found := 0
	for _, s := range []string{"imaps", "submissions"} {
		if _, srv, err := in.Resolver.LookupSRV(ctx, s, "tcp", in.Domain); err == nil && len(srv) > 0 {
			found++
		}
	}
	if found == 2 {
		it.State = OK
		it.Detail = "Os registros SRV existem: aplicativos que os leem já descobrem as portas sozinhos."
		return it
	}
	it.State = Warn
	it.Detail = "Faltam registros SRV (_imaps e _submissions). É só uma facilidade: quem configura a conta precisa informar servidor e portas à mão."
	it.Fix = fmt.Sprintf("Crie _imaps._tcp.%[1]s SRV 0 1 993 %[2]s. e _submissions._tcp.%[1]s SRV 0 1 465 %[2]s.", in.Domain, in.Host)
	return it
}
