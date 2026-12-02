package cli

import (
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

func init() {
	handlers["apps releases"], handlers["apps rollback"], handlers["apps exec"] = cmdAppsReleases, cmdAppsRollback, cmdAppsExec
}

func getReleases(x *call, app string) ([]ReleaseInfo, error) {
	var rs []ReleaseInfo
	err := x.c.getJSON("/api/apps/"+url.PathEscape(app)+"/releases", &rs)
	return rs, err
}

func cmdAppsReleases(x *call) error {
	rs, err := getReleases(x, x.pos[0])
	if err != nil {
		return err
	}
	if x.json {
		writeJSON(x.out, rs)
		return nil
	}
	if len(rs) == 0 {
		fmt.Fprintln(x.out, "Nenhuma versão: só apps Docker guardam versões, uma por deploy.")
		return nil
	}
	rows := [][]string{{"VERSÃO", "ESTADO", "QUANDO", "MOTIVO", "COMMIT", "IMAGEM"}}
	for _, r := range rs {
		state := r.Status
		switch {
		case r.Active:
			state = "no ar"
		case r.Status == "pruned":
			state = "sem imagem"
		case r.CanRollback:
			state = "pronta (pode reverter)"
		}
		rows = append(rows, []string{"v" + strconv.Itoa(r.Seq), state, dash(r.Created), dash(r.Reason), dash(r.Commit), dash(r.Image)})
	}
	table(x.out, rows)
	fmt.Fprintln(x.out, "DICA: voltar a uma versão: brpanel apps rollback "+x.pos[0]+" NUMERO --yes")
	return nil
}

func cmdAppsRollback(x *call) error {
	app := x.pos[0]
	seq := 0
	if len(x.pos) > 1 {
		n, err := strconv.Atoi(strings.TrimPrefix(strings.ToLower(x.pos[1]), "v"))
		if err != nil || n < 1 {
			return usageErr(x.cmd, fmt.Sprintf("a versão precisa ser um número, recebi %q", x.pos[1]))
		}
		seq = n
	} else { // the newest version that can run again (the one before the one in service)
		rs, err := getReleases(x, app)
		if err != nil {
			return err
		}
		for _, r := range rs {
			if r.CanRollback {
				seq = r.Seq
				break
			}
		}
		if seq == 0 {
			return fail("não há versão anterior para voltar", "DICA: veja as versões: brpanel apps releases "+app)
		}
	}
	msg, _, err := x.c.act("POST", "/apps/"+url.PathEscape(app)+"/rollback", url.Values{"seq": {strconv.Itoa(seq)}})
	if err != nil {
		return fail(strings.TrimPrefix(err.Error(), "Falha: "), "DICA: veja as versões disponíveis: brpanel apps releases "+app)
	}
	_ = msg
	x.ok(fmt.Sprintf("voltando para a versão v%d; acompanhe com: brpanel apps wait %s", seq, app))
	return nil
}

var reExit = regexp.MustCompile(`\n\[exit (-?\d+)\]\n?$`)

// cmdAppsExec posts the command and reads the text body: the panel streams the output and ends
// it with "[exit N]", which becomes this command's result (exit 1 when N is not 0: the contract
// of the CLI has only 0, 1 and 2).
func cmdAppsExec(x *call) error {
	app, words := x.pos[0], x.pos[1:]
	if len(words) == 0 {
		return usageErr(x.cmd, "faltou o comando a executar")
	}
	form := url.Values{"cmd": {strings.Join(words, " ")}}
	if n, ok, err := x.num("instance"); err != nil {
		return err
	} else if ok {
		form.Set("instance", strconv.Itoa(n))
	}
	if x.set("service") {
		form.Set("service", x.s("service"))
	}
	if x.on("argv") {
		form.Set("argv", "on")
	}
	r, err := x.c.do("POST", "/apps/"+url.PathEscape(app)+"/exec", form)
	if err != nil {
		return err
	}
	if err := check(r); err != nil {
		return err
	}
	if r.status >= 400 {
		msg := strings.TrimSpace(string(r.body))
		if strings.HasPrefix(msg, "{") {
			msg = jsonError(r.body, msg)
		}
		return fail(msg, "DICA: o console só funciona em apps Docker em execução: brpanel apps show "+app)
	}
	body := string(r.body)
	code := 0
	if m := reExit.FindStringSubmatch(body); m != nil {
		code, _ = strconv.Atoi(m[1])
		body = strings.TrimSuffix(body[:len(body)-len(m[0])], "\n") + "\n"
	}
	if x.json {
		writeJSON(x.out, map[string]any{"app": app, "exit": code, "output": body})
	} else {
		fmt.Fprint(x.out, body)
	}
	if code != 0 {
		return fail(fmt.Sprintf("o comando terminou com código %d", code), fmt.Sprintf("DICA: código do processo no contêiner: %d (124 = passou de 100 s, 126 = não executou)", code))
	}
	return nil
}

func jsonError(b []byte, fallback string) string {
	var e struct{ Error string }
	if err := json.Unmarshal(b, &e); err == nil && e.Error != "" {
		return e.Error
	}
	return fallback
}
