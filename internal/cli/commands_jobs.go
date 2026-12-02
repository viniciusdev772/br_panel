package cli

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"
)

func init() {
	handlers["apps jobs"], handlers["apps job-add"], handlers["apps job-run"], handlers["apps job-remove"] = cmdJobs, cmdJobAdd, cmdJobRun, cmdJobRemove
}

func appJobs(x *call, app string) ([]JobInfo, error) {
	var list []JobInfo
	if err := x.c.getJSON("/api/apps/"+url.PathEscape(app)+"/jobs", &list); err != nil {
		return nil, err
	}
	return list, nil
}

// jobByName finds a task of an app by its name.
func jobByName(x *call, app, name string) (JobInfo, error) {
	list, err := appJobs(x, app)
	if err != nil {
		return JobInfo{}, err
	}
	for _, j := range list {
		if j.Name == name {
			return j, nil
		}
	}
	return JobInfo{}, fail(fmt.Sprintf("o app %q não tem a tarefa %q", app, name), "DICA: veja os nomes com: brpanel apps jobs "+app)
}

func localTime(rfc string) string {
	t, err := time.Parse(time.RFC3339, rfc)
	if err != nil {
		return "-"
	}
	return t.Local().Format("02/01 15:04")
}

func cmdJobs(x *call) error {
	app := x.pos[0]
	if x.set("runs") {
		return cmdJobRuns(x, app, x.s("runs"))
	}
	list, err := appJobs(x, app)
	if err != nil {
		return err
	}
	if x.json {
		writeJSON(x.out, list)
		return nil
	}
	if len(list) == 0 {
		fmt.Fprintf(x.out, "Nenhuma tarefa. Crie uma com: brpanel apps job-add %s limpeza --schedule '0 3 * * *' --command 'comando'\n", app)
		return nil
	}
	rows := [][]string{{"TAREFA", "AGENDA", "ESTADO", "ÚLTIMA", "PRÓXIMA", "COMANDO"}}
	for _, j := range list {
		state := "ligada"
		switch {
		case j.Running:
			state = "rodando"
		case !j.Enabled:
			state = "desligada"
		case j.LastRun == "":
			state = "nunca rodou"
		case j.LastOK:
			state = "ok"
		default:
			state = "falhou"
		}
		last, next := "-", "-"
		if j.LastRun != "" {
			last = localTime(j.LastRun)
		}
		if j.Next != "" {
			next = localTime(j.Next)
		}
		rows = append(rows, []string{j.Name, j.Schedule, state, last, next, j.Command})
	}
	table(x.out, rows)
	return nil
}

func cmdJobRuns(x *call, app, name string) error {
	j, err := jobByName(x, app, name)
	if err != nil {
		return err
	}
	var runs []JobRunInfo
	if err := x.c.getJSON("/apps/"+url.PathEscape(app)+"/jobs/"+strconv.FormatInt(j.ID, 10)+"/runs?limit=5", &runs); err != nil {
		return err
	}
	if x.json {
		writeJSON(x.out, runs)
		return nil
	}
	if len(runs) == 0 {
		fmt.Fprintf(x.out, "A tarefa %q ainda não rodou. Para rodar agora: brpanel apps job-run %s %s\n", name, app, name)
		return nil
	}
	for _, r := range runs {
		res := "saída " + strconv.Itoa(r.Exit)
		switch {
		case r.Running:
			res = "rodando"
		case r.Exit == 0:
			res = "ok"
		case r.Exit == 124:
			res = "tempo esgotado"
		case r.Exit < 0:
			res = "não executou"
		}
		fmt.Fprintf(x.out, "== %s: %s\n", localTime(r.Started), res)
		if out := strings.TrimRight(r.Output, "\n"); out != "" {
			fmt.Fprintln(x.out, out)
		}
	}
	return nil
}

func cmdJobAdd(x *call) error {
	if !x.set("schedule") || !x.set("command") {
		return usageErr(x.cmd, "faltou --schedule e/ou --command")
	}
	form := url.Values{"name": {x.pos[1]}, "schedule": {x.s("schedule")}, "command": {x.s("command")}, "service": {x.s("service")}}
	if n, ok, err := x.num("timeout"); err != nil {
		return err
	} else if ok {
		form.Set("timeout", strconv.Itoa(n))
	}
	if _, _, err := x.c.act("POST", "/apps/"+url.PathEscape(x.pos[0])+"/jobs", form); err != nil {
		return err
	}
	x.ok(fmt.Sprintf("tarefa %q criada em %q. Teste agora com: brpanel apps job-run %s %s", x.pos[1], x.pos[0], x.pos[0], x.pos[1]))
	return nil
}

func jobAction(x *call, action string) (string, error) {
	j, err := jobByName(x, x.pos[0], x.pos[1])
	if err != nil {
		return "", err
	}
	msg, _, err := x.c.act("POST", "/apps/"+url.PathEscape(x.pos[0])+"/jobs/"+strconv.FormatInt(j.ID, 10)+"/"+action, nil)
	return msg, err
}

func cmdJobRun(x *call) error {
	msg, err := jobAction(x, "run")
	if err != nil {
		return err
	}
	x.ok(dflt(msg, "tarefa iniciada") + " Veja o resultado com: brpanel apps jobs " + x.pos[0] + " --runs " + x.pos[1])
	return nil
}

func cmdJobRemove(x *call) error {
	msg, err := jobAction(x, "delete")
	if err != nil {
		return err
	}
	x.ok(dflt(msg, "tarefa removida."))
	return nil
}
