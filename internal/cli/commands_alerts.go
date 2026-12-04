package cli

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"
)

func init() {
	handlers["alerts list"], handlers["alerts rules"], handlers["alerts rule-set"] = cmdAlertsList, cmdAlertsRules, cmdAlertsRuleSet
	handlers["alerts rule-toggle"], handlers["alerts defaults"] = cmdAlertsToggle, cmdAlertsDefaults
}

type alertRules struct {
	Rules    []AlertRuleInfo `json:"rules"`
	Channels []struct {
		ID   int64  `json:"id"`
		Name string `json:"name"`
	} `json:"channels"`
}

func fetchRules(x *call) (alertRules, error) {
	var r alertRules
	err := x.c.getJSON("/api/v1/alerts/rules", &r)
	return r, err
}

func ts(sec int64) string { return time.Unix(sec, 0).Format("02/01 15:04") }

func labelText(l string) string {
	if l == "" {
		return ""
	}
	return " (" + l + ")"
}

func cmdAlertsList(x *call) error {
	var out struct {
		Active  []AlertInfo `json:"active"`
		History []AlertInfo `json:"history"`
	}
	if err := x.c.getJSON("/api/v1/alerts", &out); err != nil {
		return err
	}
	if x.json {
		writeJSON(x.out, out)
		return nil
	}
	if len(out.Active) == 0 {
		fmt.Fprintln(x.out, "Nenhum alerta ativo.")
	} else {
		rows := [][]string{{"GRAVIDADE", "REGRA", "ONDE", "DESDE", "MENSAGEM"}}
		for _, a := range out.Active {
			rows = append(rows, []string{a.Severity, a.RuleName, a.Target + labelText(a.Label), ts(a.Started), a.Message})
		}
		table(x.out, rows)
	}
	if len(out.History) > 0 {
		fmt.Fprintln(x.out, "\nResolvidos recentemente:")
		rows := [][]string{{"REGRA", "ONDE", "COMEÇOU", "TERMINOU"}}
		for _, a := range out.History[:min(len(out.History), 10)] {
			end := ""
			if a.Resolved != nil {
				end = ts(*a.Resolved)
			}
			rows = append(rows, []string{a.RuleName, a.Target + labelText(a.Label), ts(a.Started), end})
		}
		table(x.out, rows)
	}
	return nil
}

func cmdAlertsRules(x *call) error {
	r, err := fetchRules(x)
	if err != nil {
		return err
	}
	if x.json {
		writeJSON(x.out, r)
		return nil
	}
	names := map[int64]string{}
	for _, c := range r.Channels {
		names[c.ID] = c.Name
	}
	rows := [][]string{{"ID", "NOME", "TIPO", "ALVO", "CONDIÇÃO", "GRAVIDADE", "CANAIS", "ESTADO"}}
	for _, a := range r.Rules {
		target := a.TargetKind
		if a.Target != "" {
			target += ":" + a.Target
		}
		th := strconv.FormatFloat(a.Threshold, 'f', -1, 64)
		cond := a.Metric + labelText(a.Label) + " " + a.Op + " " + th
		if a.Metric == "" {
			cond = a.Op + " " + th
		}
		if a.ForSeconds > 0 {
			cond += " por " + strconv.Itoa(a.ForSeconds) + "s"
		}
		ch := "todos"
		if len(a.Channels) > 0 {
			var n []string
			for _, id := range a.Channels {
				n = append(n, dflt(names[id], strconv.FormatInt(id, 10)))
			}
			ch = strings.Join(n, ",")
		}
		state := "ligada"
		if !a.Enabled {
			state = "desligada"
		}
		rows = append(rows, []string{strconv.FormatInt(a.ID, 10), a.Name, a.Kind, target, cond, a.Severity, ch, state})
	}
	table(x.out, rows)
	return nil
}

func cmdAlertsRuleSet(x *call) error {
	r, err := fetchRules(x)
	if err != nil {
		return err
	}
	form := url.Values{}
	name := x.pos[0]
	for _, a := range r.Rules {
		if a.Name == name {
			form.Set("id", strconv.FormatInt(a.ID, 10))
		}
	}
	if form.Get("id") == "" {
		form.Set("name", name)
	}
	for flag, field := range map[string]string{"kind": "kind", "target-kind": "target_kind", "target": "target", "metric": "metric", "label": "label", "op": "op", "severity": "severity"} {
		if x.set(flag) {
			form.Set(field, x.s(flag))
		}
	}
	if x.set("threshold") {
		if _, err := strconv.ParseFloat(strings.ReplaceAll(x.s("threshold"), ",", "."), 64); err != nil {
			return usageErr(x.cmd, fmt.Sprintf("--threshold precisa de um número, recebi %q", x.s("threshold")))
		}
		form.Set("threshold", x.s("threshold"))
	}
	n, ok, err := x.num("for")
	if err != nil {
		return err
	}
	if ok {
		form.Set("for_seconds", strconv.Itoa(n))
	}
	if x.set("enabled") {
		form.Set("enabled", map[bool]string{true: "on", false: "off"}[x.on("enabled")])
	}
	if x.set("channels") {
		ids := []string{}
		for _, v := range x.list("channels") {
			for _, p := range strings.Split(v, ",") {
				if p = strings.TrimSpace(p); p == "" {
					continue
				}
				id, err := notifyID(x, p)
				if err != nil {
					return err
				}
				ids = append(ids, strconv.FormatInt(id, 10))
			}
		}
		form.Set("channels", strings.Join(ids, ","))
	}
	if _, _, err := x.c.act("POST", "/alerts/rules", form); err != nil {
		return err
	}
	x.ok(fmt.Sprintf("regra %q salva. Veja com: brpanel alerts rules", name))
	return nil
}

func cmdAlertsToggle(x *call) error {
	if _, err := strconv.ParseInt(x.pos[0], 10, 64); err != nil {
		return usageErr(x.cmd, "o ID é um número; veja os IDs com: brpanel alerts rules")
	}
	msg, _, err := x.c.act("POST", "/alerts/rules/"+x.pos[0]+"/toggle", nil)
	if err != nil {
		return err
	}
	x.ok(dflt(msg, "regra alterada."))
	return nil
}

func cmdAlertsDefaults(x *call) error {
	msg, _, err := x.c.act("POST", "/alerts/rules/defaults", nil)
	if err != nil {
		return err
	}
	x.ok(dflt(msg, "regras padrão restauradas."))
	return nil
}
