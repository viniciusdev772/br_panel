package cli

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

func init() {
	handlers["projects list"], handlers["projects show"] = cmdProjectsList, cmdProjectsShow
	handlers["projects create"], handlers["projects edit"], handlers["projects delete"] = cmdProjectsCreate, cmdProjectsEdit, cmdProjectsDelete
	handlers["projects add"], handlers["projects remove"] = cmdProjectsAdd, cmdProjectsRemove
}

// projectPath is /projects/NOME[/action], with the name escaped.
func projectPath(name, action string) string {
	p := "/projects/" + url.PathEscape(name)
	if action != "" {
		p += "/" + action
	}
	return p
}

// projectHint adds the next step to a "project not found" answer.
func projectHint(err error) error {
	if ce, ok := err.(*cliErr); ok && strings.HasPrefix(ce.msg, "não encontrado") {
		ce.msg = "projeto não encontrado"
		ce.extra = []string{"DICA: veja os projetos com: brpanel projects list"}
	}
	return err
}

func cmdProjectsList(x *call) error {
	var in ProjectList
	if err := x.c.getJSON("/api/v1/projects", &in); err != nil {
		return err
	}
	if in.Projects == nil {
		in.Projects = []ProjectInfo{}
	}
	if x.json {
		writeJSON(x.out, in)
		return nil
	}
	if len(in.Projects) == 0 {
		fmt.Fprintln(x.out, "Nenhum projeto. Crie um com: brpanel projects create NOME")
	} else {
		rows := [][]string{{"NOME", "TÍTULO", "APPS", "BANCOS", "RODANDO", "COM FALHA"}}
		for _, p := range in.Projects {
			rows = append(rows, []string{p.Name, dash(p.Title), dash(strings.Join(p.Apps, ",")), dash(strings.Join(p.Databases, ",")),
				strconv.Itoa(p.Running), strconv.Itoa(p.Failing)})
		}
		table(x.out, rows)
	}
	if u := in.Unassigned; len(u.Apps)+len(u.Databases) > 0 {
		fmt.Fprintf(x.out, "\nSem projeto: apps %s; bancos %s\n", dash(strings.Join(u.Apps, ", ")), dash(strings.Join(u.Databases, ", ")))
		fmt.Fprintln(x.out, "DICA: ponha um serviço num projeto com: brpanel projects add PROJETO SERVICO")
	}
	return nil
}

func cmdProjectsShow(x *call) error {
	var p ProjectDetail
	if err := x.c.getJSON("/api/v1"+projectPath(x.pos[0], ""), &p); err != nil {
		return projectHint(err)
	}
	if x.json {
		writeJSON(x.out, p)
		return nil
	}
	table(x.out, [][]string{{"nome:", p.Name}, {"título:", dash(p.Title)}, {"descrição:", dash(strings.ReplaceAll(p.Description, "\n", " / "))},
		{"criado em:", p.Created}, {"rodando:", strconv.Itoa(p.Running)}, {"com falha:", strconv.Itoa(p.Failing)}})
	if len(p.Apps)+len(p.Databases) == 0 {
		fmt.Fprintln(x.out, "\nO projeto está vazio. Ponha uma app ou um banco nele com: brpanel projects add "+p.Name+" SERVICO")
		return nil
	}
	fmt.Fprintln(x.out)
	rows := [][]string{{"SERVIÇO", "TIPO", "ESTADO", "STATUS", "DETALHE"}}
	for _, a := range p.Apps {
		rows = append(rows, []string{a.Name, "app", dash(a.State), dash(a.Status), dash(a.Domain)})
	}
	for _, d := range p.Databases {
		rows = append(rows, []string{d.Name, "banco " + d.Kind, dash(d.State), dash(d.Status), "porta " + strconv.Itoa(d.Port)})
	}
	table(x.out, rows)
	return nil
}

// projectTextForm copies --title and --description into form, only when given.
func projectTextForm(x *call, form url.Values) {
	for _, f := range []string{"title", "description"} {
		if x.set(f) {
			form.Set(f, x.s(f))
		}
	}
}

func cmdProjectsCreate(x *call) error {
	form := url.Values{"name": {x.pos[0]}}
	projectTextForm(x, form)
	msg, _, err := x.c.act("POST", "/projects", form)
	if err != nil {
		return err
	}
	x.ok(fmt.Sprintf("%s Ponha apps e bancos nele com: brpanel projects add %s SERVICO", dflt(msg, "Projeto criado."), x.pos[0]))
	return nil
}

func cmdProjectsEdit(x *call) error {
	if !x.set("title") && !x.set("description") {
		return usageErr(x.cmd, "faltou --title e/ou --description")
	}
	form := url.Values{}
	projectTextForm(x, form)
	msg, _, err := x.c.act("POST", projectPath(x.pos[0], "edit"), form)
	if err != nil {
		return projectHint(err)
	}
	x.ok(dflt(msg, "Projeto salvo."))
	return nil
}

func cmdProjectsDelete(x *call) error {
	msg, _, err := x.c.act("POST", projectPath(x.pos[0], "delete"), nil)
	if err != nil {
		if ce, ok := err.(*cliErr); ok && strings.Contains(ce.msg, "ainda tem") {
			ce.extra = []string{"DICA: veja os serviços com: brpanel projects show " + x.pos[0],
				"DICA: tire cada um com: brpanel projects remove " + x.pos[0] + " SERVICO"}
		}
		return projectHint(err)
	}
	x.ok(dflt(msg, "Projeto excluído."))
	return nil
}

func cmdProjectsAdd(x *call) error    { return projectService(x, "add") }
func cmdProjectsRemove(x *call) error { return projectService(x, "remove") }

func projectService(x *call, action string) error {
	msg, _, err := x.c.act("POST", projectPath(x.pos[0], action), url.Values{"service": {x.pos[1]}})
	if err != nil {
		if ce, ok := err.(*cliErr); ok && strings.Contains(ce.msg, "não existe aplicação") {
			ce.extra = []string{"DICA: confira o nome com: brpanel apps list  (ou brpanel dbs list)"}
		}
		return projectHint(err)
	}
	x.ok(dflt(msg, "Feito."))
	return nil
}
