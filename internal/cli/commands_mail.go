package cli

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
)

func init() {
	handlers["mail status"], handlers["mail provision"], handlers["mail accounts"] = cmdMailStatus, cmdMailProvision, cmdMailAccounts
	handlers["mail account-add"], handlers["mail account-remove"] = cmdMailAccountAdd, cmdMailAccountRemove
	handlers["mail dns"], handlers["mail extras"] = cmdMailDNS, cmdMailExtras
}

// What the panel answers about a mail server app (only the fields the CLI prints).
type mailInfo struct {
	App       string `json:"app"`
	Hostname  string `json:"hostname"`
	Domain    string `json:"domain"`
	Status    string `json:"status"`
	Message   string `json:"message"`
	CertReady bool   `json:"cert_ready"`
	Records   []struct {
		Type     string   `json:"type"`
		Name     string   `json:"name"`
		Value    string   `json:"value"`
		Priority int      `json:"priority"`
		Chunks   []string `json:"chunks"`
	} `json:"records"`
	PTR *struct {
		IP   string `json:"ip"`
		Name string `json:"name"`
	} `json:"ptr"`
	Mailboxes []struct {
		Name      string `json:"name"`
		Email     string `json:"email"`
		Protected bool   `json:"protected"`
	} `json:"mailboxes"`
	Cloudflare bool `json:"cloudflare"`
}

type mailReport struct {
	Summary struct {
		OK, Warn, Error, Skip int
		Ready                 bool
	} `json:"summary"`
	Items []struct {
		ID       string `json:"id"`
		State    string `json:"state"`
		Title    string `json:"title"`
		Detail   string `json:"detail"`
		Fix      string `json:"fix"`
		Optional bool   `json:"optional"`
		Link     string `json:"link"`
	} `json:"items"`
	Error string `json:"error"`
}

func mailPath(app, rest string) string { return "/api/v1/apps/" + url.PathEscape(app) + "/mail" + rest }

func mailGet(x *call, app string) (mailInfo, error) {
	var v mailInfo
	if err := x.c.getJSON(mailPath(app, ""), &v); err != nil {
		return v, fail(fmt.Sprintf("a app %q não é um servidor de e-mail do painel", app), "DICA: instale o modelo com: brpanel templates install stalwart --domain mail.SEU-DOMINIO --field PUBLISH_CONFIRM=true")
	}
	return v, nil
}

func cmdMailStatus(x *call) error {
	app := x.pos[0]
	info, err := mailGet(x, app)
	if err != nil {
		return err
	}
	var rep mailReport
	if !x.on("records") {
		q := ""
		if x.on("force") {
			q = "?force=1"
		}
		b, err := x.c.get(mailPath(app, "/check"+q))
		if err != nil {
			return err
		}
		_ = json.Unmarshal(b, &rep)
	}
	if x.json {
		writeJSON(x.out, map[string]any{"server": info, "check": rep})
		return nil
	}
	fmt.Fprintf(x.out, "Servidor: %s   Domínio dos endereços: %s   Estado: %s\n", info.Hostname, info.Domain, info.Status)
	if info.Message != "" {
		fmt.Fprintln(x.out, info.Message)
	}
	if info.Status == "not_provisioned" {
		fmt.Fprintf(x.out, "DICA: configure o servidor com: brpanel mail provision %s\n", app)
	}
	if len(info.Records) > 0 {
		fmt.Fprintln(x.out, "\nRegistros de DNS para criar:")
		rows := [][]string{{"TIPO", "NOME", "VALOR"}}
		for _, r := range info.Records {
			v := r.Value
			if r.Type == "MX" {
				v = fmt.Sprintf("%d %s", r.Priority, v)
			}
			if len(v) > 90 {
				v = v[:87] + "..."
			}
			rows = append(rows, []string{r.Type, r.Name, v})
		}
		table(x.out, rows)
	}
	if info.PTR != nil {
		fmt.Fprintf(x.out, "PTR (só o provedor do servidor cria): %s -> %s\n", info.PTR.IP, info.PTR.Name)
	}
	if x.on("records") {
		return nil
	}
	fmt.Fprintln(x.out, "\nConferência:")
	for _, it := range rep.Items {
		mark := map[string]string{"ok": "OK   ", "warn": "AVISO", "error": "ERRO ", "skip": "-    "}[it.State]
		opt := ""
		if it.Optional {
			opt = " (recomendado)"
		}
		fmt.Fprintf(x.out, "%s %s%s\n       %s\n", mark, it.Title, opt, it.Detail)
		if it.Fix != "" && it.State != "ok" {
			fmt.Fprintf(x.out, "       DICA: %s\n", it.Fix)
		}
	}
	switch {
	case len(rep.Items) == 0:
	case rep.Summary.Ready:
		fmt.Fprintf(x.out, "\nPronto para enviar e receber (%d ok, %d avisos). Falta só o teste final: mande um e-mail para o mail-tester.com.\n", rep.Summary.OK, rep.Summary.Warn)
	default:
		fmt.Fprintf(x.out, "\nAinda falta resolver %d item(ns) com ERRO acima.\n", rep.Summary.Error)
	}
	return nil
}

type mailStep struct{ Name, State, Detail string }

func cmdMailProvision(x *call) error {
	r, err := x.c.do("POST", "/apps/"+url.PathEscape(x.pos[0])+"/mail/provision", url.Values{})
	if err != nil {
		return err
	}
	if err := check(r); err != nil {
		return err
	}
	var out struct {
		OK            bool
		Message       string
		Error         string
		Token         string
		Steps         []mailStep
		RestartNeeded bool `json:"restart_needed"`
	}
	if json.Unmarshal(r.body, &out) != nil {
		return fail("resposta inesperada do painel")
	}
	if out.Error != "" && len(out.Steps) == 0 {
		return fail(out.Error)
	}
	if x.json {
		writeJSON(x.out, out)
		return nil
	}
	for _, s := range out.Steps {
		fmt.Fprintf(x.out, "%-9s %s %s\n", s.State, s.Name, s.Detail)
	}
	if out.Token != "" {
		fmt.Fprintf(x.out, "Senha de postmaster@ (não aparece de novo): %s\n", out.Token)
	}
	if out.RestartNeeded {
		fmt.Fprintf(x.out, "DICA: reinicie a app para valer: brpanel apps restart %s\n", x.pos[0])
	}
	if !out.OK {
		return fail(dflt(out.Error, "alguma etapa falhou"))
	}
	x.ok(dflt(out.Message, "servidor de e-mail configurado.") + " Confira o que falta com: brpanel mail status " + x.pos[0])
	return nil
}

func cmdMailAccounts(x *call) error {
	info, err := mailGet(x, x.pos[0])
	if err != nil {
		return err
	}
	if x.json {
		writeJSON(x.out, info.Mailboxes)
		return nil
	}
	if len(info.Mailboxes) == 0 {
		fmt.Fprintf(x.out, "Nenhuma caixa. Crie com: brpanel mail account-add %s ana\n", x.pos[0])
		return nil
	}
	rows := [][]string{{"CAIXA", "ENDEREÇO", "OBSERVAÇÃO"}}
	for _, m := range info.Mailboxes {
		note := ""
		if m.Protected {
			note = "protegida (não se apaga)"
		}
		rows = append(rows, []string{m.Name, m.Email, note})
	}
	table(x.out, rows)
	return nil
}

func cmdMailAccountAdd(x *call) error {
	form := url.Values{"name": {x.pos[1]}}
	if x.on("password-stdin") {
		line, _ := bufio.NewReader(x.in).ReadString('\n')
		pw := strings.TrimRight(line, "\r\n")
		if pw == "" {
			return usageErr(x.cmd, "a entrada padrão veio vazia: envie a senha, por exemplo com printf '%s' 'senha' | brpanel ...")
		}
		form.Set("password", pw)
	}
	r, err := x.c.do("POST", "/apps/"+url.PathEscape(x.pos[0])+"/mail/accounts", form)
	if err != nil {
		return err
	}
	if r.status == 409 {
		return fail(fmt.Sprintf("a caixa %q já existe", x.pos[1]), "DICA: veja as caixas com: brpanel mail accounts "+x.pos[0])
	}
	if err := check(r); err != nil {
		return err
	}
	var out struct{ Error, Flash, Token string }
	if json.Unmarshal(r.body, &out) != nil {
		return fail("resposta inesperada do painel")
	}
	if out.Error != "" {
		return fail(out.Error)
	}
	if x.json {
		writeJSON(x.out, map[string]any{"ok": true, "name": x.pos[1], "password": out.Token, "message": out.Flash})
		return nil
	}
	fmt.Fprintf(x.out, "OK: caixa %q criada. %s\n", x.pos[1], out.Flash)
	fmt.Fprintf(x.out, "Senha (não aparece de novo): %s\n", out.Token)
	return nil
}

func cmdMailAccountRemove(x *call) error {
	msg, _, err := x.c.act("POST", "/apps/"+url.PathEscape(x.pos[0])+"/mail/accounts/"+url.PathEscape(x.pos[1])+"/delete", nil)
	if err != nil {
		return err
	}
	x.ok(dflt(msg, "caixa apagada."))
	return nil
}

func cmdMailDNS(x *call) error {
	r, err := x.c.do("POST", "/apps/"+url.PathEscape(x.pos[0])+"/mail/dns", url.Values{})
	if err != nil {
		return err
	}
	if err := check(r); err != nil {
		return err
	}
	var out struct {
		OK      bool
		Message string
		Error   string
		Items   []struct{ Type, Name, State, Detail string }
	}
	if json.Unmarshal(r.body, &out) != nil {
		return fail("resposta inesperada do painel")
	}
	if out.Error != "" && len(out.Items) == 0 {
		return fail(out.Error, "DICA: sem Cloudflare, copie os registros de: brpanel mail status "+x.pos[0]+" --records")
	}
	if x.json {
		writeJSON(x.out, out)
		return nil
	}
	label := map[string]string{"created": "criado", "updated": "atualizado", "ok": "já estava certo", "refused": "RECUSADO"}
	for _, it := range out.Items {
		fmt.Fprintf(x.out, "%-16s %-6s %s %s\n", label[it.State], it.Type, it.Name, it.Detail)
	}
	if out.Error != "" || !out.OK {
		return fail(dflt(out.Error, out.Message), "DICA: o que foi recusado precisa ser criado à mão no DNS do domínio")
	}
	x.ok(out.Message + " Confira de novo com: brpanel mail status " + x.pos[0] + " --force")
	return nil
}

func cmdMailExtras(x *call) error {
	form := url.Values{}
	if x.on("autoconfig") {
		form.Set("autoconfig", "on")
	}
	r, err := x.c.do("POST", "/apps/"+url.PathEscape(x.pos[0])+"/mail/extras", form)
	if err != nil {
		return err
	}
	if err := check(r); err != nil {
		return err
	}
	var out struct{ Message, Error string }
	if json.Unmarshal(r.body, &out) != nil {
		return fail("resposta inesperada do painel")
	}
	if out.Error != "" {
		return fail(out.Error)
	}
	x.ok(out.Message)
	return nil
}
