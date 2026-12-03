package cli

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
)

func init() {
	handlers["dbs clone"], handlers["dbs users"], handlers["dbs user-add"] = cmdDBClone, cmdDBUsers, cmdDBUserAdd
	handlers["dbs user-delete"], handlers["dbs user-password"], handlers["dbs access"] = cmdDBUserDelete, cmdDBUserPassword, cmdDBAccess
}

func cmdDBClone(x *call) error {
	if !x.set("name") {
		return usageErr(x.cmd, "faltou --name (o nome do banco novo)")
	}
	form := url.Values{"new_name": {x.s("name")}}
	if x.set("backup") {
		form.Set("backup", x.s("backup"))
	}
	_, _, err := x.c.act("POST", "/databases/"+url.PathEscape(x.pos[0])+"/clone", form)
	if err != nil {
		return err
	}
	x.ok(fmt.Sprintf("clone de %q iniciado como %q; a criação e a restauração rodam em segundo plano. Acompanhe com: brpanel dbs show %s", x.pos[0], x.s("name"), x.s("name")))
	return nil
}

func cmdDBUsers(x *call) error {
	var out struct {
		Supported bool `json:"supported"`
		Users     []struct {
			Name        string   `json:"name"`
			AccessLabel string   `json:"access_label"`
			Database    string   `json:"database"`
			Refs        []string `json:"refs"`
		} `json:"users"`
	}
	if err := x.c.getJSON("/api/v1/databases/"+url.PathEscape(x.pos[0])+"/users", &out); err != nil {
		return err
	}
	if x.json {
		writeJSON(x.out, out)
		return nil
	}
	if !out.Supported {
		return fail("este banco não tem usuários extras", "DICA: eles existem só em PostgreSQL e MySQL/MariaDB")
	}
	if len(out.Users) == 0 {
		fmt.Fprintf(x.out, "Nenhum usuário extra. Crie com: brpanel dbs user-add %s --user leitor --access leitura\n", x.pos[0])
		return nil
	}
	rows := [][]string{{"USUÁRIO", "PERMISSÃO", "BANCO", "REFERÊNCIA"}}
	for _, u := range out.Users {
		rows = append(rows, []string{u.Name, u.AccessLabel, u.Database, strings.Join(u.Refs[:min(1, len(u.Refs))], " ")})
	}
	table(x.out, rows)
	return nil
}

func cmdDBUserAdd(x *call) error {
	if !x.set("user") || !x.set("access") {
		return usageErr(x.cmd, "faltou --user e/ou --access (leitura ou escrita)")
	}
	form := url.Values{"user": {x.s("user")}, "access": {x.s("access")}}
	if x.set("database") {
		form.Set("database", x.s("database"))
	}
	return userSecretReply(x, "/databases/"+url.PathEscape(x.pos[0])+"/users", form, "usuário %q criado")
}

func cmdDBUserPassword(x *call) error {
	return userSecretReply(x, "/databases/"+url.PathEscape(x.pos[0])+"/users/"+url.PathEscape(x.pos[1])+"/password", url.Values{}, "nova senha do usuário %q")
}

// userSecretReply posts a form whose answer carries a password shown once.
func userSecretReply(x *call, path string, form url.Values, okFmt string) error {
	r, err := x.c.do("POST", path, form)
	if err != nil {
		return err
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
	user := x.s("user")
	if len(x.pos) > 1 {
		user = x.pos[1]
	}
	if x.json {
		writeJSON(x.out, map[string]any{"ok": true, "user": user, "password": out.Token, "message": out.Flash})
		return nil
	}
	fmt.Fprintf(x.out, "OK: "+okFmt+". %s\n", user, out.Flash)
	fmt.Fprintf(x.out, "Senha (não aparece de novo no terminal): %s\n", out.Token)
	return nil
}

func cmdDBUserDelete(x *call) error {
	msg, _, err := x.c.act("POST", "/databases/"+url.PathEscape(x.pos[0])+"/users/"+url.PathEscape(x.pos[1])+"/delete", nil)
	if err != nil {
		return err
	}
	x.ok(dflt(msg, "Usuário removido."))
	return nil
}

func cmdDBAccess(x *call) error {
	form := url.Values{}
	switch {
	case x.on("off"):
		// closing keeps the list; nothing else is needed
	case x.set("allow") || x.on("any-ip"):
		form.Set("public", "on")
		if x.set("allow") {
			form.Set("allowed_ips", strings.Join(x.list("allow"), "\n"))
		}
		if x.on("any-ip") {
			form.Set("any_ip", "on")
		}
		if x.set("tls") {
			form.Set("tls", x.s("tls"))
		}
		if x.on("tls-required") {
			form.Set("tls_required", "on")
		}
	default:
		return usageErr(x.cmd, "diga quem pode conectar com --allow IPS ou --any-ip, ou feche o acesso com --off")
	}
	msg, _, err := x.c.act("POST", "/databases/"+url.PathEscape(x.pos[0])+"/public", form)
	if err != nil {
		return err
	}
	x.ok(dflt(msg, "Acesso externo atualizado."))
	return nil
}
