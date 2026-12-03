package cli

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

func init() {
	handlers["dbs pool-on"], handlers["dbs pool-off"], handlers["dbs pool-status"] = cmdPoolOn, cmdPoolOff, cmdPoolStatus
	handlers["dbs pitr-on"], handlers["dbs pitr-off"] = cmdPITROn, cmdPITROff
	handlers["dbs pitr-window"], handlers["dbs pitr-restore"] = cmdPITRWindow, cmdPITRRestore
}

// PoolStatusInfo is the JSON of /api/v1/databases/{name}/pool.
type PoolStatusInfo struct {
	Possible bool   `json:"possible"`
	Reason   string `json:"reason"`
	Enabled  bool   `json:"enabled"`
	Status   string `json:"status"`
	Error    string `json:"error"`
	State    string `json:"state"`
	Port     int    `json:"port"`
	Host     string `json:"host"`
	Alias    string `json:"container_host"`
	Mode     string `json:"mode"`
}

// PITRStatusInfo is the JSON of /api/v1/databases/{name}/pitr.
type PITRStatusInfo struct {
	Possible      bool   `json:"possible"`
	Reason        string `json:"reason"`
	Enabled       bool   `json:"enabled"`
	Status        string `json:"status"`
	Error         string `json:"error"`
	Destination   string `json:"destination"`
	RetentionFull int    `json:"retention_full"`
	From          string `json:"from"`
	To            string `json:"to"`
	LastFull      string `json:"last_full"`
	LastDiff      string `json:"last_diff"`
	InfoError     string `json:"info_error"`
	Backups       []struct {
		Label string `json:"label"`
		Type  string `json:"type"`
		Stop  string `json:"stop"`
		Size  int64  `json:"size"`
	} `json:"backups"`
}

func dbRoute(x *call, tail string) string { return "/databases/" + url.PathEscape(x.pos[0]) + tail }

func cmdPoolOn(x *call) error {
	msg, _, err := x.c.act("POST", dbRoute(x, "/pool"), url.Values{"enabled": {"on"}})
	if err != nil {
		return err
	}
	x.ok(dflt(msg, "pooler sendo ligado; confira com: brpanel dbs pool-status "+x.pos[0]))
	return nil
}

func cmdPoolOff(x *call) error {
	msg, _, err := x.c.act("POST", dbRoute(x, "/pool"), url.Values{"enabled": {"off"}})
	if err != nil {
		return err
	}
	x.ok(dflt(msg, "pooler desligado."))
	return nil
}

func cmdPoolStatus(x *call) error {
	var p PoolStatusInfo
	if err := x.c.getJSON("/api/v1/databases/"+url.PathEscape(x.pos[0])+"/pool", &p); err != nil {
		return err
	}
	if x.json {
		writeJSON(x.out, p)
		return nil
	}
	switch {
	case !p.Possible:
		fmt.Fprintln(x.out, p.Reason)
	case !p.Enabled:
		fmt.Fprintf(x.out, "Pooler desligado. Ligue com: brpanel dbs pool-on %s\n", x.pos[0])
	default:
		rows := [][]string{{"estado:", dash(p.State)}, {"status:", dash(p.Status)}, {"modo:", p.Mode}, {"endereço:", fmt.Sprintf("%s:%d", dash(p.Host), p.Port)}}
		if p.Alias != "" {
			rows = append(rows, []string{"em contêiner:", p.Alias + ":6432"})
		}
		if p.Error != "" {
			rows = append(rows, []string{"erro:", p.Error})
		}
		table(x.out, rows)
		fmt.Fprintf(x.out, "Nas apps: ${{%s.POOL_URL}}\n", x.pos[0])
	}
	return nil
}

func cmdPITROn(x *call) error {
	form := url.Values{"enabled": {"on"}}
	if x.set("destino") {
		form.Set("destination", x.s("destino"))
	}
	if x.set("keep") {
		n, _, err := x.num("keep")
		if err != nil {
			return err
		}
		form.Set("retention", strconv.Itoa(n))
	}
	msg, _, err := x.c.act("POST", dbRoute(x, "/pitr"), form)
	if err != nil {
		return err
	}
	x.ok(dflt(msg, "histórico sendo ligado; acompanhe com: brpanel dbs pitr-window "+x.pos[0]))
	return nil
}

func cmdPITROff(x *call) error {
	msg, _, err := x.c.act("POST", dbRoute(x, "/pitr"), url.Values{"enabled": {"off"}})
	if err != nil {
		return err
	}
	x.ok(dflt(msg, "histórico desligado."))
	return nil
}

func cmdPITRWindow(x *call) error {
	var p PITRStatusInfo
	if err := x.c.getJSON("/api/v1/databases/"+url.PathEscape(x.pos[0])+"/pitr", &p); err != nil {
		return err
	}
	if x.json {
		writeJSON(x.out, p)
		return nil
	}
	switch {
	case !p.Possible:
		fmt.Fprintln(x.out, p.Reason)
		return nil
	case p.Status == "":
		fmt.Fprintf(x.out, "Histórico desligado. Ligue com: brpanel dbs pitr-on %s --destino NOME-DO-DESTINO\n", x.pos[0])
		return nil
	}
	rows := [][]string{{"status:", dash(p.Status)}, {"destino S3:", dash(p.Destination)}, {"backups completos guardados:", strconv.Itoa(p.RetentionFull)}}
	if p.From != "" {
		rows = append(rows, []string{"dá para voltar de:", p.From}, []string{"até:", p.To})
	}
	if p.Error != "" {
		rows = append(rows, []string{"erro:", p.Error})
	}
	if p.InfoError != "" {
		rows = append(rows, []string{"não foi possível ler o histórico:", p.InfoError})
	}
	table(x.out, rows)
	if len(p.Backups) > 0 {
		list := [][]string{{"BACKUP", "TIPO", "TERMINOU", "TAMANHO"}}
		for _, b := range p.Backups {
			list = append(list, []string{b.Label, b.Type, b.Stop, humanBytes(b.Size)})
		}
		table(x.out, list)
	}
	return nil
}

func cmdPITRRestore(x *call) error {
	if !x.set("target") || strings.TrimSpace(x.s("target")) == "" {
		return usageErr(x.cmd, "faltou --target com a data e hora e o fuso, ex.: 2026-12-03T14:30:00-03:00")
	}
	form := url.Values{"target": {x.s("target")}, "mode": {"new"}}
	if x.on("replace") {
		if !x.on("yes") {
			return &cliErr{msg: "--replace troca os dados do próprio banco pelos de outra data e hora", code: 2,
				extra: []string{"DICA: sem --replace o painel cria um banco novo e não toca no original", "DICA: se tem certeza, repita o mesmo comando com --yes no final"}}
		}
		form.Set("mode", "replace")
		form.Set("confirm", "on")
	}
	if x.set("new-name") {
		form.Set("new_name", x.s("new-name"))
	}
	msg, _, err := x.c.act("POST", dbRoute(x, "/pitr/restore"), form)
	if err != nil {
		return err
	}
	x.ok(dflt(msg, "recuperação iniciada em segundo plano."))
	return nil
}
