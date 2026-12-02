package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/viniciusdev772/br_panel/internal/cli"
	"github.com/viniciusdev772/br_panel/internal/deploy"
	"github.com/viniciusdev772/br_panel/internal/docker"
	"github.com/viniciusdev772/br_panel/internal/settings"
	"github.com/viniciusdev772/br_panel/internal/store"
	"github.com/viniciusdev772/br_panel/internal/validate"
)

// dockerOps holds the state of the background install job and the actions that touch the host
// (install, daemon.json, reload, metadata unit). The fields are replaced in tests so nothing
// real runs.
type dockerOps struct {
	mu      sync.Mutex
	running bool
	err     string

	daemonPath string      // daemon.json; "" = the Engine's default
	hasBinary  func() bool // is a docker binary on PATH (replaced in tests)
	dockerd    string      // dockerd used by `--validate`; "" = PATH
	install    func(ctx context.Context, log io.Writer) error
	reload     func(ctx context.Context, log io.Writer) error
	restart    func(ctx context.Context, log io.Writer) error
	metadata   func(ctx context.Context, log io.Writer, unitDir string, on bool) error
}

func (s *Server) initDockerOps() {
	s.dk.reload, s.dk.restart, s.dk.metadata = docker.Reload, docker.Restart, docker.SetBlockMetadata
	s.dk.hasBinary = func() bool { _, err := exec.LookPath("docker"); return err == nil }
	s.dk.install = func(ctx context.Context, log io.Writer) error {
		in := &docker.Installer{Log: log, Client: s.dep.Docker}
		return in.Install(ctx)
	}
}

func (s *Server) dockerInstallLog() string {
	return filepath.Join(s.cfg.DataDir, "logs", "docker-install.log")
}

func (s *Server) daemonApply(log io.Writer) docker.DaemonApply {
	return docker.DaemonApply{Path: s.dk.daemonPath, Dockerd: s.dk.dockerd, Log: log}
}

// dockerWarnings turns what the daemon reported into advice, in pt-BR.
func dockerWarnings(inf cli.DockerInfo) []string {
	var w []string
	switch {
	case !inf.Installed:
		w = append(w, "Docker não instalado: apps e bancos em contêiner ficam indisponíveis até a instalação (o resto do painel funciona normalmente).")
	case !inf.Running:
		w = append(w, "O Docker está instalado mas não responde no socket "+inf.Socket+". Tente: systemctl start docker")
	}
	if !inf.Running {
		return w
	}
	if inf.Version != "" && !docker.VersionAtLeast(inf.Version, fmt.Sprint(docker.RecommendedMajor)) {
		w = append(w, "Docker "+inf.Version+" é anterior ao 28: nele, portas publicadas só em 127.0.0.1 ainda podem ser alcançadas por máquinas da mesma rede. Atualize para o 28.3.3 ou mais novo antes de contar com esse isolamento.")
	} else if inf.Version != "" && !docker.VersionAtLeast(inf.Version, "28.3.3") {
		w = append(w, "Docker "+inf.Version+": recomendamos o 28.3.3 ou mais novo (correções de segurança nas regras de porta do firewall).")
	}
	if inf.Buildx == "" {
		w = append(w, "Falta o plugin buildx (docker-buildx-plugin): sem ele os builds usam o modo antigo, sem segredos de build.")
	}
	if inf.Compose == "" {
		w = append(w, "Falta o plugin compose (docker-compose-plugin): apps Docker Compose não vão funcionar.")
	}
	if !inf.LiveRestore {
		w = append(w, "live-restore está desligado: reiniciar o Docker derruba todos os contêineres. Ative em Configuração, no daemon.json.")
	}
	return w
}

// dockerInfo reads the state of the Engine. Nothing in it is secret.
func (s *Server) dockerInfo(ctx context.Context) cli.DockerInfo {
	set := s.settings()
	inf := cli.DockerInfo{Socket: set.DockerSocketPath(), BlockMetadata: set.DockerBlocksMetadata()}
	c := s.dep.Docker()

	inf.Installed = s.dk.hasBinary() || c.SocketExists()
	if _, err := c.Ping(ctx); err == nil {
		inf.Installed, inf.Running = true, true
		if v, err := c.Version(ctx); err == nil {
			inf.Version, inf.APIVersion = v.Version, v.APIVersion
		}
		if i, err := c.Info(ctx); err == nil {
			if inf.Version == "" {
				inf.Version = i.ServerVersion
			}
			inf.StorageDriver, inf.CgroupVersion, inf.LiveRestore = i.Driver, i.CgroupVersion, i.LiveRestoreEnabled
			inf.Containers, inf.ContainersRunning, inf.Images = i.Containers, i.ContainersRunning, i.Images
		}
		inf.Buildx, _ = c.BuildxVersion(ctx)
		inf.Compose, _ = c.ComposeVersion(ctx)
	}
	s.dk.mu.Lock()
	inf.Install.Running, inf.Install.Error = s.dk.running, s.dk.err
	s.dk.mu.Unlock()
	apps := s.store.List()
	for _, g := range s.store.ListRegistries() { // the password never leaves the store
		used := 0
		for _, a := range apps {
			if a.Docker.Registry == g.Name {
				used++
			}
		}
		inf.Registries = append(inf.Registries, cli.RegistryInfo{ID: g.ID, Name: g.Name, Server: g.Server, Username: g.Username, Used: used})
	}
	inf.Warnings = dockerWarnings(inf)
	return inf
}

func dockerCtx(r *http.Request) (context.Context, context.CancelFunc) {
	return context.WithTimeout(r.Context(), 20*time.Second)
}

func (s *Server) handleAPIDocker(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := dockerCtx(r)
	defer cancel()
	inf := s.dockerInfo(ctx)
	if r.URL.Query().Get("log") == "1" {
		inf.Install.Log = deploy.TailFile(s.dockerInstallLog(), 32<<10)
	}
	writeJSON(w, inf)
}

// dockerPreview is what the daemon.json card shows after "Ver mudanças".
type dockerPreview struct {
	Shown    bool
	Text     string
	Changes  []string
	Reload   []string
	Restart  []string
	Backup   string
	Mirror   bool
	Pool     bool
	PoolBase string
}

func (s *Server) renderDocker(w http.ResponseWriter, r *http.Request, p page) {
	ctx, cancel := dockerCtx(r)
	defer cancel()
	p.Title, p.Nav = "Docker", "docker"
	p.Docker = s.dockerInfo(ctx)
	if p.Docker.Running {
		p.WorldPorts, p.UFWActive = s.worldPorts(ctx)
	}
	p.Set = s.settings()
	if p.DockerTab == "" {
		p.DockerTab = "geral"
	}
	s.render(w, r, "docker", p)
}

func (s *Server) handleDocker(w http.ResponseWriter, r *http.Request) { s.renderDocker(w, r, page{}) }

func dockerDone(w http.ResponseWriter, r *http.Request, tab, msg string) {
	http.Redirect(w, r, "/docker?msg="+url.QueryEscape(msg)+"#"+tab, http.StatusSeeOther)
}

// handleDockerInstall starts the install in the background, or, when an Engine already answers,
// only reports what it has (the installer never touches an existing Docker).
func (s *Server) handleDockerInstall(w http.ResponseWriter, r *http.Request) {
	s.dk.mu.Lock()
	if s.dk.running {
		s.dk.mu.Unlock()
		dockerDone(w, r, "geral", "Falha: a instalação do Docker já está em andamento.")
		return
	}
	s.dk.running, s.dk.err = true, ""
	s.dk.mu.Unlock()
	existing := false
	{
		ctx, cancel := dockerCtx(r)
		existing = docker.CheckExisting(ctx, s.dep.Docker()).Present
		cancel()
	}
	go s.runDockerInstall()
	if existing {
		dockerDone(w, r, "geral", "Docker já presente: conferindo versão e plugins, sem instalar nem remover nada.")
		return
	}
	dockerDone(w, r, "geral", "Instalação do Docker iniciada; acompanhe o log abaixo.")
}

func (s *Server) runDockerInstall() {
	_ = os.MkdirAll(filepath.Dir(s.dockerInstallLog()), 0o750)
	lf, err := os.OpenFile(s.dockerInstallLog(), os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o640)
	if err == nil {
		defer lf.Close()
	}
	var log io.Writer = io.Discard
	if lf != nil {
		log = lf
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()
	fmt.Fprintln(log, "== Docker ==")
	ierr := err
	if ierr == nil {
		ierr = s.dk.install(ctx, log)
	}
	if ierr == nil {
		set := s.settings()
		if set.DockerBlocksMetadata() {
			if merr := s.dk.metadata(ctx, log, set.UnitDir, true); merr != nil {
				fmt.Fprintln(log, "Aviso: não consegui ativar o bloqueio do endereço de metadados:", merr)
			}
		}
		fmt.Fprintln(log, "\n== concluído ==")
	} else {
		fmt.Fprintln(log, "\nERRO:", ierr)
	}
	s.dk.mu.Lock()
	s.dk.running = false
	if ierr != nil {
		s.dk.err = ierr.Error()
	}
	s.dk.mu.Unlock()
	if ierr != nil {
		s.store.AddEvent("docker", "docker", "Falha ao instalar o Docker")
	} else {
		s.store.AddEvent("docker", "docker", "Docker pronto para uso")
	}
}

func (s *Server) handleDockerInstallLog(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = io.WriteString(w, deploy.TailFile(s.dockerInstallLog(), 32<<10))
}

// handleDockerSettings saves the docker_* settings from the Configuração tab.
func (s *Server) handleDockerSettings(w http.ResponseWriter, r *http.Request) {
	set := s.settings()
	v := func(k string) string { return strings.TrimSpace(r.PostFormValue(k)) }
	for k, dst := range map[string]*string{
		"docker_socket": &set.DockerSocket, "docker_keep_releases": &set.DockerKeepReleases, "docker_image_prefix": &set.DockerImagePrefix,
		"docker_health_timeout": &set.DockerHealthTimeout, "docker_drain_seconds": &set.DockerDrainSeconds, "docker_pids_limit": &set.DockerPidsLimit,
		"docker_max_builds": &set.DockerMaxBuilds, "docker_prune": &set.DockerPrune, "docker_prune_hours": &set.DockerPruneHours,
		"docker_host_subnet": &set.DockerHostSubnet,
	} {
		if r.PostForm.Has(k) {
			*dst = v(k)
		}
	}
	oldMeta := set.DockerBlockMetadata
	set.DockerBlockMetadata = ""
	if r.PostFormValue("docker_block_metadata") != "" {
		set.DockerBlockMetadata = "1"
	}
	err := settings.CheckDockerSocket(set.DockerSocketPath())
	if err == nil {
		err = settings.Validate(set)
	}
	if err == nil {
		err = s.applySettings(set)
	}
	if err != nil {
		w.WriteHeader(http.StatusUnprocessableEntity)
		s.renderDocker(w, r, page{DockerTab: "config", Error: err.Error()})
		return
	}
	msg := "Configurações do Docker salvas."
	if oldMeta != set.DockerBlockMetadata {
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		if merr := s.dk.metadata(ctx, io.Discard, set.UnitDir, set.DockerBlocksMetadata()); merr != nil {
			msg += " Aviso: não consegui aplicar o bloqueio do endereço de metadados agora (" + merr.Error() + ")."
		}
		cancel()
	}
	s.store.AddEvent("docker", "docker", "Configurações do Docker salvas")
	dockerDone(w, r, "config", msg)
}

// handleDockerDaemon previews, applies or restarts for the daemon.json merge.
func (s *Server) handleDockerDaemon(w http.ResponseWriter, r *http.Request) {
	action := r.PostFormValue("action")
	fail := func(msg string) {
		w.WriteHeader(http.StatusUnprocessableEntity)
		s.renderDocker(w, r, page{DockerTab: "config", Error: msg})
	}
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	if action == "restart" {
		if r.PostFormValue("confirm") == "" {
			fail("Confirme que quer reiniciar o Docker.")
			return
		}
		if err := s.dk.restart(ctx, io.Discard); err != nil {
			fail("Não consegui reiniciar o Docker: " + err.Error())
			return
		}
		s.store.AddEvent("docker", "docker", "Docker reiniciado pelo painel")
		dockerDone(w, r, "config", "Docker reiniciado.")
		return
	}
	if action != "preview" && action != "apply" {
		fail("Ação inválida.")
		return
	}
	d := s.daemonApply(io.Discard)
	cur, err := d.Read()
	if err != nil {
		fail("Não consegui ler o daemon.json: " + err.Error())
		return
	}
	opts := docker.DaemonOpts{Mirror: r.PostFormValue("mirror") != "", KeepGB: docker.KeepStorageGB("/var/lib")}
	pv := dockerPreview{Mirror: opts.Mirror}
	if r.PostFormValue("pool") != "" {
		if p, ok := docker.PickPool(docker.HostPrefixes()); ok {
			opts.Pool, pv.Pool, pv.PoolBase = p, true, p.String()
		}
	}
	merged, changes, err := docker.MergeDaemonConfig(cur, docker.WantedDaemonConfig(opts))
	if err != nil {
		fail(err.Error())
		return
	}
	pv.Shown, pv.Text, pv.Changes = true, string(merged), changes
	pv.Reload, pv.Restart = docker.ClassifyChanges(changes)
	if len(changes) == 0 {
		pv.Text = ""
		if action == "apply" {
			dockerDone(w, r, "config", "O daemon.json já tem tudo o que o painel queria: nada a mudar.")
			return
		}
		s.renderDocker(w, r, page{DockerTab: "config", Flash: "O daemon.json já tem tudo o que o painel queria: nada a mudar.", DockerPreview: pv})
		return
	}
	if action == "preview" {
		s.renderDocker(w, r, page{DockerTab: "config", DockerPreview: pv})
		return
	}
	var logb strings.Builder
	d.Log = &logb
	if _, err := d.Write(ctx, merged); err != nil {
		fail(err.Error())
		return
	}
	msg := "daemon.json atualizado (" + strings.Join(changes, ", ") + ")."
	if len(pv.Reload) > 0 {
		if err := s.dk.reload(ctx, io.Discard); err != nil {
			msg += " Aviso: não consegui recarregar o Docker: " + err.Error() + "."
		}
	}
	if len(pv.Restart) > 0 {
		msg += " Pendente até a próxima reinicialização do Docker: " + strings.Join(pv.Restart, ", ") + "."
	}
	s.store.AddEvent("docker", "docker", "daemon.json atualizado: "+strings.Join(changes, ", "))
	dockerDone(w, r, "config", msg)
}

// handleDockerRegistryAdd stores a registry login; the password is sealed by the store and is
// never echoed back, not even on errors.
func (s *Server) handleDockerRegistryAdd(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimSpace(r.PostFormValue("name"))
	server := strings.ToLower(strings.TrimSpace(r.PostFormValue("server")))
	user := strings.TrimSpace(r.PostFormValue("username"))
	pass := r.PostFormValue("password")
	fail := func(msg string) {
		w.WriteHeader(http.StatusUnprocessableEntity)
		s.renderDocker(w, r, page{DockerTab: "registros", Error: msg, Form: map[string]string{"name": name, "server": server, "username": user}})
	}
	if err := validate.RegistryName(name); err != nil {
		fail(err.Error())
		return
	}
	if err := validate.RegistryHost(server); err != nil {
		fail(err.Error())
		return
	}
	if user == "" || len(user) > 256 || strings.ContainsAny(user, "\r\n\x00") {
		fail("Informe o usuário do registro (até 256 caracteres, sem quebras de linha).")
		return
	}
	if pass == "" || len(pass) > 4096 || strings.ContainsAny(pass, "\r\n\x00") {
		fail("Informe a senha ou o token do registro (uma linha, até 4096 caracteres).")
		return
	}
	err := s.store.AddRegistry(store.Registry{Name: name, Server: server, Username: user, Password: pass})
	switch {
	case errors.Is(err, store.ErrExists):
		fail("Já existe um registro chamado " + name + ".")
		return
	case err != nil:
		fail("Não consegui salvar o registro: " + err.Error())
		return
	}
	s.store.AddEvent("docker", "docker", "Registro "+name+" ("+server+") adicionado")
	dockerDone(w, r, "registros", "Registro "+name+" salvo. A senha fica criptografada e não aparece mais.")
}

// handleDockerRegistryDelete removes a login unless an app still pulls with it.
func (s *Server) handleDockerRegistryDelete(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		dockerDone(w, r, "registros", "Falha: registro inválido.")
		return
	}
	name := ""
	for _, g := range s.store.ListRegistries() {
		if g.ID == id {
			name = g.Name
		}
	}
	if name == "" {
		dockerDone(w, r, "registros", "Falha: registro não encontrado.")
		return
	}
	var users []string
	for _, a := range s.store.List() {
		if a.Docker.Registry == name {
			users = append(users, a.Name)
		}
	}
	if len(users) > 0 {
		dockerDone(w, r, "registros", "Falha: o registro "+name+" é usado por "+strings.Join(users, ", ")+". Troque o registro desses apps antes de apagar.")
		return
	}
	if err := s.store.DeleteRegistry(name); err != nil {
		dockerDone(w, r, "registros", "Falha: "+err.Error())
		return
	}
	s.store.AddEvent("docker", "docker", "Registro "+name+" removido")
	dockerDone(w, r, "registros", "Registro "+name+" removido.")
}

// worldPorts lists what the daemon publishes on every interface (panel apps and anything else on
// the box), and whether ufw is active: then the red banner explains that ufw does not apply.
func (s *Server) worldPorts(ctx context.Context) ([]docker.WorldPort, bool) {
	dk := s.dep.Docker()
	if dk == nil {
		return nil, false
	}
	list, err := dk.ListContainers(ctx, docker.ListOpts{})
	if err != nil {
		return nil, false
	}
	ports := docker.WorldPorts(list)
	if len(ports) == 0 {
		return nil, false
	}
	cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	ufw := false
	if _, err := exec.LookPath("ufw"); err == nil {
		out, _ := exec.CommandContext(cctx, "ufw", "status").Output()
		ufw = strings.Contains(string(out), "Status: active")
	}
	return ports, ufw
}
