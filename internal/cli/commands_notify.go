package cli

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

func init() {
	handlers["notify list"], handlers["notify add"], handlers["notify test"], handlers["notify remove"] = cmdNotifyList, cmdNotifyAdd, cmdNotifyTest, cmdNotifyRemove
	handlers["apps hook"] = cmdAppsHook
}

func notifyChannels(x *call) ([]NotifyInfo, error) {
	var list []NotifyInfo
	if err := x.c.getJSON("/api/notify", &list); err != nil {
		return nil, err
	}
	return list, nil
}

// notifyID finds a channel by name.
func notifyID(x *call, name string) (int64, error) {
	list, err := notifyChannels(x)
	if err != nil {
		return 0, err
	}
	for _, c := range list {
		if c.Name == name {
			return c.ID, nil
		}
	}
	return 0, fail(fmt.Sprintf("não existe o canal %q", name), "DICA: veja os nomes com: brpanel notify list")
}

func cmdNotifyList(x *call) error {
	list, err := notifyChannels(x)
	if err != nil {
		return err
	}
	if x.json {
		writeJSON(x.out, list)
		return nil
	}
	if len(list) == 0 {
		fmt.Fprintln(x.out, "Nenhum canal. Crie um com: brpanel notify add equipe --type discord --url https://discord.com/api/webhooks/ID/TOKEN")
		return nil
	}
	rows := [][]string{{"NOME", "TIPO", "DESTINO", "ESTADO", "ASSUNTOS", "APPS"}}
	for _, c := range list {
		state := "ativo"
		switch {
		case c.Broken:
			state = "ilegível"
		case !c.Enabled:
			state = "desativado"
		}
		apps := "todas"
		if len(c.Apps) > 0 {
			apps = strings.Join(c.Apps, ",")
		}
		rows = append(rows, []string{c.Name, c.Kind, c.Target, state, strconv.Itoa(len(c.Topics)), apps})
	}
	table(x.out, rows)
	return nil
}

func cmdNotifyAdd(x *call) error {
	if !x.set("type") {
		return usageErr(x.cmd, "faltou --type (discord, slack, telegram, ntfy ou webhook)")
	}
	form := url.Values{"name": {x.pos[0]}, "kind": {x.s("type")}, "url": {x.s("url")}, "token": {x.s("token")}, "chat": {x.s("chat")},
		"topics": {strings.Join(x.list("topics"), ",")}, "apps": {strings.Join(x.list("apps"), ",")}}
	if x.on("private") {
		form.Set("private", "on")
	}
	if x.s("type") == "email" {
		for flag, field := range map[string]string{"host": "host", "port": "port", "user": "user", "from": "from", "tls": "tls"} {
			form.Set(field, x.s(flag))
		}
		form.Set("to", strings.Join(x.list("to"), ","))
		switch {
		case x.on("password-stdin"):
			line, _ := bufio.NewReader(x.in).ReadString('\n')
			if pass := strings.TrimRight(line, "\r\n"); pass != "" {
				form.Set("password", pass)
			} else {
				return usageErr(x.cmd, "a entrada padrão veio vazia: envie a senha, por exemplo com printf '%s' 'senha' | brpanel notify add ... --password-stdin")
			}
		case x.set("user"):
			return usageErr(x.cmd, "com --user, envie a senha pela entrada padrão e use --password-stdin (a senha não vai na linha de comando)")
		}
	}
	if _, _, err := x.c.act("POST", "/notify", form); err != nil {
		return err
	}
	x.ok(fmt.Sprintf("canal %q criado. Confira se a mensagem chega com: brpanel notify test %s", x.pos[0], x.pos[0]))
	return nil
}

func cmdNotifyTest(x *call) error {
	id, err := notifyID(x, x.pos[0])
	if err != nil {
		return err
	}
	msg, _, err := x.c.act("POST", "/notify/"+strconv.FormatInt(id, 10)+"/test", nil)
	if err != nil {
		return err
	}
	x.ok(dflt(msg, "Mensagem de teste enviada."))
	return nil
}

func cmdNotifyRemove(x *call) error {
	id, err := notifyID(x, x.pos[0])
	if err != nil {
		return err
	}
	msg, _, err := x.c.act("POST", "/notify/"+strconv.FormatInt(id, 10)+"/delete", nil)
	if err != nil {
		return err
	}
	x.ok(dflt(msg, "Canal removido."))
	return nil
}

func cmdAppsHook(x *call) error {
	action := "create"
	switch {
	case x.on("off") && x.on("regenerate"):
		return usageErr(x.cmd, "use --regenerate ou --off, não os dois")
	case x.on("off"):
		action = "off"
	case x.on("regenerate"):
		action = "regenerate"
	}
	r, err := x.c.do("POST", "/apps/"+url.PathEscape(x.pos[0])+"/hook", url.Values{"action": {action}})
	if err != nil {
		return err
	}
	if err := check(r); err != nil {
		return err
	}
	if r.status == 303 { // "off", or a refusal, comes as a redirect with the message
		u, _ := url.Parse(r.loc)
		msg := ""
		if u != nil {
			msg = u.Query().Get("msg")
		}
		if failed(msg) {
			if strings.Contains(msg, "já está ativa") {
				return fail(msg, "DICA: para trocar o segredo: brpanel apps hook "+x.pos[0]+" --regenerate")
			}
			return fail(msg)
		}
		x.ok(dflt(msg, "URL de deploy desativada."))
		return nil
	}
	var out struct{ Token, URL string }
	if json.Unmarshal(r.body, &out) != nil || out.Token == "" {
		return fail("o painel não devolveu o segredo")
	}
	if x.json {
		writeJSON(x.out, map[string]any{"ok": true, "app": x.pos[0], "token": out.Token, "url": out.URL})
		return nil
	}
	fmt.Fprintf(x.out, "OK: URL de deploy de %q pronta. Guarde o segredo agora; ele não aparece de novo:\n%s\n", x.pos[0], out.Token)
	fmt.Fprintf(x.out, "No CI: curl -fsS -X POST -H \"Authorization: Bearer %s\" %s\n", out.Token, out.URL)
	return nil
}
