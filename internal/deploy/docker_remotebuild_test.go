package deploy

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/viniciusdev772/br_panel/internal/agent"
	"github.com/viniciusdev772/br_panel/internal/docker"
	"github.com/viniciusdev772/br_panel/internal/docker/dockertest"
	"github.com/viniciusdev772/br_panel/internal/node"
	"github.com/viniciusdev772/br_panel/internal/settings"
	"github.com/viniciusdev772/br_panel/internal/store"
)

// farRig is a second server with everything real except the daemon and the docker CLI: its agent
// serves a fake Engine, runs git for real (as the test's user), and its `docker` is a script that
// records argv, the environment and the DOCKER_CONFIG of every call.
type farRig struct {
	*dockerRig
	far    *dockertest.Server
	srv2   *otherServer
	calls  string
	remote *node.Remote
	notes  *installNote
}

type installNote struct{ ran bool }

func newFarRig(t *testing.T) *farRig {
	t.Helper()
	hasGit(t)
	r := &farRig{dockerRig: newDockerRig(t), far: dockertest.New(t), srv2: &otherServer{}, calls: t.TempDir(), notes: &installNote{}}
	r.far.AddRemoteImage("nginx:alpine", dockertest.ImageSpec{ExposedPorts: []string{"80/tcp"}})
	orig := r.d.Settings
	r.d.Settings = func() settings.Settings { s := orig(); s.AppUser = "brapp"; return s }
	r.d.gitProtocols = "file:https:ssh"
	r.d.dk.diskFree = func(string) (int64, int64) { return 100 << 30, 200 << 30 }

	bin := filepath.Join(t.TempDir(), "docker")
	script := `#!/bin/sh
d='` + r.calls + `'
n=$(ls "$d" | grep -c '^argv-')
printf '%s\n' "$@" > "$d/argv-$n"
env > "$d/env-$n"
if [ -f "$DOCKER_CONFIG/config.json" ]; then cp "$DOCKER_CONFIG/config.json" "$d/cfg-$n"; echo "$DOCKER_CONFIG" > "$d/cfgdir-$n"; fi
case "$*" in
  *"buildx version"*) echo "github.com/docker/buildx v0.39.0 abc" ;;
  *"--progress=plain"*) echo "#1 [internal] load build definition"; echo "token is $NPM_TOKEN" ;;
esac
exit 0
`
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	set := r.d.Settings()
	h := agent.Handler(r.srv2, agent.Policy{
		Roots: []string{r.d.DataDir, set.UnitDir}, DockerSocket: r.far.Sock, DockerBin: bin,
		ProbeDial: func(ctx context.Context, network, addr string) (net.Conn, error) {
			return r.d.dk.dial(ctx, network, addr)
		},
		DockerInstall: func(_ context.Context, log io.Writer) error {
			r.notes.ran = true
			_, _ = log.Write([]byte("instalando o Docker\n"))
			return nil
		},
	})
	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)
	dial := func(ctx context.Context) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", ts.Listener.Addr().String())
	}
	r.remote = node.NewRemote("srv2", dial)
	pool := &docker.Pool{Dialer: func(string) func(context.Context) (net.Conn, error) {
		return func(ctx context.Context) (net.Conn, error) { return r.remote.DialAgent(ctx) }
	}}
	r.d.Servers = func(string) node.Node { return r.remote }
	r.d.DockerAt = pool.Get
	now := time.Now()
	if err := r.st.AddNode(store.Node{Name: "srv2", CertFP: "fp", Created: now, LastSeen: now}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.st.AssignWGIP("srv2"); err != nil {
		t.Fatal(err)
	}
	if err := r.st.SetNodeWGKey("srv2", "chave"); err != nil {
		t.Fatal(err)
	}
	return r
}

func (r *farRig) createFar(t *testing.T, a store.App) store.App {
	a.Node = "srv2"
	return r.create(t, a)
}

// builds returns the argv and the index of each docker call that was a build.
func (r *farRig) builds(t *testing.T) (argvs [][]string, idx []int) {
	t.Helper()
	for n := 0; ; n++ {
		a, err := os.ReadFile(filepath.Join(r.calls, "argv-"+strconv.Itoa(n)))
		if err != nil {
			return
		}
		if strings.Contains(string(a), "--progress=plain") {
			argvs = append(argvs, strings.Split(strings.TrimSuffix(string(a), "\n"), "\n"))
			idx = append(idx, n)
		}
	}
}

func (r *farRig) file(t *testing.T, kind string, n int) string {
	t.Helper()
	b, _ := os.ReadFile(filepath.Join(r.calls, kind+"-"+strconv.Itoa(n)))
	return string(b)
}

// A Dockerfile app on another server is cloned there, built there (the CLI of that server, from
// the checkout there), and run there; the secrets go only to the environment of the build, and
// the panel's own Docker and CLI are never used.
func TestRemoteDockerfileBuildEndToEnd(t *testing.T) {
	t.Setenv("DOCKER_HOST", "tcp://evil.example.com:2375")
	r := newFarRig(t)
	repo := gitRepo(t, map[string]string{"Dockerfile": "FROM mirror.gcr.io/library/alpine:3.20\nCMD [\"httpd\",\"-f\"]\n"}, nil)
	r.far.AddImage("brpanel/web:r1", dockertest.ImageSpec{ExposedPorts: []string{"80/tcp"}})
	r.createFar(t, dockerfileApp(repo))

	log, err := r.deploy(t, "web")
	if err != nil {
		t.Fatalf("deploy: %v\n%s", err, log)
	}
	if names := r.far.ContainerNames(); len(names) != 1 || names[0] != "brp-web-r1-0" {
		t.Fatalf("contêineres no servidor remoto: %v\n%s", names, log)
	}
	if len(r.srv.ContainerNames()) != 0 || len(r.srv.CallsTo("POST /containers/create")) != 0 {
		t.Fatal("o Docker deste servidor não pode ser tocado")
	}
	// the checkout was made by git on that server, as the apps' user
	cloned := false
	for _, c := range r.srv2.execs {
		if c.Name == "git" && len(c.Args) > 0 && c.Args[0] == "clone" && c.User == "brapp" {
			cloned = true
		}
	}
	if !cloned {
		t.Errorf("o git deve rodar no servidor remoto, como o usuário das apps: %+v", r.srv2.execs)
	}
	src := r.d.Paths.SrcDir("web")
	if _, err := os.Stat(filepath.Join(src, "Dockerfile")); err != nil {
		t.Errorf("o código deve estar no checkout do servidor remoto: %v", err)
	}
	argvs, idx := r.builds(t)
	if len(argvs) != 1 {
		t.Fatalf("%d builds, quero 1\n%s", len(argvs), log)
	}
	argv := strings.Join(argvs[0], " ")
	for _, want := range []string{"buildx build", "-t brpanel/web:r1", "-f " + filepath.Join(src, "Dockerfile"), "--build-arg NODE_ENV=production",
		"--secret id=NPM_TOKEN,env=NPM_TOKEN", "--label brpanel.app=web", "--label brpanel.release=1"} {
		if !strings.Contains(argv, want) {
			t.Errorf("argv sem %q: %s", want, argv)
		}
	}
	if strings.HasSuffix(argv, "-- "+src) || !strings.HasSuffix(argv, "-- .") {
		t.Errorf("o contexto é a pasta do checkout (cwd do comando): %s", argv)
	}
	if strings.Contains(argv, "abc12345-segredo") {
		t.Errorf("o valor do segredo foi parar no argv: %s", argv)
	}
	env := r.file(t, "env", idx[0])
	if !strings.Contains(env, "NPM_TOKEN=abc12345-segredo") {
		t.Error("o segredo chega ao CLI pelo ambiente")
	}
	if strings.Contains(env, "evil.example.com") || !strings.Contains(env, "DOCKER_HOST=unix://"+r.far.Sock) {
		t.Errorf("o CLI usa o socket do servidor remoto, não o DOCKER_HOST herdado:\n%s", env)
	}
	if strings.Contains(log, "abc12345-segredo") || !strings.Contains(log, "token is ***") {
		t.Errorf("o log do deploy não pode ter o segredo:\n%s", log)
	}
	rel, ok := r.st.ActiveRelease("web")
	if !ok || rel.Image != "brpanel/web:r1" || rel.Commit == "" {
		t.Fatalf("release = %+v", rel)
	}
	// the publish: private address, the vhost points there
	create := r.far.CallsTo("POST /containers/create")
	if len(create) != 1 || !strings.Contains(string(create[0].Body), `"HostIp":"10.77.0.2"`) {
		t.Fatalf("create: %s", create[len(create)-1].Body)
	}
	// firewall and MTU: the rule of the metadata block and the network MTU
	wroteUnit, enabled := false, false
	for _, c := range r.srv2.calls {
		wroteUnit = wroteUnit || strings.HasPrefix(c, "write ") && strings.HasSuffix(c, docker.MetadataUnitName)
		enabled = enabled || c == "systemctl enable --now "+docker.MetadataUnitName
	}
	if !wroteUnit || !enabled {
		t.Errorf("o servidor remoto deve ganhar a regra DOCKER-USER dos metadados: %v", r.srv2.calls)
	}
	nets := r.far.CallsTo("POST /networks/create")
	if len(nets) == 0 || !strings.Contains(string(nets[0].Body), `"com.docker.network.driver.mtu":"1420"`) {
		t.Errorf("a rede do app deve nascer com MTU 1420: %v", nets)
	}
}

// The registry credential of a private base image reaches only the throw-away DOCKER_CONFIG of
// the build on that server (0600, gone afterwards), never argv or the log.
func TestRemoteBuildRegistryCredentialStaysInTheThrowAwayConfig(t *testing.T) {
	r := newFarRig(t)
	if err := r.st.AddRegistry(store.Registry{Name: "ghcr", Server: "ghcr.io", Username: "eu", Password: "senha-de-exemplo"}); err != nil {
		t.Fatal(err)
	}
	repo := gitRepo(t, map[string]string{"Dockerfile": "FROM ghcr.io/acme/base:1\n"}, nil)
	r.far.AddImage("brpanel/web:r1", dockertest.ImageSpec{ExposedPorts: []string{"80/tcp"}})
	a := dockerfileApp(repo)
	a.Docker.Registry, a.Docker.BuildSecrets, a.Docker.BuildArgs = "ghcr", nil, ""
	r.createFar(t, a)
	log, err := r.deploy(t, "web")
	if err != nil {
		t.Fatalf("deploy: %v\n%s", err, log)
	}
	argvs, idx := r.builds(t)
	if len(argvs) != 1 {
		t.Fatalf("builds: %v", argvs)
	}
	cfg := r.file(t, "cfg", idx[0])
	if !strings.Contains(cfg, "ghcr.io") || !strings.Contains(cfg, "auth") {
		t.Errorf("o registro escolhido deve estar no config do build: %q", cfg)
	}
	if strings.Contains(strings.Join(argvs[0], " "), "senha-de-exemplo") || strings.Contains(log, "senha-de-exemplo") {
		t.Error("a senha do registro não pode aparecer em argv nem no log")
	}
	if dir := strings.TrimSpace(r.file(t, "cfgdir", idx[0])); dir == "" {
		t.Error("sem DOCKER_CONFIG")
	} else if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("o DOCKER_CONFIG descartável deve sumir: %v", err)
	}
}

// The automatic source: the Dockerfile is generated by the agent in the checkout there, and what
// was detected is saved on the app.
func TestRemoteAutoBuild(t *testing.T) {
	r := newFarRig(t)
	repo := gitRepo(t, map[string]string{"index.html": "<h1>oi</h1>"}, nil)
	r.far.AddImage("brpanel/site:r1", dockertest.ImageSpec{ExposedPorts: []string{"80/tcp"}})
	r.createFar(t, store.App{Name: "site", Repo: repo, Branch: "main", Port: 3200, Docker: store.DockerSpec{Source: "auto", ContainerPort: 80}})
	log, err := r.deploy(t, "site")
	if err != nil {
		t.Fatalf("deploy: %v\n%s", err, log)
	}
	if b, err := os.ReadFile(filepath.Join(r.d.Paths.SrcDir("site"), "Dockerfile.brpanel")); err != nil || !strings.Contains(string(b), "FROM") {
		t.Errorf("Dockerfile gerado no servidor remoto: %v", err)
	}
	if !strings.Contains(log, "Dockerfile gerado para") {
		t.Errorf("o log diz o que foi detectado:\n%s", log)
	}
	a, _ := r.st.Get("site")
	if a.Kind == "" {
		t.Error("o tipo detectado deve ser guardado")
	}
	argvs, _ := r.builds(t)
	if len(argvs) != 1 || !strings.Contains(strings.Join(argvs[0], " "), "Dockerfile.brpanel") {
		t.Errorf("build: %v", argvs)
	}
}

// A repository that tries to read host files through links is refused by the agent, before any
// build; nothing starts.
func TestRemoteBuildRefusesHostileCheckout(t *testing.T) {
	r := newFarRig(t)
	repo := gitRepo(t, map[string]string{"Outro": "x"}, map[string]string{"Dockerfile": "/etc/passwd"})
	r.createFar(t, dockerfileApp(repo))
	log, err := r.deploy(t, "web")
	if err == nil {
		t.Fatalf("Dockerfile que é link para o host deveria falhar\n%s", log)
	}
	if argvs, _ := r.builds(t); len(argvs) != 0 {
		t.Errorf("nenhum build deveria rodar: %v", argvs)
	}
	if len(r.far.ContainerNames()) != 0 {
		t.Error("nada deveria subir")
	}
}

// Extra TCP/UDP ports on another server: published on the private network address (the default)
// or on every interface when the app asked for it, never anywhere else.
func TestRemotePublishedPorts(t *testing.T) {
	r := newFarRig(t)
	r.createFar(t, store.App{Name: "game", Port: 3400, Docker: store.DockerSpec{Publish: []store.PublishedPort{
		{Host: 9000, Container: 9000},
		{Host: 9001, Container: 9001, Proto: "udp", HostIP: "0.0.0.0"},
	}}})
	log, err := r.deploy(t, "game")
	if err != nil {
		t.Fatalf("deploy: %v\n%s", err, log)
	}
	body := string(r.far.CallsTo("POST /containers/create")[0].Body)
	for _, want := range []string{`"9000/tcp":[{"HostIp":"10.77.0.2","HostPort":"9000"}]`, `"9001/udp":[{"HostIp":"0.0.0.0","HostPort":"9001"}]`} {
		if !strings.Contains(body, want) {
			t.Errorf("create sem %s:\n%s", want, body)
		}
	}
	if !strings.Contains(log, "rede privada") || !strings.Contains(log, "aberta para o mundo") {
		t.Errorf("o log diz onde cada porta foi publicada:\n%s", log)
	}
}

// ${{db.VAR}} in a container app on another server resolves to the database's address in the
// private network; a database of the panel's own server is refused with the reason.
func TestRemoteDockerDatabaseReferences(t *testing.T) {
	r := newFarRig(t)
	if err := r.st.CreateDatabase(store.Database{Name: "pg", Kind: "postgres", Port: 5433, Username: "u", Password: "pw", DBName: "app", Node: "srv2"}); err != nil {
		t.Fatal(err)
	}
	if err := r.st.CreateDatabase(store.Database{Name: "local-pg", Kind: "postgres", Port: 5434, Username: "u", Password: "pw", DBName: "app"}); err != nil {
		t.Fatal(err)
	}
	r.createFar(t, store.App{Name: "api", Port: 3500, Env: "DATABASE_URL=${{pg.URL}}\nOUTRA=1"})
	log, err := r.deploy(t, "api")
	if err != nil {
		t.Fatalf("deploy: %v\n%s", err, log)
	}
	body := string(r.far.CallsTo("POST /containers/create")[0].Body)
	if !strings.Contains(body, "10.77.0.2:5433") || strings.Contains(body, "${{") || strings.Contains(body, "127.0.0.1:5433") {
		t.Errorf("a referência deve virar o endereço do banco na rede privada:\n%s", body)
	}
	// a database of the panel's own server is reached at the panel's address of the private network
	// (dbengine.ExposeOnHub opens it at deploy time)
	bad := withNode(store.App{Name: "x", Env: "DB=${{local-pg.URL}}"})
	if err := r.d.CheckRemoteDocker(bad); err != nil {
		t.Errorf("banco do servidor principal: %v", err)
	}
	bad.Env = "DB=${{nao-existe.URL}}"
	if r.d.CheckRemoteDocker(bad) == nil {
		t.Error("banco inexistente deveria ser recusado")
	}
}

// Moving a Docker app between servers is a publish on the destination (pull or build there),
// the vhost switched, and the containers of the origin removed afterwards.
func TestMoveDockerAppBetweenServers(t *testing.T) {
	r := newFarRig(t)
	r.create(t, store.App{Name: "loja", Port: 3600, Domain: "loja.example.com"})
	if log, err := r.deploy(t, "loja"); err != nil {
		t.Fatalf("deploy local: %v\n%s", err, log)
	}
	if names := r.srv.ContainerNames(); len(names) != 1 {
		t.Fatalf("local: %v", names)
	}
	move := func(to string) error {
		done := make(chan error, 1)
		if err := r.d.Move("loja", to, func(err error) { done <- err }); err != nil {
			return err
		}
		select {
		case err := <-done:
			return err
		case <-time.After(60 * time.Second):
			t.Fatal("a mudança não terminou")
			return nil
		}
	}
	if err := move("srv2"); err != nil {
		t.Fatalf("mover para srv2: %v", err)
	}
	if a, _ := r.st.Get("loja"); a.Node != "srv2" {
		t.Fatalf("node = %q", a.Node)
	}
	if names := r.far.ContainerNames(); len(names) != 1 {
		t.Fatalf("destino: %v", names)
	}
	if names := r.srv.ContainerNames(); len(names) != 0 {
		t.Fatalf("a origem deve ficar sem contêineres: %v", names)
	}
	vh, _ := os.ReadFile(filepath.Join(r.d.Settings().NginxDir, "brpanel-loja.conf"))
	if !strings.Contains(string(vh), "10.77.0.2:") {
		t.Errorf("o vhost deve apontar para o servidor novo:\n%s", vh)
	}
	if err := move(""); err != nil {
		t.Fatalf("voltar: %v", err)
	}
	if names := r.srv.ContainerNames(); len(names) != 1 {
		t.Fatalf("de volta ao servidor principal: %v", names)
	}
	if names := r.far.ContainerNames(); len(names) != 0 {
		t.Fatalf("o remoto deve ficar vazio: %v", names)
	}
	if a, _ := r.st.Get("loja"); a.Node != "" {
		t.Errorf("node = %q", a.Node)
	}
	// a folder of its own goes along (volumes_remote.go): the move is no longer refused
	if _, err := r.st.AddMount(store.Mount{App: "loja", Name: "dados", Kind: store.MountVolume, Target: "/data"}); err != nil {
		t.Fatal(err)
	}
	if err := r.d.CheckMove(mustApp(t, r.st, "loja"), "srv2"); err != nil {
		t.Errorf("com pasta guardada: %v", err)
	}
}

// A move that fails on the destination leaves the app where it was.
func TestMoveDockerAppFailsOnDestination(t *testing.T) {
	r := newFarRig(t)
	r.create(t, store.App{Name: "loja", Port: 3610, Domain: "loja.example.com"})
	if log, err := r.deploy(t, "loja"); err != nil {
		t.Fatalf("%v\n%s", err, log)
	}
	r.far.FailNext("POST /containers/create", 500, "sem espaço")
	done := make(chan error, 1)
	if err := r.d.Move("loja", "srv2", func(err error) { done <- err }); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err == nil {
		t.Fatal("a mudança deveria falhar")
	}
	if a, _ := r.st.Get("loja"); a.Node != "" {
		t.Errorf("a app deve continuar no servidor principal: %q", a.Node)
	}
	if len(r.srv.ContainerNames()) != 1 || len(r.far.ContainerNames()) != 0 {
		t.Errorf("origem %v destino %v", r.srv.ContainerNames(), r.far.ContainerNames())
	}
}

// The janitor of the other servers: orphans swept, the safe prune on its schedule, the same
// reaction to a nearly full disk with the server named, and nothing at all without contact.
func TestRemoteJanitor(t *testing.T) {
	r := newFarRig(t)
	ctx := context.Background()
	now := time.Now()
	r.far.AddImage("nginx:alpine", dockertest.ImageSpec{})
	ghost, err := r.far.Client().CreateContainer(ctx, docker.ContainerSpec{Name: "brp-fantasma-r1-0", Image: "nginx:alpine",
		Labels: map[string]string{"brpanel.managed": "1", "brpanel.kind": "app", "brpanel.app": "fantasma"}})
	if err != nil {
		t.Fatal(err)
	}
	_ = ghost
	r.d.dkw.remoteDisk = func(string) (uint64, uint64) { return 100 << 30, 200 << 30 }
	r.d.janitorNodesAt(ctx, now)
	if names := r.far.ContainerNames(); len(names) != 0 {
		t.Errorf("o contêiner órfão do servidor remoto deve sair: %v", names)
	}
	if e, ok := r.st.LastEvent("docker", "prune@srv2"); !ok || !strings.Contains(e.Message, "srv2") || !strings.Contains(e.Message, "agendada") {
		t.Errorf("a limpeza agendada deve aparecer no feed com o servidor: %+v %v", e, ok)
	}
	prunes := len(r.far.CallsTo("POST /build/prune"))
	if prunes == 0 {
		t.Error("o cache de build do servidor remoto deve ser limpo")
	}
	r.d.janitorNodesAt(ctx, now.Add(time.Hour))
	if got := len(r.far.CallsTo("POST /build/prune")); got != prunes {
		t.Errorf("a limpeza semanal não repete no mesmo dia: %d -> %d", prunes, got)
	}

	// disk almost full: an urgent prune and a notification that names the server
	r.d.dkw.remoteDisk = func(string) (uint64, uint64) { return 1 << 30, 200 << 30 }
	r.d.janitorNodesAt(ctx, now.Add(2*time.Hour))
	if got := len(r.far.CallsTo("POST /build/prune")); got != prunes+1 {
		t.Errorf("disco cheio: limpeza imediata esperada (%d -> %d)", prunes, got)
	}
	if e, ok := r.st.LastEvent("docker", "disk@srv2"); !ok || !strings.Contains(e.Message, "srv2") || e.Topic != store.TopicDiskLow {
		t.Errorf("aviso de disco cheio: %+v %v", e, ok)
	}
	r.d.janitorNodesAt(ctx, time.Now()) // the events carry the real clock
	if got := len(r.far.CallsTo("POST /build/prune")); got != prunes+1 {
		t.Errorf("no máximo uma limpeza de emergência por hora: %d", got)
	}

	// no contact: nothing is judged, nothing is touched
	down := docker.NewWithDialer("srv2", func(context.Context) (net.Conn, error) { return nil, node.ErrUnreachable })
	r.d.DockerAt = func(string) *docker.Client { return down }
	before := len(r.far.Calls())
	r.d.janitorNodesAt(ctx, now.Add(24*time.Hour))
	if len(r.far.Calls()) != before {
		t.Error("sem contato o painel não faz nada")
	}
}

// Installing Docker on a server without it goes through its agent.
func TestInstallDockerOnAnotherServer(t *testing.T) {
	r := newFarRig(t)
	var out bytes.Buffer
	if err := r.d.InstallDockerOn(context.Background(), "srv2", &out); err != nil || !r.notes.ran || !strings.Contains(out.String(), "instalando") {
		t.Fatalf("%v %v %q", err, r.notes.ran, out.String())
	}
	r.d.Servers = func(string) node.Node { return nil }
	if err := r.d.InstallDockerOn(context.Background(), "nao-existe", &out); err == nil {
		t.Error("servidor desconhecido deveria falhar")
	}
}
