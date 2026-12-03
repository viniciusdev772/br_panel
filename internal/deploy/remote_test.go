package deploy

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
	"net"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/viniciusdev772/br_panel/internal/agent"
	"github.com/viniciusdev772/br_panel/internal/dbengine"
	"github.com/viniciusdev772/br_panel/internal/detect"
	"github.com/viniciusdev772/br_panel/internal/githubapp"
	"github.com/viniciusdev772/br_panel/internal/node"
	"github.com/viniciusdev772/br_panel/internal/settings"
	"github.com/viniciusdev772/br_panel/internal/store"
)

// otherServer is the machine behind an agent, in this process: files and git/build commands are
// real (in temporary folders), systemctl is recorded, and commands run as the test's own user
// instead of the apps' account (runuser needs root). Everything it did is in calls.
type otherServer struct {
	node.Local
	mu    sync.Mutex
	calls []string
	execs []node.Cmd
	// have, when not nil, is the set of programs the machine "has": Project and the
	// "command -v" check of the deploy answer from it, and InstallRuntime adds to it.
	have      map[string]bool
	runtimes  []node.RuntimeReq
	rewrite   map[string]string // argument of a command -> what it is replaced with (a repository URL)
	pathFirst string            // folder put at the head of the PATH of every command (a fake npm)
}

func (o *otherServer) rec(s string) {
	o.mu.Lock()
	o.calls = append(o.calls, s)
	o.mu.Unlock()
}

func (o *otherServer) Systemctl(_ context.Context, log io.Writer, args ...string) error {
	o.rec("systemctl " + strings.Join(args, " "))
	return nil
}
func (o *otherServer) Ctl(args ...string) (string, error) {
	o.rec("ctl " + strings.Join(args, " "))
	return "", nil
}
func (o *otherServer) UnitsState([]string) string { return "active" }
func (o *otherServer) EnsureUser(n string) error  { o.rec("user " + n); return nil }
func (o *otherServer) MkdirAll(p, owner string) error {
	o.rec("mkdir " + p + " " + owner)
	return o.Local.MkdirAll(p, "") // the test's user owns everything
}
func (o *otherServer) WriteFile(p string, b []byte, perm os.FileMode) error {
	o.rec("write " + p)
	return o.Local.WriteFile(p, b, perm)
}
func (o *otherServer) Listening(context.Context, string, int, time.Duration) bool { return true }
func (o *otherServer) Exec(ctx context.Context, c node.Cmd, out io.Writer) error {
	o.mu.Lock()
	o.execs = append(o.execs, c)
	have := o.have != nil
	found := false
	if have && len(c.Args) >= 4 && strings.Contains(c.Args[1], "command -v") {
		found = o.have[c.Args[3]]
	}
	o.mu.Unlock()
	if have && len(c.Args) >= 4 && strings.Contains(c.Args[1], "command -v") {
		if !found {
			return errors.New("exit status 1")
		}
		return nil
	}
	c.User = ""
	c.Args = append([]string(nil), c.Args...)
	if o.pathFirst != "" {
		c.Env = append([]string(nil), c.Env...)
		for i, kv := range c.Env {
			if p, ok := strings.CutPrefix(kv, "PATH="); ok {
				c.Env[i] = "PATH=" + o.pathFirst + ":" + p
			}
		}
	}
	for i, a := range c.Args {
		if r, ok := o.rewrite[a]; ok {
			c.Args[i] = r
		}
	}
	return o.Local.Exec(ctx, c, out)
}

// Project answers "missing" from have, like a server without Node.js.
func (o *otherServer) Project(src, root string) (node.ProjectInfo, error) {
	p, err := o.Local.Project(src, root)
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.have != nil && p.Det != nil {
		p.Missing = detect.MissingRequirements(p.Det, func(n string) (string, error) {
			if o.have[n] {
				return n, nil
			}
			return "", errors.New("ausente")
		})
	}
	return p, err
}

// InstallRuntime records the request and makes the programs of the runtime appear.
func (o *otherServer) InstallRuntime(_ context.Context, log io.Writer, q node.RuntimeReq) error {
	if err := q.Validate(); err != nil {
		return err
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	o.runtimes = append(o.runtimes, q)
	if o.have != nil && q.Name == node.RuntimeNode {
		o.have["node"], o.have["npm"] = true, true
	}
	io.WriteString(log, "instalado "+q.Name+"\n")
	return nil
}

// CacheOp runs the real operation in the temporary data folder; the test user owns everything.
func (o *otherServer) CacheOp(ctx context.Context, q node.CacheReq) (node.CacheReply, error) {
	q.Owner = ""
	return o.Local.CacheOp(ctx, q)
}

// remoteDeployer is a deployer whose app "api" runs on the server "srv2", served by an agent
// handler over a real HTTP connection.
func remoteDeployer(t *testing.T) (*Deployer, *store.Store, *otherServer, *fakeServer) {
	t.Helper()
	data := t.TempDir()
	st := openTestStore(t)
	set := settings.Default()
	set.AppUser = "brapp"
	set.UnitDir = filepath.Join(data, "units")
	set.NginxDir = filepath.Join(data, "nginx")
	d := New(st, data, func() settings.Settings { return set }, func() *githubapp.Client { return nil })
	d.gitProtocols = "file:https:ssh" // the repository is a local folder
	here := &fakeServer{files: map[string]string{}}
	d.Server = here
	srv2 := &otherServer{}
	h := agent.Handler(srv2, agent.Policy{Roots: []string{data, set.UnitDir}, PanelHost: "192.0.2.1"})
	hs := httptest.NewServer(h)
	t.Cleanup(hs.Close)
	addr := strings.TrimPrefix(hs.URL, "http://")
	remote := node.NewRemote("srv2", func(ctx context.Context) (net.Conn, error) {
		var dl net.Dialer
		return dl.DialContext(ctx, "tcp", addr)
	})
	d.Servers = func(name string) node.Node {
		if name == "srv2" {
			return remote
		}
		return nil
	}
	if err := os.MkdirAll(filepath.Join(data, "logs"), 0o750); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if err := st.AddNode(store.Node{Name: "srv2", CertFP: "fp", Created: now, LastSeen: now}); err != nil {
		t.Fatal(err)
	}
	return d, st, srv2, here
}

// An app on another server is cloned, detected and built there and its units are written and
// started there; the panel's own machine is not touched.
func TestRemoteDeployRunsOnTheAppServer(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("precisa do git")
	}
	d, st, srv2, here := remoteDeployer(t)
	repo := gitRepo(t, map[string]string{
		"brpanel.json": `{"build":"echo construido > built.txt","start":"echo rodando"}`,
	}, nil)
	if err := st.Create(store.App{Name: "api", Repo: repo, Branch: "main", Replicas: 1, Node: "srv2", Env: "SEGREDO=valor-do-app"}); err != nil {
		t.Fatal(err)
	}
	if !d.Start("api", "teste") {
		t.Fatal("Start")
	}
	waitDeployed(t, d, "api")
	logb, _ := os.ReadFile(d.Paths.LogFile("api"))
	log := string(logb)
	a, _ := st.Get("api")
	if a.Status != store.StatusDeployed {
		t.Fatalf("status %s:\n%s", a.Status, log)
	}
	if a.StartCmd != "echo rodando" || a.Port == 0 {
		t.Fatalf("a detecção do servidor remoto deveria configurar a app: %+v", a)
	}
	if _, err := os.Stat(filepath.Join(d.Paths.SrcDir("api"), "built.txt")); err != nil {
		t.Fatalf("o build deveria ter rodado: %v\n%s", err, log)
	}
	if !strings.Contains(log, "servidor: srv2") {
		t.Errorf("o log deveria dizer onde roda:\n%s", log)
	}

	var names []string
	for _, c := range srv2.execs {
		names = append(names, c.Name+" "+strings.Join(c.Args, " "))
		if c.User != "brapp" {
			t.Errorf("comando sem o usuário das apps: %+v", c)
		}
	}
	got := strings.Join(names, "\n")
	for _, want := range []string{"git clone --depth 1 --branch main -- " + repo, "/bin/sh -c echo construido > built.txt"} {
		if !strings.Contains(got, want) {
			t.Errorf("faltou %q no servidor remoto:\n%s", want, got)
		}
	}
	calls := strings.Join(srv2.calls, "\n")
	for _, want := range []string{"user brapp", "mkdir " + d.Paths.AppDir("api") + " brapp", "write " + d.unitFile("api", 0), "write " + d.Paths.EnvFile("api"), "systemctl daemon-reload", "systemctl enable brpanel-api.service", "systemctl restart brpanel-api.service"} {
		if !strings.Contains(calls, want) {
			t.Errorf("faltou %q no servidor remoto:\n%s", want, calls)
		}
	}
	if len(here.calls) != 0 || len(here.files) != 0 {
		t.Errorf("o servidor do painel não deveria ser tocado: %v %v", here.calls, here.files)
	}
	env, _ := os.ReadFile(d.Paths.EnvFile("api"))
	if !strings.Contains(string(env), `HOST="0.0.0.0"`) || !strings.Contains(string(env), "valor-do-app") {
		t.Errorf("env da app remota:\n%s", env)
	}

	// Status, logs and removal go to the same server.
	if s := d.State(a); s != "active" {
		t.Errorf("estado: %q", s)
	}
	if err := d.Remove("api"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(d.unitFile("api", 0)); !errors.Is(err, os.ErrNotExist) {
		t.Error("a unit deveria ter sido apagada no servidor remoto")
	}
	if _, err := os.Stat(d.Paths.AppDir("api")); !errors.Is(err, os.ErrNotExist) {
		t.Error("a pasta da app deveria ter sido apagada no servidor remoto")
	}
}

// With a domain, the app listens on its server's private address and Nginx (here) points there.
func TestRemoteAppWithDomainUsesThePrivateNetwork(t *testing.T) {
	d, st, _, _ := remoteDeployer(t)
	a := store.App{Name: "api", Repo: "https://github.com/o/r", Branch: "main", Port: 3001, Replicas: 2, Domain: "api.example.com", Node: "srv2"}
	if err := d.deployRemote(context.Background(), a, io.Discard, startOpts{}); err == nil || !strings.Contains(err.Error(), "rede privada") {
		t.Fatalf("sem WireGuard o deploy com domínio deveria ser recusado: %v", err)
	}
	if _, err := st.AssignWGIP("srv2"); err != nil {
		t.Fatal(err)
	}
	if err := st.SetNodeWGKey("srv2", "chave"); err != nil {
		t.Fatal(err)
	}
	site := d.site(a)
	if site.Upstream != "10.77.0.2:3001" || !slices.Equal(site.Upstreams, []string{"10.77.0.2:3001", "10.77.0.2:3002"}) {
		t.Fatalf("upstreams: %+v", site)
	}
	if h := d.listenHost(a); h != "10.77.0.2" {
		t.Fatalf("HOST: %q", h)
	}
	if !strings.Contains(d.envFileContent(a, 3001, mountSetup{}), `HOST="10.77.0.2"`) {
		t.Fatal("o env da app deveria ter o endereço privado")
	}
	local := store.App{Name: "web", Domain: "w.example.com", Port: 3001}
	if d.site(local).Upstream != "127.0.0.1:3001" || d.listenHost(local) != "127.0.0.1" {
		t.Fatal("app deste servidor deveria continuar em 127.0.0.1")
	}
	noDomain := a
	noDomain.Domain = ""
	if d.listenHost(noDomain) != "0.0.0.0" {
		t.Fatal("sem domínio a app escuta em todas as interfaces do servidor dela")
	}
}

// A database of the panel's server listens on its loopback: an app on another server that names it
// must not start with the literal ${{...}} text (nor with 127.0.0.1, its own machine).
func TestRemoteAppRefusesDatabaseItCannotReach(t *testing.T) {
	d, st, _, _ := remoteDeployer(t)
	if err := st.CreateDatabase(store.Database{Name: "pg", Kind: "postgres", Port: 5432, Username: "u", Password: "senha-de-exemplo", DBName: "app"}); err != nil {
		t.Fatal(err)
	}
	remote := store.App{Name: "api", Port: 3001, Node: "srv2", Env: "DATABASE_URL=${{pg.URL}}"}
	if _, err := d.buildEnv(remote, false); err == nil || !strings.Contains(err.Error(), "pg.URL") {
		t.Fatalf("a referência que não alcança o servidor deveria falhar o deploy: %v", err)
	}
	local := remote
	local.Node = ""
	env, err := d.buildEnv(local, false)
	if err != nil || !slices.ContainsFunc(env, func(kv string) bool { return strings.HasPrefix(kv, "DATABASE_URL=postgres") }) {
		t.Fatalf("neste servidor a referência continua resolvida: %v %v", err, env)
	}
}

// Once the server is in the private network, the database of the panel's server is opened to it:
// a forwarder on 10.77.0.1 (the panel's address there) hands the connection to loopback, and the
// reference resolves to that address.
func TestRemoteAppReachesTheDatabaseOfThePanelServer(t *testing.T) {
	d, st, _, _ := remoteDeployer(t)
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "systemctl"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	set := d.Settings()
	m := dbengine.New(st, d.Paths.Data, d.Settings)
	m.Proxyd = "/usr/lib/systemd/systemd-socket-proxyd"
	d.DBs = m
	if err := st.CreateDatabase(store.Database{Name: "pg", Kind: "postgres", Port: 5432, Username: "u", Password: "senha-de-exemplo", DBName: "app"}); err != nil {
		t.Fatal(err)
	}
	remote := store.App{Name: "api", Port: 3001, Node: "srv2", Env: "DATABASE_URL=${{pg.URL}}"}

	// Not in the private network yet: still refused, naming the reference.
	if _, err := d.buildEnv(remote, false); err == nil || !strings.Contains(err.Error(), "rede privada") {
		t.Fatalf("sem WireGuard: %v", err)
	}
	if _, err := st.AssignWGIP("srv2"); err != nil {
		t.Fatal(err)
	}
	if err := st.SetNodeWGKey("srv2", base64.StdEncoding.EncodeToString(make([]byte, 32))); err != nil {
		t.Fatal(err)
	}
	env, err := d.buildEnv(remote, false)
	if err != nil {
		t.Fatal(err)
	}
	want := "DATABASE_URL=postgresql://u:senha-de-exemplo@10.77.0.1:5432/app"
	if !slices.Contains(env, want) {
		t.Fatalf("a referência deveria apontar para o endereço do painel na rede privada: %v", env)
	}
	if _, err := os.Stat(filepath.Join(set.UnitDir, "brpanelfwdw-pg.socket")); err != nil {
		t.Errorf("o repasse na rede privada deveria existir: %v", err)
	}
	// An app of this server keeps loopback and opens nothing.
	if err := st.CreateDatabase(store.Database{Name: "so-aqui", Kind: "redis", Port: 6380, Password: "p"}); err != nil {
		t.Fatal(err)
	}
	local := store.App{Name: "web", Port: 3002, Env: "R=${{so-aqui.URL}}"}
	if _, err := d.buildEnv(local, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(set.UnitDir, "brpanelfwdw-so-aqui.socket")); err == nil {
		t.Error("app deste servidor não abre o banco para a rede privada")
	}
}

func TestRemoteDeployRefusals(t *testing.T) {
	d, st, _, _ := remoteDeployer(t)
	base := store.App{Name: "api", Repo: "https://github.com/o/r", Branch: "main", StartCmd: "x", Port: 3001, Node: "srv2"}
	if err := st.Create(base); err != nil {
		t.Fatal(err)
	}
	dk := base
	dk.Runtime = store.RuntimeDocker
	if err := d.deployRemote(context.Background(), dk, io.Discard, startOpts{}); !errors.Is(err, ErrRemoteDocker) {
		t.Errorf("docker remoto: %v", err)
	}
	// A server the panel cannot reach (no tunnel): the deploy says so instead of guessing.
	off := store.App{Name: "worker", Repo: "https://github.com/o/r", Branch: "main", StartCmd: "x", Port: 3005, Node: "srv3"}
	if err := st.Create(off); err != nil {
		t.Fatal(err)
	}
	if err := d.deployRemote(context.Background(), off, io.Discard, startOpts{}); !errors.Is(err, node.ErrUnreachable) {
		t.Errorf("servidor sem contato: %v", err)
	}
	if s := d.State(off); s != "unknown" {
		t.Errorf("estado de app em servidor sem contato deveria ser desconhecido: %q", s)
	}
	// Without the apps' user the agent would have to run repository code as root: refused.
	set := d.Settings()
	set.AppUser = ""
	d.Settings = func() settings.Settings { return set }
	noUser := base
	noUser.Name = "worker"
	if err := d.deployRemote(context.Background(), noUser, io.Discard, startOpts{}); err == nil || !strings.Contains(err.Error(), "usuário das apps") {
		t.Errorf("sem usuário das apps: %v", err)
	}
}

// Ports are per server: an app on srv2 does not take the ports of this one, and the other way round.
func TestPortsArePerServer(t *testing.T) {
	d, st, _, _ := remoteDeployer(t)
	portBusy = func(int) bool { return false }
	t.Cleanup(func() { portBusy = listenBusy })
	if err := st.Create(store.App{Name: "aqui", Repo: "r", Branch: "main", Port: firstAutoPort}); err != nil {
		t.Fatal(err)
	}
	la := store.App{Name: "la", Repo: "r", Branch: "main", Port: firstAutoPort, Node: "srv2"}
	if msg := d.PortConflict(la); msg != "" {
		t.Fatalf("mesma porta em outro servidor não é conflito: %s", msg)
	}
	if p := d.PickPortRangeOn("srv2", "", 1); p != firstAutoPort {
		t.Fatalf("porta livre no srv2: %d", p)
	}
	if p := d.PickPortRangeOn("", "", 1); p != firstAutoPort+1 {
		t.Fatalf("porta livre aqui: %d", p)
	}
	if err := st.Create(la); err != nil {
		t.Fatal(err)
	}
	other := store.App{Name: "la2", Port: firstAutoPort, Node: "srv2"}
	if msg := d.PortConflict(other); msg == "" {
		t.Fatal("duas apps no mesmo servidor na mesma porta deveriam colidir")
	}
	if p := d.PickPortRange("la", 1); p != firstAutoPort {
		t.Fatalf("a app reaproveita as próprias portas no servidor dela: %d", p)
	}
}
