package cli

import (
	"fmt"
	"net/url"
	"strings"
	"time"
)

func init() {
	handlers["apps move"], handlers["servers drain"], handlers["servers update"] = cmdAppsMove, cmdServersDrain, cmdServersUpdate
}

// serverHint adds the way to find the names when the panel says a server does not exist.
func serverHint(err error) error {
	if ce, ok := err.(*cliErr); ok && (strings.Contains(ce.msg, "não encontrado") || strings.Contains(ce.msg, "inválido")) {
		ce.extra = append(ce.extra, "DICA: veja os nomes com: brpanel servers list  (local = este servidor)")
	}
	return err
}

func cmdAppsMove(x *call) error {
	to := strings.TrimSpace(x.s("to"))
	if to == "" {
		return usageErr(x.cmd, "faltou --to SERVIDOR (use local para voltar a app para este servidor)")
	}
	msg, _, err := x.c.act("POST", "/apps/"+url.PathEscape(x.pos[0])+"/move", url.Values{"node": {to}})
	if err != nil {
		return serverHint(err)
	}
	x.ok(dflt(msg, "Mudança de servidor iniciada."))
	if !x.json {
		fmt.Fprintf(x.out, "DICA: acompanhe com: brpanel apps wait %s\n", x.pos[0])
	}
	return nil
}

func cmdServersDrain(x *call) error {
	form := url.Values{}
	if to := strings.TrimSpace(x.s("to")); to != "" {
		form.Set("to", to)
	}
	msg, _, err := x.c.act("POST", "/servers/"+url.PathEscape(x.pos[0])+"/drain", form)
	if err != nil {
		return serverHint(err)
	}
	x.ok(dflt(msg, "Servidor sendo esvaziado."))
	return nil
}

// cmdServersUpdate waits for the agent to download the program and restart: the panel allows it up
// to 5 minutes, so the client waits a little longer than that.
func cmdServersUpdate(x *call) error {
	c := *x.c
	hc := *x.c.hc
	hc.Timeout = 6 * time.Minute
	c.hc = &hc
	msg, _, err := c.act("POST", "/servers/"+url.PathEscape(x.pos[0])+"/update", nil)
	if err != nil {
		return serverHint(err)
	}
	x.ok(dflt(msg, "Servidor atualizado."))
	return nil
}
