package server

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"os/exec"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/viniciusdev772/br_panel/internal/cli"
	"github.com/viniciusdev772/br_panel/internal/deploy"
	"github.com/viniciusdev772/br_panel/internal/docker"
	"github.com/viniciusdev772/br_panel/internal/execx"
)

// The management surface of the /docker page: containers, images, volumes, networks, disk usage,
// cleanup and the "open to the world" view. Everything the API returns is a whitelisted DTO (see
// cli/wire_dockerobjects.go): never the environment, command line or labels of a container.

// dockerIDRe is what an id or name in a route may look like before it is sent to the daemon
// (the docker package checks again).
var dockerIDRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$`)

// dockerAPI returns a client for a request, or answers 503 with a JSON error when the daemon is
// not there ("unknown", never an empty list).
func (s *Server) dockerAPI(w http.ResponseWriter, r *http.Request) (*docker.Client, context.Context, context.CancelFunc, bool) {
	ctx, cancel := dockerCtx(r)
	dk := s.dep.Docker()
	if _, err := dk.Ping(ctx); err != nil {
		cancel()
		writeJSONStatus(w, http.StatusServiceUnavailable, map[string]string{"error": "o Docker não está respondendo: " + err.Error()})
		return nil, nil, nil, false
	}
	return dk, ctx, cancel, true
}

func shortID(id string) string {
	id = strings.TrimPrefix(id, "sha256:")
	if len(id) > 12 {
		return id[:12]
	}
	return id
}

func isPublicIP(ip string) bool { return ip == "" || ip == "0.0.0.0" || ip == "::" || ip == "[::]" }

// portsOf turns the published ports of a container summary into DTOs (only ports that are
// actually published on the host).
func portsOf(l []docker.PortSummary) []cli.DockerPort {
	out := []cli.DockerPort{}
	for _, p := range l {
		if p.PublicPort == 0 {
			continue
		}
		out = append(out, cli.DockerPort{HostIP: p.IP, HostPort: p.PublicPort, ContainerPort: p.PrivatePort, Proto: p.Type, Public: isPublicIP(p.IP)})
	}
	return out
}

func containerDTO(c docker.ContainerSummary) cli.DockerContainer {
	kind := c.Labels["brpanel.kind"]
	managed := c.Labels["brpanel.managed"] == "1"
	if !managed {
		kind = ""
	}
	owner := c.Labels["brpanel.app"]
	if owner == "" {
		owner = c.Labels["brpanel.db"]
	}
	if !managed {
		owner = ""
	}
	return cli.DockerContainer{ID: shortID(c.ID), Name: c.Name(), Image: c.Image, State: c.State, Status: c.Status, Created: c.Created,
		Managed: managed, Kind: kind, Owner: owner, Ports: portsOf(c.Ports)}
}

func (s *Server) handleAPIContainers(w http.ResponseWriter, r *http.Request) {
	dk, ctx, cancel, ok := s.dockerAPI(w, r)
	if !ok {
		return
	}
	defer cancel()
	list, err := dk.ListContainers(ctx, docker.ListOpts{All: r.URL.Query().Get("all") != "0"})
	if err != nil {
		writeJSONStatus(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	docker.SortByName(list)
	out := make([]cli.DockerContainer, 0, len(list))
	for _, c := range list {
		out = append(out, containerDTO(c))
	}
	writeJSON(w, out)
}

func (s *Server) handleAPIImages(w http.ResponseWriter, r *http.Request) {
	dk, ctx, cancel, ok := s.dockerAPI(w, r)
	if !ok {
		return
	}
	defer cancel()
	list, err := dk.ListImages(ctx, nil)
	if err != nil {
		writeJSONStatus(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	// The listing leaves Containers at -1: count them from the containers.
	used, err := dk.ImagesInUse(ctx)
	if err != nil {
		writeJSONStatus(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	sort.Slice(list, func(a, b int) bool { return list[a].Created > list[b].Created })
	kept := s.dep.ImageKeeper()
	out := make([]cli.DockerImage, 0, len(list))
	for _, i := range list {
		tags := []string{}
		for _, t := range i.RepoTags {
			if t != "<none>:<none>" {
				tags = append(tags, t)
			}
		}
		out = append(out, cli.DockerImage{ID: shortID(i.ID), Tags: tags, Size: i.Size, Created: i.Created, Containers: used[i.ID],
			Dangling: len(tags) == 0, Protected: kept(i)})
	}
	writeJSON(w, out)
}

func (s *Server) handleAPIVolumes(w http.ResponseWriter, r *http.Request) {
	dk, ctx, cancel, ok := s.dockerAPI(w, r)
	if !ok {
		return
	}
	defer cancel()
	list, err := dk.ListVolumes(ctx, nil)
	if err != nil {
		writeJSONStatus(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	usage := map[string]int64{}
	refs := map[string]int64{}
	if df, err := dk.DiskUsage(ctx, false); err == nil { // cached: a page refresh never walks the disk
		for _, v := range df.Volumes {
			if v.UsageData != nil {
				usage[v.Name], refs[v.Name] = v.UsageData.Size, v.UsageData.RefCount
			}
		}
	}
	out := make([]cli.DockerVolume, 0, len(list))
	for _, v := range list {
		size := int64(-1)
		if n, ok := usage[v.Name]; ok && n >= 0 {
			size = n
		}
		owner := v.Labels["brpanel.app"]
		if owner == "" {
			if p := v.Labels["com.docker.compose.project"]; strings.HasPrefix(p, "brp-") {
				owner = strings.TrimPrefix(p, "brp-")
			}
		}
		out = append(out, cli.DockerVolume{Name: v.Name, Driver: v.Driver, Size: size, Created: v.CreatedAt, Owner: owner, InUse: refs[v.Name] > 0})
	}
	sort.Slice(out, func(a, b int) bool { return out[a].Name < out[b].Name })
	writeJSON(w, out)
}

func (s *Server) handleAPINetworks(w http.ResponseWriter, r *http.Request) {
	dk, ctx, cancel, ok := s.dockerAPI(w, r)
	if !ok {
		return
	}
	defer cancel()
	list, err := dk.ListNetworks(ctx, nil)
	if err != nil {
		writeJSONStatus(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	out := make([]cli.DockerNetwork, 0, len(list))
	for _, n := range list {
		subnet := ""
		if len(n.IPAM.Config) > 0 {
			subnet = n.IPAM.Config[0].Subnet
		}
		out = append(out, cli.DockerNetwork{ID: shortID(n.ID), Name: n.Name, Driver: n.Driver, Subnet: subnet, Internal: n.Internal,
			Containers: len(n.Containers), Managed: n.Labels["brpanel.managed"] == "1"})
	}
	sort.Slice(out, func(a, b int) bool { return out[a].Name < out[b].Name })
	writeJSON(w, out)
}

func (s *Server) handleAPIDockerDF(w http.ResponseWriter, r *http.Request) {
	dk, ctx, cancel, ok := s.dockerAPI(w, r)
	if !ok {
		return
	}
	defer cancel()
	// The cache lives 60 s inside the client; only the button asks for a fresh read.
	df, err := dk.DiskUsage(ctx, r.URL.Query().Get("refresh") == "1")
	if err != nil {
		writeJSONStatus(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	set := s.settings()
	out := cli.DockerDF{Images: df.ImagesSize(), ImagesCount: len(df.Images), Volumes: df.VolumesSize(), VolumesCount: len(df.Volumes),
		BuildCache: df.BuildCacheSize(), BuildCacheCount: len(df.BuildCache), Layers: df.LayersSize,
		PruneMode: set.DockerPruneMode(), PruneHours: set.DockerPruneHoursN()}
	root := "/var/lib/docker"
	if info, err := dk.Info(ctx); err == nil && info.DockerRootDir != "" {
		root = info.DockerRootDir
	}
	out.DiskFree, out.DiskTotal = docker.DiskFree(root)
	if ev, ok := s.store.LastEvent("docker", "prune"); ok {
		out.LastPrune, out.LastPruneMessage = ev.TS.Unix(), ev.Message
	}
	writeJSON(w, out)
}

// ufwStatus probes the host firewall: "ativo", "inativo", "ausente" (not installed) or
// "desconhecido".
func ufwStatus(ctx context.Context) string {
	if _, err := exec.LookPath("ufw"); err != nil {
		return "ausente"
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var out bytes.Buffer
	if err := execx.RunOpts(ctx, &bytes.Buffer{}, execx.Opts{Capture: &out}, "ufw", "status"); err != nil {
		return "desconhecido"
	}
	switch {
	case strings.Contains(out.String(), "Status: active"):
		return "ativo"
	case strings.Contains(out.String(), "Status: inactive"):
		return "inativo"
	}
	return "desconhecido"
}

// exposure lists every running container, the panel's or not, that publishes a port on all
// interfaces.
func (s *Server) exposure(ctx context.Context, dk *docker.Client) (cli.DockerExposure, error) {
	list, err := dk.ListContainers(ctx, docker.ListOpts{})
	if err != nil {
		return cli.DockerExposure{}, err
	}
	docker.SortByName(list)
	out := cli.DockerExposure{Ports: []cli.DockerExposed{}}
	seen := map[string]bool{}
	for _, c := range list {
		dto := containerDTO(c)
		for _, p := range dto.Ports {
			if !p.Public {
				continue
			}
			key := dto.Name + "/" + p.Proto + "/" + strconv.Itoa(p.HostPort)
			if seen[key] { // 0.0.0.0 and :: are the same port for the owner
				continue
			}
			seen[key] = true
			src := "outro"
			if dto.Managed {
				src = "painel"
			}
			out.Ports = append(out.Ports, cli.DockerExposed{Container: dto.Name, Source: src, Owner: dto.Owner, Port: p})
		}
	}
	out.UFW = s.dk.ufw(ctx)
	if len(out.Ports) > 0 {
		out.Warning = "Estas portas respondem para a internet inteira. O Docker as publica direto no firewall (iptables) e ignora as regras do UFW: " +
			"para restringir, feche a porta no próprio contêiner (publique só em 127.0.0.1) ou use a cadeia DOCKER-USER."
		if out.UFW == "ativo" {
			out.Warning += " O UFW está ativo, mas não protege estas portas."
		}
	}
	return out, nil
}

func (s *Server) handleAPIDockerExposure(w http.ResponseWriter, r *http.Request) {
	dk, ctx, cancel, ok := s.dockerAPI(w, r)
	if !ok {
		return
	}
	defer cancel()
	ex, err := s.exposure(ctx, dk)
	if err != nil {
		writeJSONStatus(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, ex)
}

// dockerTabFor maps an object kind of the routes to the tab that shows it.
var dockerTabFor = map[string]string{"containers": "conteineres", "images": "imagens", "volumes": "volumes", "networks": "redes"}

// handleDockerObject removes, stops or starts one Docker object by id. Objects that belong to an
// app or database of the panel are refused: they are managed from the app's own page, where the
// panel keeps its records in step.
func (s *Server) handleDockerObject(w http.ResponseWriter, r *http.Request) {
	kind, id, action := r.PathValue("kind"), r.PathValue("id"), r.PathValue("action")
	tab, known := dockerTabFor[kind]
	if !known || !dockerIDRe.MatchString(id) {
		http.NotFound(w, r)
		return
	}
	switch action {
	case "remove":
	case "stop", "start":
		if kind != "containers" {
			http.NotFound(w, r)
			return
		}
	default:
		http.NotFound(w, r)
		return
	}
	done := func(msg string) { dockerDone(w, r, tab, msg) }
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	dk := s.dep.Docker()
	var err error
	label := ""
	switch kind {
	case "containers":
		var info docker.ContainerInfo
		if info, err = dk.InspectContainer(ctx, id); err != nil {
			break
		}
		label = info.ContainerName()
		if info.Config.Labels["brpanel.managed"] == "1" {
			done("Falha: o contêiner " + label + " pertence a um app ou banco do painel. Gerencie pela página dele.")
			return
		}
		switch action {
		case "remove":
			err = dk.RemoveContainer(ctx, id, false, false)
		case "stop":
			err = dk.StopContainer(ctx, id, 10)
		case "start":
			err = dk.StartContainer(ctx, id)
		}
	case "images":
		var info docker.ImageInfo
		if info, err = dk.InspectImage(ctx, id); err != nil {
			break
		}
		label = shortID(info.ID)
		for _, t := range info.RepoTags {
			if strings.HasPrefix(t, docker.ReservedRepo) {
				done("Falha: " + t + " é uma versão de app (usada para reverter). Apague pela aba Versões do app.")
				return
			}
		}
		if len(info.RepoTags) > 0 {
			label = info.RepoTags[0]
		}
		if s.dep.ImageKeeper()(docker.ImageSummary{ID: info.ID, RepoTags: info.RepoTags}) {
			done("Falha: a imagem " + label + " é usada por uma versão guardada de um app (para reverter sem baixar de novo). Ela sai quando a versão sair, pela aba Versões do app.")
			return
		}
		_, err = dk.RemoveImage(ctx, id, false)
	case "volumes":
		var info docker.VolumeInfo
		if info, err = dk.InspectVolume(ctx, id); err != nil {
			break
		}
		label = info.Name
		if docker.OwnedVolume(info) {
			done("Falha: o volume " + label + " pertence a um app do painel. Ele some junto com o app.")
			return
		}
		err = dk.RemoveVolume(ctx, id, false)
	case "networks":
		var info docker.NetworkInfo
		if info, err = dk.InspectNetwork(ctx, id); err != nil {
			break
		}
		label = info.Name
		if info.Labels["brpanel.managed"] == "1" || info.Name == "bridge" || info.Name == "host" || info.Name == "none" {
			done("Falha: a rede " + label + " é do painel ou do próprio Docker e não pode ser removida por aqui.")
			return
		}
		err = dk.RemoveNetwork(ctx, id)
	}
	if err != nil {
		switch {
		case docker.IsNotFound(err):
			done("Falha: objeto não encontrado (já foi removido?).")
		case docker.IsConflict(err):
			done("Falha: " + label + " está em uso e não pode ser removido agora.")
		default:
			done("Falha: " + err.Error())
		}
		return
	}
	// "Rede x removida", "Contêiner x parado": the noun's gender decides the ending.
	noun := map[string]string{"containers": "Contêiner", "images": "Imagem", "volumes": "Volume", "networks": "Rede"}[kind]
	verb := map[string]string{"remove": "removido", "stop": "parado", "start": "iniciado"}[action]
	if kind == "images" || kind == "networks" {
		verb = strings.TrimSuffix(verb, "o") + "a"
	}
	s.store.AddEvent("docker", "docker", noun+" "+label+" "+verb)
	done(noun + " " + label + " " + verb + ".")
}

// pruneSpecFromScopes reads the scope values of the prune form. "all" is every safe scope plus
// unused images; volumes only when named and confirmed.
func pruneSpecFromScopes(scopes []string, confirmed bool) (docker.PruneSpec, string) {
	var spec docker.PruneSpec
	for _, sc := range scopes {
		switch sc {
		case "images":
			spec.Images = true
		case "all-images":
			spec.Images, spec.AllImages = true, true
		case "cache":
			spec.BuildCache = true
		case "containers":
			spec.Containers = true
		case "volumes":
			if !confirmed {
				return spec, "Falha: apagar volumes perde dados; confirme a limpeza de volumes."
			}
			spec.Volumes = true
		case "all":
			spec.Images, spec.AllImages, spec.BuildCache, spec.Containers = true, true, true, true
		default:
			return spec, "Falha: escolha o que limpar (imagens, cache, contêineres, volumes)."
		}
	}
	if !spec.Images && !spec.BuildCache && !spec.Containers && !spec.Volumes {
		return spec, "Falha: escolha o que limpar (imagens, cache, contêineres, volumes)."
	}
	return spec, ""
}

// handleDockerPrune cleans Docker on demand: panel-side and with the panel's protections (release
// images, the active containers, the volumes of apps).
func (s *Server) handleDockerPrune(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		dockerDone(w, r, "limpeza", "Falha: formulário inválido.")
		return
	}
	spec, msg := pruneSpecFromScopes(r.PostForm["scope"], r.PostFormValue("confirm") != "")
	if msg != "" {
		dockerDone(w, r, "limpeza", msg)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Minute)
	defer cancel()
	if _, err := s.dep.Docker().Ping(ctx); err != nil {
		dockerDone(w, r, "limpeza", "Falha: o Docker não está respondendo.")
		return
	}
	res, err := s.dep.PruneDocker(ctx, spec, nil)
	if err != nil {
		if errors.Is(err, deploy.ErrDockerBusy) {
			dockerDone(w, r, "limpeza", "Aguarde: "+err.Error()+".")
			return
		}
		dockerDone(w, r, "limpeza", "Falha: "+err.Error())
		return
	}
	s.store.AddEventT("", "info", "docker", "prune", "Limpeza manual do Docker: "+res.Summary())
	out := "Limpeza concluída: " + res.Summary() + "."
	if len(res.Notes) > 0 {
		out += " " + strings.Join(res.Notes[:min(len(res.Notes), 3)], "; ") + "."
	}
	dockerDone(w, r, "limpeza", out)
}
