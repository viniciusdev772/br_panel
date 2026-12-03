package cli

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"time"
)

func init() {
	handlers["servers invite-revoke"] = cmdServersInviteRevoke
	handlers["servers list"], handlers["servers invite"], handlers["servers remove"] = cmdServersList, cmdServersInvite, cmdServersRemove
}

func cmdServersList(x *call) error {
	var in ServersInfo
	if err := x.c.getJSON("/api/v1/servers", &in); err != nil {
		return err
	}
	if in.Servers == nil {
		in.Servers = []ServerInfo{}
	}
	if in.Pending == nil {
		in.Pending = []string{}
	}
	if x.json {
		writeJSON(x.out, in)
		return nil
	}
	rows := [][]string{{"NOME", "ESTADO", "IP", "PROCESSADOR", "MEMORIA", "DISCO"}}
	for _, s := range in.Servers {
		state := "sem contato"
		if s.Online {
			state = "ligado"
		}
		cpu, mem, disk := "-", "-", "-"
		if h := s.Host; h != nil && s.Online {
			cpu = fmt.Sprintf("%d CPUs, carga %.2f", h.CPUs, h.Load[0])
			if h.MemTotal > 0 {
				mem = humanBytes(h.MemUsed) + " de " + humanBytes(h.MemTotal)
			}
			if h.DiskTotal > 0 {
				disk = humanBytes(h.DiskUsed) + " de " + humanBytes(h.DiskTotal)
			}
		}
		name := s.Name
		if s.Local {
			name += " (este)"
		}
		rows = append(rows, []string{name, state, dash(s.PublicIP), cpu, mem, disk})
	}
	table(x.out, rows)
	if len(in.Pending) > 0 {
		fmt.Fprintf(x.out, "\nConvites pendentes (ainda não usados): %s\n", strings.Join(in.Pending, ", "))
	}
	if len(in.Servers) == 1 && len(in.Pending) == 0 {
		fmt.Fprintln(x.out, "\nSó este servidor. Para ligar outro: brpanel servers invite NOME")
	}
	return nil
}

func cmdServersInvite(x *call) error {
	r, err := x.c.do("POST", "/servers/invite", url.Values{"name": {x.pos[0]}})
	if err != nil {
		return err
	}
	var out ServerInvite
	if err := check(r); err != nil {
		return err
	}
	if json.Unmarshal(r.body, &out) != nil || !out.OK || out.Command == "" {
		return fail("o painel não devolveu o convite")
	}
	exp := out.Expires
	if t, perr := time.Parse(time.RFC3339, out.Expires); perr == nil {
		exp = t.Local().Format("02/01/2006 15:04")
	}
	if x.json {
		writeJSON(x.out, out)
		return nil
	}
	fmt.Fprintf(x.out, "OK: convite para o servidor %q criado. Vale uma vez e até %s.\n", out.Name, exp)
	fmt.Fprintln(x.out, "DICA: entre na VPS nova como root e cole este comando (o convite é um segredo; não o compartilhe):")
	fmt.Fprintln(x.out, out.Command)
	fmt.Fprintln(x.out, "DICA: depois confira se ele ligou com: brpanel servers list")
	return nil
}

func cmdServersInviteRevoke(x *call) error {
	msg, _, err := x.c.act("POST", "/servers/invites/"+url.PathEscape(x.pos[0])+"/revoke", nil)
	if err != nil {
		if ce, ok := err.(*cliErr); ok && strings.Contains(ce.msg, "convite pendente") {
			ce.extra = append(ce.extra, "DICA: veja os convites pendentes com: brpanel servers list")
		}
		return err
	}
	x.ok(dflt(msg, "Convite revogado."))
	return nil
}

func cmdServersRemove(x *call) error {
	msg, _, err := x.c.act("POST", "/servers/"+url.PathEscape(x.pos[0])+"/delete", nil)
	if err != nil {
		if ce, ok := err.(*cliErr); ok && strings.Contains(ce.msg, "não encontrado") {
			ce.extra = append(ce.extra, "DICA: veja os nomes com: brpanel servers list")
		}
		return err
	}
	x.ok(dflt(msg, "Servidor removido."))
	return nil
}
