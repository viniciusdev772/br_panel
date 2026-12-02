package cli

import (
	"bufio"
	"fmt"
	"net/url"
	"strings"
	"time"
)

func init() {
	handlers["docker status"], handlers["docker install"] = cmdDockerStatus, cmdDockerInstall
	handlers["docker registry-list"], handlers["docker registry-add"], handlers["docker registry-remove"] =
		cmdDockerRegistryList, cmdDockerRegistryAdd, cmdDockerRegistryRemove
}

func getDocker(x *call) (DockerInfo, error) {
	var d DockerInfo
	err := x.c.getJSON("/api/docker", &d)
	return d, err
}

func cmdDockerStatus(x *call) error {
	d, err := getDocker(x)
	if err != nil {
		return err
	}
	if x.json {
		writeJSON(x.out, d)
		return nil
	}
	state := "não instalado"
	switch {
	case d.Running:
		state = "rodando"
	case d.Installed:
		state = "instalado, sem resposta"
	}
	rows := [][]string{{"estado:", state}, {"socket:", d.Socket}}
	if d.Running {
		rows = append(rows, []string{"versão:", d.Version + " (API " + d.APIVersion + ")"},
			[]string{"armazenamento:", dash(d.StorageDriver) + ", cgroup v" + dash(d.CgroupVersion)},
			[]string{"buildx:", dash(d.Buildx)}, []string{"compose:", dash(d.Compose)},
			[]string{"contêineres:", fmt.Sprintf("%d rodando de %d", d.ContainersRunning, d.Containers)},
			[]string{"imagens:", fmt.Sprint(d.Images)},
			[]string{"live-restore:", map[bool]string{true: "ligado", false: "desligado"}[d.LiveRestore]})
	}
	if d.Install.Running {
		rows = append(rows, []string{"instalação:", "em andamento"})
	} else if d.Install.Error != "" {
		rows = append(rows, []string{"instalação:", "falhou: " + d.Install.Error})
	}
	table(x.out, rows)
	for _, w := range d.Warnings {
		fmt.Fprintln(x.out, "AVISO: "+w)
	}
	if !d.Installed {
		fmt.Fprintln(x.out, "DICA: instalar: brpanel docker install --wait")
	}
	return nil
}

func cmdDockerInstall(x *call) error {
	msg, _, err := x.c.act("POST", "/docker/install", nil)
	if err != nil {
		return err
	}
	if !x.on("wait") {
		x.ok(dash(msg) + " Acompanhe com: brpanel docker status")
		return nil
	}
	deadline := time.Now().Add(25 * time.Minute)
	time.Sleep(pollEvery / 2)
	for {
		d, err := getDocker(x)
		if err != nil {
			return err
		}
		if !d.Install.Running {
			if d.Install.Error != "" {
				return fail("a instalação do Docker falhou: "+d.Install.Error, "DICA: o log completo está na tela Docker do painel")
			}
			x.ok(fmt.Sprintf("Docker pronto (versão %s, buildx %s, compose %s).", dash(d.Version), dash(d.Buildx), dash(d.Compose)))
			return nil
		}
		if time.Now().After(deadline) {
			return fail("a instalação do Docker ainda está rodando", "DICA: continue acompanhando com: brpanel docker status")
		}
		time.Sleep(pollEvery)
	}
}

func cmdDockerRegistryList(x *call) error {
	d, err := getDocker(x)
	if err != nil {
		return err
	}
	if x.json {
		writeJSON(x.out, d.Registries)
		return nil
	}
	if len(d.Registries) == 0 {
		fmt.Fprintln(x.out, "Nenhum registro salvo. Adicionar: brpanel docker registry-add NOME --server HOST --user USUARIO --password-stdin")
		return nil
	}
	rows := [][]string{{"NOME", "SERVIDOR", "USUÁRIO", "APPS"}}
	for _, g := range d.Registries {
		rows = append(rows, []string{g.Name, g.Server, g.Username, fmt.Sprint(g.Used)})
	}
	table(x.out, rows)
	return nil
}

func cmdDockerRegistryAdd(x *call) error {
	server, user := strings.TrimSpace(x.s("server")), strings.TrimSpace(x.s("user"))
	if server == "" || user == "" {
		return usageErr(x.cmd, "informe --server e --user")
	}
	if !x.on("password-stdin") {
		return usageErr(x.cmd, "a senha não vai na linha de comando; envie pela entrada padrão e use --password-stdin")
	}
	line, _ := bufio.NewReader(x.in).ReadString('\n')
	pw := strings.TrimRight(line, "\r\n")
	if pw == "" {
		return usageErr(x.cmd, "a entrada padrão veio vazia: envie a senha ou token, por exemplo com printf '%s' 'token' | brpanel ...")
	}
	msg, _, err := x.c.act("POST", "/docker/registries", url.Values{"name": {x.pos[0]}, "server": {server}, "username": {user}, "password": {pw}})
	if err != nil {
		return err
	}
	x.ok(dash(msg))
	return nil
}

func cmdDockerRegistryRemove(x *call) error {
	d, err := getDocker(x)
	if err != nil {
		return err
	}
	for _, g := range d.Registries {
		if g.Name == x.pos[0] {
			msg, _, err := x.c.act("POST", fmt.Sprintf("/docker/registries/%d/delete", g.ID), nil)
			if err != nil {
				return err
			}
			x.ok(dash(msg))
			return nil
		}
	}
	return fail(fmt.Sprintf("registro %q não existe", x.pos[0]), "DICA: veja os registros com: brpanel docker registry-list")
}
