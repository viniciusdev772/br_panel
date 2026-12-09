package cli

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"time"
)

func init() {
	handlers["apps clone"], handlers["apps test"], handlers["apps promote"] = cmdAppsClone, cmdAppsTest, cmdAppsPromote
}

// cloneTestReply mirrors deploy.CloneTestResult on the wire.
type cloneTestReply struct {
	OK         bool   `json:"ok"`
	Status     int    `json:"status"`
	DurationMS int64  `json:"duration_ms"`
	Path       string `json:"path"`
	Snippet    string `json:"snippet,omitempty"`
	Error      string `json:"error,omitempty"`
}

func cmdAppsClone(x *call) error {
	to := strings.TrimSpace(x.s("to"))
	if to == "" {
		return usageErr(x.cmd, "faltou --to SERVIDOR (use local para clonar neste servidor)")
	}
	form := url.Values{"to": {to}}
	if name := strings.TrimSpace(x.s("name")); name != "" {
		form.Set("name", name)
	}
	c := *x.c
	hc := *x.c.hc
	hc.Timeout = 16 * time.Minute
	c.hc = &hc

	msg, loc, err := c.act("POST", "/apps/"+url.PathEscape(x.pos[0])+"/clone", form)
	if err != nil {
		return serverHint(err)
	}
	x.ok(dflt(msg, "Clone criado com imagem pronta."))
	if !x.json {
		cloneName := strings.TrimPrefix(loc, "/apps/")
		if i := strings.IndexByte(cloneName, '?'); i >= 0 {
			cloneName = cloneName[:i]
		}
		if cloneName != "" {
			fmt.Fprintf(x.out, "DICA: teste com: brpanel apps test %s\n", cloneName)
			fmt.Fprintf(x.out, "DICA: promova com: brpanel apps promote %s  (ou descarte com: brpanel apps delete %s --yes)\n", cloneName, cloneName)
		}
	}
	return nil
}

func cmdAppsTest(x *call) error {
	r, err := x.c.do("POST", "/apps/"+url.PathEscape(x.pos[0])+"/test", url.Values{})
	if err != nil {
		return err
	}
	if err := check(r); err != nil {
		return err
	}
	var res cloneTestReply
	if err := json.Unmarshal(r.body, &res); err != nil {
		return fail("resposta inesperada do painel ao testar " + x.pos[0])
	}
	if x.json {
		writeJSON(x.out, res)
		if !res.OK {
			return &cliErr{code: 1}
		}
		return nil
	}
	if !res.OK {
		msg := res.Error
		if msg == "" {
			msg = fmt.Sprintf("HTTP %d em %s (%d ms)", res.Status, res.Path, res.DurationMS)
		}
		if res.Snippet != "" {
			return fail(msg, "CORPO: "+strings.TrimSpace(res.Snippet))
		}
		return fail(msg)
	}
	x.ok(fmt.Sprintf("%s respondeu HTTP %d em %s (%d ms)", x.pos[0], res.Status, res.Path, res.DurationMS))
	if snip := strings.TrimSpace(res.Snippet); snip != "" {
		fmt.Fprintf(x.out, "%s\n", snip)
	}
	return nil
}

func cmdAppsPromote(x *call) error {
	c := *x.c
	hc := *x.c.hc
	hc.Timeout = 11 * time.Minute
	c.hc = &hc

	msg, _, err := c.act("POST", "/apps/"+url.PathEscape(x.pos[0])+"/promote", nil)
	if err != nil {
		return err
	}
	x.ok(dflt(msg, "Clone promovido."))
	return nil
}
