package cli

import (
	"bufio"
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

func init() {
	handlers["backup-target list"], handlers["backup-target add"] = cmdTargetList, cmdTargetAdd
	handlers["backup-target test"], handlers["backup-target remove"] = cmdTargetTest, cmdTargetRemove
	handlers["backup-target use"], handlers["backup-target files"], handlers["backup-target fetch"] = cmdTargetUse, cmdTargetFiles, cmdTargetFetch
}

func backupTargets(x *call) ([]BackupTargetInfo, error) {
	var list []BackupTargetInfo
	if err := x.c.getJSON("/api/backup-targets", &list); err != nil {
		return nil, err
	}
	return list, nil
}

// targetID finds a destination by name.
func targetID(x *call, name string) (int64, error) {
	list, err := backupTargets(x)
	if err != nil {
		return 0, err
	}
	for _, t := range list {
		if t.Name == name {
			return t.ID, nil
		}
	}
	return 0, fail(fmt.Sprintf("não existe o destino %q", name), "DICA: veja os nomes com: brpanel backup-target list")
}

func cmdTargetList(x *call) error {
	list, err := backupTargets(x)
	if err != nil {
		return err
	}
	if x.json {
		writeJSON(x.out, list)
		return nil
	}
	if len(list) == 0 {
		fmt.Fprintf(x.out, "Nenhum destino. Crie um com: printf '%%s' 'CHAVE-SECRETA' | brpanel backup-target add nuvem --endpoint https://minio.example.com --bucket backups --access-key CHAVE --secret-stdin\n")
		return nil
	}
	rows := [][]string{{"NOME", "SERVIDOR", "BUCKET", "PASTA", "MANTÉM", "USADO POR"}}
	for _, t := range list {
		used := strings.Join(append(prefixAll("app:", t.Apps), prefixAll("db:", t.DBs)...), ",")
		if used == "" {
			used = "-"
		}
		if t.Broken {
			used += " (segredo ilegível)"
		}
		rows = append(rows, []string{t.Name, t.Endpoint, t.Bucket, dflt(t.Prefix, "-"), strconv.Itoa(t.Keep), used})
	}
	table(x.out, rows)
	return nil
}

func prefixAll(p string, in []string) []string {
	out := make([]string, len(in))
	for i, s := range in {
		out[i] = p + s
	}
	return out
}

func cmdTargetAdd(x *call) error {
	for _, f := range []string{"endpoint", "bucket", "access-key"} {
		if !x.set(f) {
			return usageErr(x.cmd, "faltou --"+f)
		}
	}
	if !x.on("secret-stdin") {
		return usageErr(x.cmd, "a chave secreta não vai na linha de comando; envie pela entrada padrão e use --secret-stdin")
	}
	line, _ := bufio.NewReader(x.in).ReadString('\n')
	secret := strings.TrimRight(line, "\r\n")
	if secret == "" {
		return usageErr(x.cmd, "a entrada padrão veio vazia: envie a chave secreta, por exemplo com printf '%s' 'chave' | brpanel ...")
	}
	form := url.Values{"name": {x.pos[0]}, "endpoint": {x.s("endpoint")}, "bucket": {x.s("bucket")}, "access_key": {x.s("access-key")}, "secret_key": {secret},
		"region": {x.s("region")}, "prefix": {x.s("prefix")}, "keep": {x.s("keep")}}
	if !x.set("path-style") || x.on("path-style") {
		form.Set("path_style", "on")
	}
	if _, _, err := x.c.act("POST", "/backup-targets", form); err != nil {
		return err
	}
	x.ok(fmt.Sprintf("destino %q criado. Confira o acesso com: brpanel backup-target test %s", x.pos[0], x.pos[0]))
	return nil
}

func cmdTargetTest(x *call) error {
	id, err := targetID(x, x.pos[0])
	if err != nil {
		return err
	}
	msg, _, err := x.c.act("POST", "/backup-targets/"+strconv.FormatInt(id, 10)+"/test", nil)
	if err != nil {
		return err
	}
	x.ok(dflt(msg, "teste concluído."))
	return nil
}

func cmdTargetRemove(x *call) error {
	id, err := targetID(x, x.pos[0])
	if err != nil {
		return err
	}
	msg, _, err := x.c.act("POST", "/backup-targets/"+strconv.FormatInt(id, 10)+"/delete", nil)
	if err != nil {
		return err
	}
	x.ok(dflt(msg, "destino removido."))
	return nil
}

// targetScope reads --app or --db (exactly one) and returns the route prefix and the name.
func targetScope(x *call) (route, name string, err error) {
	app, db := x.s("app"), x.s("db")
	switch {
	case app != "" && db != "":
		return "", "", usageErr(x.cmd, "use --app ou --db, não os dois")
	case app != "":
		return "/apps/" + url.PathEscape(app), app, nil
	case db != "":
		return "/databases/" + url.PathEscape(db), db, nil
	}
	return "", "", usageErr(x.cmd, "faltou --app NOME (volumes) ou --db NOME (banco)")
}

func cmdTargetUse(x *call) error {
	route, name, err := targetScope(x)
	if err != nil {
		return err
	}
	msg, _, err := x.c.act("POST", route+"/backup-target", url.Values{"target": {x.pos[0]}})
	if err != nil {
		return err
	}
	x.ok(fmt.Sprintf("%s: %s", name, dflt(msg, "destino salvo.")))
	return nil
}

func cmdTargetFiles(x *call) error {
	_, name, err := targetScope(x)
	if err != nil {
		return err
	}
	q := "app=" + url.QueryEscape(name)
	if x.s("db") != "" {
		q = "db=" + url.QueryEscape(name)
	}
	var files []RemoteBackupInfo
	if err := x.c.getJSON("/api/backup-targets/files?"+q, &files); err != nil {
		return err
	}
	if x.json {
		writeJSON(x.out, files)
		return nil
	}
	if len(files) == 0 {
		fmt.Fprintf(x.out, "Nenhum backup de %s no destino ainda.\n", name)
		return nil
	}
	rows := [][]string{{"ARQUIVO", "TAMANHO", "NO SERVIDOR"}}
	for _, f := range files {
		local := "não"
		if f.Local {
			local = "sim"
		}
		rows = append(rows, []string{f.File, humanBytes(f.Size), local})
	}
	table(x.out, rows)
	return nil
}

func cmdTargetFetch(x *call) error {
	route, name, err := targetScope(x)
	if err != nil {
		return err
	}
	msg, _, err := x.c.act("POST", route+"/backup-fetch", url.Values{"file": {x.pos[0]}})
	if err != nil {
		return err
	}
	x.ok(fmt.Sprintf("%s: %s", name, dflt(msg, "download iniciado.")))
	return nil
}
