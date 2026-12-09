package cli

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"
)

func init() {
	handlers["lb list"], handlers["lb show"] = cmdLBList, cmdLBShow
	handlers["lb add"], handlers["lb remove"] = cmdLBAdd, cmdLBRemove
}

// LBMemberInfo mirrors deploy.LBMemberStatus on the wire.
type LBMemberInfo struct {
	App       string    `json:"app"`
	Node      string    `json:"node"`
	PublicIP  string    `json:"public_ip,omitempty"`
	Leader    bool      `json:"leader"`
	Position  int       `json:"position"`
	Healthy   bool      `json:"healthy"`
	InDNS     bool      `json:"in_dns"`
	Fails     int       `json:"consecutive_failures"`
	LastError string    `json:"last_error,omitempty"`
	LastCheck time.Time `json:"last_check,omitempty"`
}

// LBGroupInfo mirrors deploy.LBGroupStatus on the wire.
type LBGroupInfo struct {
	Domain        string         `json:"domain"`
	Leader        string         `json:"leader"`
	CreatedAt     time.Time      `json:"created_at"`
	Members       []LBMemberInfo `json:"members"`
	DNSConfigured bool           `json:"dns_configured"`
	DNSRecords    []string       `json:"dns_records,omitempty"`
	DNSError      string         `json:"dns_error,omitempty"`
}

func lbHint(err error) error {
	if ce, ok := err.(*cliErr); ok && strings.HasPrefix(ce.msg, "não encontrado") {
		ce.msg = "nenhum balanceamento encontrado para esse domínio"
		ce.extra = []string{"DICA: veja os balanceamentos ativos com: brpanel lb list"}
	}
	return err
}

func cmdLBList(x *call) error {
	var groups []LBGroupInfo
	if err := x.c.getJSON("/api/lb", &groups); err != nil {
		return err
	}
	if groups == nil {
		groups = []LBGroupInfo{}
	}
	if x.json {
		writeJSON(x.out, groups)
		return nil
	}
	if len(groups) == 0 {
		fmt.Fprintln(x.out, "Nenhum balanceamento DNS configurado. Adicione um clone com: brpanel lb add DOMINIO APP")
		return nil
	}
	rows := [][]string{{"DOMÍNIO", "LÍDER", "MEMBROS", "SAUDÁVEIS", "REGISTROS A (DNS)"}}
	for _, g := range groups {
		healthy := 0
		for _, m := range g.Members {
			if m.Healthy {
				healthy++
			}
		}
		dns := "manual"
		if g.DNSError != "" {
			dns = "erro: " + g.DNSError
		} else if g.DNSConfigured {
			dns = dash(strings.Join(g.DNSRecords, ", "))
		}
		rows = append(rows, []string{
			g.Domain,
			dash(g.Leader),
			strconv.Itoa(len(g.Members)),
			fmt.Sprintf("%d/%d", healthy, len(g.Members)),
			dns,
		})
	}
	table(x.out, rows)
	return nil
}

func cmdLBShow(x *call) error {
	var g LBGroupInfo
	if err := x.c.getJSON("/api/lb/"+url.PathEscape(x.pos[0]), &g); err != nil {
		return lbHint(err)
	}
	if x.json {
		writeJSON(x.out, g)
		return nil
	}
	dnsText := "manual (sem integração de DNS configurada)"
	if g.DNSError != "" {
		dnsText = "erro ao consultar: " + g.DNSError
	} else if g.DNSConfigured {
		dnsText = dash(strings.Join(g.DNSRecords, ", "))
	}
	table(x.out, [][]string{
		{"domínio:", g.Domain},
		{"líder:", dash(g.Leader)},
		{"DNS (registros A):", dnsText},
	})
	if len(g.Members) == 0 {
		return nil
	}
	fmt.Fprintln(x.out)
	rows := [][]string{{"APP", "PAPEL", "SERVIDOR", "IP PÚBLICO", "SAÚDE", "NO DNS", "FALHAS", "ÚLTIMO ERRO"}}
	for _, m := range g.Members {
		role := "clone"
		if m.Leader {
			role = "líder"
		}
		health := "ok"
		if !m.Healthy {
			health = "falha"
		}
		inDNS := "não"
		if m.InDNS {
			inDNS = "sim"
		}
		rows = append(rows, []string{
			m.App,
			role,
			dash(m.Node),
			dash(m.PublicIP),
			health,
			inDNS,
			strconv.Itoa(m.Fails),
			dash(m.LastError),
		})
	}
	table(x.out, rows)
	return nil
}

func cmdLBAdd(x *call) error {
	c := *x.c
	hc := *x.c.hc
	hc.Timeout = 11 * time.Minute
	c.hc = &hc

	form := url.Values{"app": {x.pos[1]}}
	msg, _, err := c.act("POST", "/lb/"+url.PathEscape(x.pos[0])+"/add", form)
	if err != nil {
		return err
	}
	x.ok(dflt(msg, fmt.Sprintf("%s adicionado ao balanceamento de %s.", x.pos[1], x.pos[0])))
	return nil
}

func cmdLBRemove(x *call) error {
	c := *x.c
	hc := *x.c.hc
	hc.Timeout = 3 * time.Minute
	c.hc = &hc

	form := url.Values{"app": {x.pos[1]}}
	msg, _, err := c.act("POST", "/lb/"+url.PathEscape(x.pos[0])+"/remove", form)
	if err != nil {
		return err
	}
	x.ok(dflt(msg, fmt.Sprintf("%s removido do balanceamento de %s.", x.pos[1], x.pos[0])))
	return nil
}
