package mailcheck

import (
	"context"
	"fmt"
	"strings"
	"sync"
)

// Check runs every diagnosis and returns the checklist. It never fails as a whole: a check that
// could not run says so in its own item. The checks run in parallel (each has its own timeouts).
func Check(ctx context.Context, in Input) Report {
	in.defaults()
	in.Domain, in.Host = lower(in.Domain), lower(in.Host)
	rep := Report{Domain: in.Domain, Host: in.Host, At: in.Now()}

	var (
		wg       sync.WaitGroup
		items    [17]Item // fixed order of the checklist; each goroutine fills its own slots
		ptrNames []string
		outbound probeSet
	)
	run := func(f func()) {
		wg.Add(1)
		go func() { defer wg.Done(); f() }()
	}
	run(func() { items[0] = checkAddress(ctx, &in) })
	run(func() { items[1] = checkMX(ctx, &in) })
	run(func() { items[2], ptrNames = checkPTR(ctx, &in) })
	run(func() { items[3], items[4] = checkSMTP25(ctx, &in) })
	run(func() { items[5] = checkImplicitTLS(ctx, &in, 465, "tls465", "envio de e-mail") })
	run(func() { items[6] = checkImplicitTLS(ctx, &in, 993, "tls993", "leitura de e-mail") })
	run(func() { items[7] = checkSPF(ctx, &in) })
	run(func() { items[8] = checkSPFHelo(ctx, &in) })
	run(func() { items[9] = checkDKIM(ctx, &in) })
	run(func() { items[10] = checkDMARC(ctx, &in) })
	run(func() { items[11] = checkMTASTS(ctx, &in) })
	run(func() { items[12] = checkTLSRPT(ctx, &in) })
	run(func() { items[13] = checkAutoconfig(ctx, &in) })
	run(func() { outbound = probeAll(ctx, &in) })
	run(func() {
		if in.OpenRelay {
			items[15] = checkOpenRelay(ctx, &in)
			return
		}
		items[15] = Item{ID: "open-relay", Title: "Servidor fechado para estranhos (relay aberto)", State: Skip,
			Detail: "O teste de relay aberto não foi pedido.", Optional: true}
	})
	wg.Wait()

	// The provider is guessed from the reverse DNS first (it is what the provider sets), then the host name.
	names := append(append([]string{}, ptrNames...), in.Host)
	rep.Provider = DetectProvider(names...).withTexts(in.IPv4, in.IPv6, in.Host)
	if ptr := &items[2]; ptr.State == Error && rep.Provider != nil {
		ptr.Fix += " " + rep.Provider.PTRHow
		ptr.Link = rep.Provider.PTRLink
	}
	items[14] = outbound.item(rep.Provider)
	items[16] = checkBlacklist(&in)
	rep.Items = items[:]

	for _, it := range rep.Items {
		switch it.State {
		case OK:
			rep.Summary.OK++
		case Warn:
			rep.Summary.Warn++
		case Error:
			rep.Summary.Error++
		default:
			rep.Summary.Skip++
		}
	}
	rep.Summary.Ready = rep.Summary.Error == 0
	return rep
}

// probeSet is the outcome of the three outbound probes.
type probeSet struct {
	res  map[string]ProbeResult
	errs []string
}

func probeAll(ctx context.Context, in *Input) probeSet {
	ps := probeSet{res: map[string]ProbeResult{}}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, t := range ProbeTargets() {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r, err := in.Outbound(ctx, t)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				ps.errs = append(ps.errs, err.Error())
				return
			}
			ps.res[t] = r
		}()
	}
	wg.Wait()
	return ps
}

// item turns the probes into the checklist line about the outbound port 25.
func (ps probeSet) item(p *Provider) Item {
	it := Item{ID: "outbound25", Title: "Porta 25 de saída (para enviar e-mail)"}
	g, o, c := ps.res[TargetGmail], ps.res[TargetOutlook], ps.res[TargetControl]
	relayFix := "Peça a liberação ao provedor ou envie por um relay (smarthost) pela porta 587; o painel mostra como configurar. A recepção de e-mail continua funcionando normalmente."
	if p != nil && p.Port25How != "" {
		relayFix = p.Port25How + " " + relayFix
		it.Link = p.Port25Link
	}
	switch {
	case len(ps.res) < len(ProbeTargets()):
		it.State = Skip
		it.Detail = "Não foi possível medir a porta 25 de saída: " + strings.Join(ps.errs, "; ")
		it.Fix = "Se o servidor da app é remoto, atualize o agente dele e tente de novo."
	case g.State == ProbeOpen || o.State == ProbeOpen:
		it.State = OK
		it.Detail = "O servidor consegue abrir conexão na porta 25 de destinos do Gmail/Outlook (saudação: " + firstNonEmpty(g.Banner, o.Banner) + ")."
	case c.State != ProbeOpen:
		it.State = Warn
		it.Detail = "Não deu para concluir: a porta 25 e a 587 de teste falharam, então o servidor pode estar sem acesso à internet de saída ou com DNS quebrado."
		it.Fix = "Confira a conexão do servidor e tente de novo."
	case g.State == ProbeBlocked && o.State == ProbeBlocked:
		it.State = Error
		it.Detail = "A porta 25 de saída está bloqueada: a conexão na 587 funciona, mas na 25 não. O servidor recebe e-mail, mas não consegue entregar para o Gmail, o Outlook e outros."
		it.Fix = relayFix
	default:
		it.State = Warn
		it.Detail = "Resultado inconclusivo na porta 25 de saída: " + firstNonEmpty(g.Detail, o.Detail) + "."
		it.Fix = "Tente conferir de novo. " + relayFix
	}
	return it
}

func firstNonEmpty(ss ...string) string {
	for _, s := range ss {
		if s != "" {
			return s
		}
	}
	return ""
}

// checkBlacklist is deliberately never run: the answers of the big lists depend on who asks.
func checkBlacklist(in *Input) Item {
	return Item{
		ID:    "blacklist",
		State: Skip,
		Title: "IP em lista de bloqueio (blacklist)",
		Detail: "Este teste não é feito pelo painel de propósito: a Spamhaus e outras listas não respondem a consultas vindas de DNS público (8.8.8.8, 1.1.1.1) e devolvem um \"limpo\" falso. " +
			"Só vale consultar com um resolvedor próprio ou pelo serviço oficial da lista.",
		Fix:      fmt.Sprintf("Confira você mesmo o IP %s em https://check.spamhaus.org/ e em https://mxtoolbox.com/blacklists.aspx. Se estiver listado, peça a remoção na página da própria lista.", in.IPv4),
		Link:     "https://check.spamhaus.org/",
		Optional: true,
	}
}
