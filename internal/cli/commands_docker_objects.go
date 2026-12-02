package cli

import (
	"fmt"
	"net/url"
	"strings"
	"time"
)

func init() {
	handlers["docker ps"], handlers["docker images"], handlers["docker df"], handlers["docker prune"] =
		cmdDockerPS, cmdDockerImages, cmdDockerDF, cmdDockerPrune
}

func ports(l []DockerPort) string {
	var p []string
	for _, x := range l {
		s := fmt.Sprintf("%s:%d->%d/%s", dash(x.HostIP), x.HostPort, x.ContainerPort, x.Proto)
		if x.Public {
			s += " (PÚBLICA)"
		}
		p = append(p, s)
	}
	return dash(strings.Join(p, ", "))
}

func cmdDockerPS(x *call) error {
	path := "/api/docker/containers"
	if !x.on("all") {
		path += "?all=0"
	}
	var l []DockerContainer
	if err := x.c.getJSON(path, &l); err != nil {
		return err
	}
	if x.json {
		writeJSON(x.out, l)
		return nil
	}
	if len(l) == 0 {
		fmt.Fprintln(x.out, "Nenhum contêiner rodando. Para ver também os parados: brpanel docker ps --all")
		return nil
	}
	rows := [][]string{{"NOME", "IMAGEM", "ESTADO", "DONO", "PORTAS"}}
	for _, c := range l {
		owner := "-"
		if c.Managed {
			owner = c.Kind + " " + c.Owner
		}
		rows = append(rows, []string{c.Name, c.Image, c.State, owner, ports(c.Ports)})
	}
	table(x.out, rows)
	for _, c := range l {
		for _, p := range c.Ports {
			if p.Public {
				fmt.Fprintln(x.out, "AVISO: há portas abertas para a internet; o Docker ignora o firewall (UFW) para elas. Veja: brpanel docker ps --json")
				return nil
			}
		}
	}
	return nil
}

func cmdDockerImages(x *call) error {
	var l []DockerImage
	if err := x.c.getJSON("/api/docker/images", &l); err != nil {
		return err
	}
	if x.json {
		writeJSON(x.out, l)
		return nil
	}
	if len(l) == 0 {
		fmt.Fprintln(x.out, "Nenhuma imagem.")
		return nil
	}
	rows := [][]string{{"IMAGEM", "TAMANHO", "CRIADA", "EM USO", "NOTA"}}
	for _, i := range l {
		name := strings.Join(i.Tags, ", ")
		if name == "" {
			name = "<sem nome> " + i.ID
		}
		note := "-"
		switch {
		case i.Protected:
			note = "versão de app (usada para reverter)"
		case i.Dangling:
			note = "sem nome"
		}
		rows = append(rows, []string{name, humanBytes(i.Size), time.Unix(i.Created, 0).Format("02/01/2006"), fmt.Sprint(i.Containers), note})
	}
	table(x.out, rows)
	return nil
}

func cmdDockerDF(x *call) error {
	path := "/api/docker/df"
	if x.on("refresh") {
		path += "?refresh=1"
	}
	var d DockerDF
	if err := x.c.getJSON(path, &d); err != nil {
		return err
	}
	if x.json {
		writeJSON(x.out, d)
		return nil
	}
	last := "nunca"
	if d.LastPrune > 0 {
		last = time.Unix(d.LastPrune, 0).Format("02/01/2006 15:04") + " — " + d.LastPruneMessage
	}
	mode := map[string]string{"off": "desligada", "daily": "diária", "weekly": "semanal"}[d.PruneMode]
	rows := [][]string{
		{"imagens:", fmt.Sprintf("%s (%d)", humanBytes(d.Images), d.ImagesCount)},
		{"volumes:", fmt.Sprintf("%s (%d)", humanBytes(d.Volumes), d.VolumesCount)},
		{"cache de build:", humanBytes(d.BuildCache)},
		{"disco:", fmt.Sprintf("%s livres de %s", humanBytes(int64(d.DiskFree)), humanBytes(int64(d.DiskTotal)))},
		{"limpeza automática:", fmt.Sprintf("%s (o que tem mais de %d h)", dash(mode), d.PruneHours)},
		{"última limpeza:", last},
	}
	table(x.out, rows)
	return nil
}

func cmdDockerPrune(x *call) error {
	form := url.Values{}
	for flag, scope := range map[string]string{"images": "images", "cache": "cache", "containers": "containers", "all-images": "all-images", "volumes": "volumes"} {
		if x.on(flag) {
			form.Add("scope", scope)
		}
	}
	if len(form["scope"]) == 0 {
		return usageErr(x.cmd, "diga o que limpar: --images, --cache, --containers, --all-images e/ou --volumes")
	}
	if x.on("volumes") {
		form.Set("confirm", "1")
	}
	msg, _, err := x.c.act("POST", "/docker/prune", form)
	if err != nil {
		return err
	}
	x.ok(msg)
	return nil
}
