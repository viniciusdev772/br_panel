package dbengine

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hashicorp/yamux"

	"github.com/viniciusdev772/br_panel/internal/agent"
	"github.com/viniciusdev772/br_panel/internal/docker/dockertest"
	"github.com/viniciusdev772/br_panel/internal/node"
	"github.com/viniciusdev772/br_panel/internal/settings"
	"github.com/viniciusdev772/br_panel/internal/store"
)

// fakeServer is "another server" for the tests: the agent's real handler and policy in front of a
// node that runs the commands on this machine, with every path of the panel's data folder moved to
// another folder (so the panel's files and the "remote" ones never mix) and a PATH that holds only
// fake engines.
type fakeServer struct {
	node.Local
	mu             sync.Mutex
	center, remote string
	bin, tools     string
	execs          []node.Cmd // as the agent received them, before the paths move
	ctls           []string
	users          []string
	owners         []string
	pkgs           [][]string
	units          map[string]string
	listenOn       func(host string, port int) bool
}

func (f *fakeServer) mp(s string) string { return strings.ReplaceAll(s, f.center, f.remote) }

func (f *fakeServer) Name() string { return "srv2" }

func (f *fakeServer) ctl(args []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ctls = append(f.ctls, strings.Join(args, " "))
	if len(args) >= 2 {
		switch args[0] {
		case "start", "restart":
			f.units[args[1]] = "active"
		case "stop":
			f.units[args[1]] = "inactive"
		}
	}
}

func (f *fakeServer) Systemctl(_ context.Context, _ io.Writer, args ...string) error {
	f.ctl(args)
	return nil
}

func (f *fakeServer) Ctl(args ...string) (string, error) { f.ctl(args); return "", nil }

func (f *fakeServer) UnitsState(units []string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if s := f.units[units[0]]; s != "" {
		return s
	}
	return "inactive"
}

func (f *fakeServer) WriteFile(p string, d []byte, perm os.FileMode) error {
	return f.Local.WriteFile(f.mp(p), d, perm)
}
func (f *fakeServer) Remove(p string) error    { return f.Local.Remove(f.mp(p)) }
func (f *fakeServer) Exists(p string) bool     { return f.Local.Exists(f.mp(p)) }
func (f *fakeServer) RemoveAll(p string) error { return f.Local.RemoveAll(f.mp(p)) }

// Listening says yes for every port unless a test narrows it with listenOn.
func (f *fakeServer) Listening(_ context.Context, host string, port int, _ time.Duration) bool {
	return f.listenOn == nil || f.listenOn(host, port)
}
func (f *fakeServer) EnsureUser(n string) error {
	f.mu.Lock()
	f.users = append(f.users, n)
	f.mu.Unlock()
	return nil
}
func (f *fakeServer) MkdirAll(p, owner string) error {
	f.mu.Lock()
	f.owners = append(f.owners, owner)
	f.mu.Unlock()
	return f.Local.MkdirAll(f.mp(p), "")
}

func (f *fakeServer) Exec(ctx context.Context, c node.Cmd, out io.Writer) error {
	f.mu.Lock()
	f.execs = append(f.execs, c)
	f.mu.Unlock()
	c.User = ""
	c.Dir = f.mp(c.Dir)
	args := make([]string, len(c.Args))
	for i, a := range c.Args {
		args[i] = f.mp(a)
	}
	c.Args = args
	env := make([]string, len(c.Env))
	for i, e := range c.Env {
		if strings.HasPrefix(e, "PATH=") {
			e = "PATH=" + f.bin + ":" + f.tools
		}
		env[i] = f.mp(e)
	}
	c.Env = env
	return f.Local.Exec(ctx, c, out)
}

// InstallPackages "installs" fake redis (or valkey) programs; packages of other engines install nothing.
func (f *fakeServer) InstallPackages(_ context.Context, _ io.Writer, names []string) error {
	f.mu.Lock()
	f.pkgs = append(f.pkgs, names)
	f.mu.Unlock()
	var progs map[string]string
	switch {
	case slices.Contains(names, "mongodb-org"):
		progs = fakeMongoPrograms(f.bin)
	case len(names) > 0 && names[0] == "valkey-server":
		progs = map[string]string{"valkey-server": "#!/bin/sh\nexit 0\n", "valkey-cli": fakeRedisCLI(f.bin)}
	case len(names) > 0 && names[0] == "redis-server":
		progs = map[string]string{"redis-server": "#!/bin/sh\nexit 0\n", "redis-cli": fakeRedisCLI(f.bin)}
	}
	for name, body := range progs {
		if err := os.WriteFile(filepath.Join(f.bin, name), []byte(body), 0o755); err != nil {
			return err
		}
	}
	return nil
}

type memListener struct {
	conns chan net.Conn
	done  chan struct{}
	once  sync.Once
}

func (l *memListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.conns:
		return c, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}
func (l *memListener) Close() error   { l.once.Do(func() { close(l.done) }); return nil }
func (l *memListener) Addr() net.Addr { return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)} }

// remoteHarness is a Manager whose server "srv2" is a fakeServer behind the agent's handler.
type remoteHarness struct {
	m    *Manager
	f    *fakeServer
	root string // the panel's data folder
	set  *settings.Settings
	dk   *dockertest.Server // the Docker daemon of srv2, behind the agent's proxy
}

func newRemoteHarness(t *testing.T) *remoteHarness {
	t.Helper()
	base := t.TempDir()
	f := &fakeServer{center: filepath.Join(base, "center"), remote: filepath.Join(base, "remote"),
		bin: filepath.Join(base, "bin"), tools: filepath.Join(base, "tools"), units: map[string]string{}}
	for _, d := range []string{f.center, f.remote, f.bin, f.tools} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, tool := range []string{"sh", "cat", "chmod", "cp", "rm", "ls", "mktemp", "gzip", "grep"} {
		p := ""
		for _, d := range []string{"/usr/bin", "/bin"} { // not LookPath: a wrapper may shadow the real tool
			if _, err := os.Stat(filepath.Join(d, tool)); err == nil {
				p = filepath.Join(d, tool)
				break
			}
		}
		if p == "" {
			t.Skipf("falta %s", tool)
		}
		if err := os.Symlink(p, filepath.Join(f.tools, tool)); err != nil {
			t.Fatal(err)
		}
	}
	st, err := store.Open(filepath.Join(base, "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if err := st.AddNode(store.Node{Name: "srv2", CertFP: "fp", Created: time.Now(), LastSeen: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AssignWGIP("srv2"); err != nil {
		t.Fatal(err)
	}
	if err := st.SetNodeWGKey("srv2", base64.StdEncoding.EncodeToString(make([]byte, 32))); err != nil {
		t.Fatal(err)
	}
	set := settings.Default()
	set.DBUser = "brdbtest"
	set.UnitDir = filepath.Join(f.center, "units")
	if err := os.MkdirAll(filepath.Join(f.center, "logs"), 0o755); err != nil {
		t.Fatal(err)
	}
	m := New(st, f.center, func() settings.Settings { return set })

	// The agent's own handler and policy, reached through an in-memory "tunnel".
	l := &memListener{conns: make(chan net.Conn), done: make(chan struct{})}
	dkr := dockertest.New(t)
	for img, spec := range remoteDockerImages {
		dkr.AddImage(img, spec)
	}
	srv := &http.Server{Handler: agent.Handler(f, agent.Policy{Roots: []string{f.center, set.UnitDir}, DockerSocket: dkr.Sock})}
	go srv.Serve(l)
	t.Cleanup(func() { srv.Close() })
	// One yamux session, as in production: closing a stream only ends the writing side, which the
	// exec with stdin relies on (a bare net.Pipe would close both directions).
	c1, c2 := net.Pipe()
	cli, err := yamux.Client(c1, nil)
	if err != nil {
		t.Fatal(err)
	}
	srvSess, err := yamux.Server(c2, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cli.Close(); srvSess.Close() })
	go func() {
		for {
			s, err := srvSess.Accept()
			if err != nil {
				return
			}
			select {
			case l.conns <- s:
			case <-l.done:
				return
			}
		}
	}()
	rn := node.NewRemote("srv2", func(context.Context) (net.Conn, error) {
		s, err := cli.Open()
		if err != nil {
			return nil, errors.New("fechado")
		}
		return s, nil
	})
	t.Cleanup(rn.Close)
	m.Servers = func(name string) node.Node {
		if name == "srv2" {
			return rn
		}
		return nil
	}
	return &remoteHarness{m: m, f: f, root: f.center, set: &set, dk: dkr}
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for i := 0; i < 400; i++ {
		if cond() {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("tempo esgotado: %s", what)
}

func read(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestRemoteCreateRefusals(t *testing.T) {
	h := newRemoteHarness(t)
	m := h.m
	for name, c := range map[string]struct {
		k    Kind
		o    CreateOpts
		want string
	}{
		"servidor inexistente":  {Redis, CreateOpts{Node: "nada"}, "não existe"},
		"servidor com injeção":  {Redis, CreateOpts{Node: "srv2; id"}, "inválido"},
		"versão sem docker":     {MySQL, CreateOpts{Node: "srv2", Version: "11.8"}, "Docker"},
		"versão desconhecida":   {Redis, CreateOpts{Node: "srv2", Version: "7"}, "versão inválida"},
		"execução desconhecida": {Redis, CreateOpts{Node: "srv2", Runtime: "lxc"}, "execução"},
	} {
		if _, err := m.CreateWith("cache", c.k, c.o); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, ok := m.Store.GetDatabase("cache"); ok {
		t.Error("nenhuma recusa pode deixar registro")
	}
	// A server that never joined the private network cannot host a database that only listens there.
	_ = m.Store.AddNode(store.Node{Name: "srv3", CertFP: "fp3", Created: time.Now(), LastSeen: time.Now()})
	if _, err := m.CreateWith("cache", Redis, CreateOpts{Node: "srv3"}); err == nil || !strings.Contains(err.Error(), "rede privada") {
		t.Errorf("servidor sem WireGuard: %v", err)
	}
}

func TestRemoteRedisLifecycle(t *testing.T) {
	h := newRemoteHarness(t)
	m, f := h.m, h.f
	t.Cleanup(func() {
		if t.Failed() {
			b, _ := os.ReadFile(m.LogPath("cache"))
			t.Logf("log do banco:\n%s", b)
		}
	})
	d, err := m.CreateWith("cache", Redis, CreateOpts{Node: "srv2"})
	if err != nil {
		t.Fatal(err)
	}
	if d.Node != "srv2" || d.Public {
		t.Fatalf("registro: %+v", d)
	}
	waitFor(t, "banco pronto", func() bool { g, _ := m.Store.GetDatabase("cache"); return g.Status != store.DBProvisioning })
	g, _ := m.Store.GetDatabase("cache")
	if g.Status != store.DBReady {
		t.Fatalf("status %q; log:\n%s", g.Status, read(t, m.LogPath("cache")))
	}
	ip := m.NodeIP("srv2")
	rdir := filepath.Join(f.remote, "databases", "cache")

	// The engine was not there: it was installed through the typed route, then found.
	if len(f.pkgs) != 1 || strings.Join(f.pkgs[0], ",") != "redis-server" {
		t.Errorf("pacotes: %v", f.pkgs)
	}
	if len(f.users) == 0 || f.users[0] != "brdbtest" {
		t.Errorf("usuário: %v", f.users)
	}
	// Private by default: loopback for the apps on that server and the WireGuard address, never 0.0.0.0.
	conf := read(t, filepath.Join(rdir, "redis.conf"))
	if !strings.Contains(conf, "bind 127.0.0.1 "+ip+"\n") || strings.Contains(conf, "0.0.0.0") {
		t.Errorf("bind:\n%s", conf)
	}
	if st, err := os.Stat(filepath.Join(rdir, "redis.conf")); err != nil || st.Mode().Perm() != 0o600 {
		t.Errorf("redis.conf deve ser 0600: %v %v", st, err)
	}
	unit := read(t, filepath.Join(f.remote, "units", "brpaneldb-cache.service"))
	for _, want := range []string{"User=brdbtest", "After=wg-quick@brpanel.service", "redis-server " + filepath.Join(f.center, "databases", "cache", "redis.conf")} {
		if !strings.Contains(unit, want) {
			t.Errorf("unit sem %q:\n%s", want, unit)
		}
	}
	if !strings.Contains(strings.Join(f.ctls, "\n"), "enable brpaneldb-cache") || !strings.Contains(strings.Join(f.ctls, "\n"), "restart brpaneldb-cache") {
		t.Errorf("systemctl: %v", f.ctls)
	}
	if got := m.State(g); got != "active" {
		t.Errorf("estado: %q", got)
	}
	// Nothing was created on the panel's own server but the backup folder and the log.
	if _, err := os.Stat(filepath.Join(h.root, "databases", "cache", "data")); err == nil {
		t.Error("o banco não pode ter dados neste servidor")
	}
	if _, err := os.Stat(m.unitFile("cache")); err == nil {
		t.Error("a unit não pode existir neste servidor")
	}

	// Connection strings: the private-network one for everyone, loopback for apps on that server.
	var urls []string
	for _, c := range m.Connections(g) {
		urls = append(urls, c.Value)
	}
	all := strings.Join(urls, "\n")
	if !strings.Contains(all, "@"+ip+":") || !strings.Contains(all, "@127.0.0.1:") {
		t.Errorf("conexões:\n%s", all)
	}

	// A backup is made there, pulled here and erased there.
	if err := m.Backup("cache", "manual"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "backup", func() bool { return len(m.Backups("cache")) == 1 && m.Busy("cache") == "" })
	file := m.Backups("cache")[0].File
	p, _ := m.BackupPath("cache", file)
	if read(t, p) != "RDBDATA" {
		t.Errorf("backup: %q", read(t, p))
	}
	if es, _ := os.ReadDir(filepath.Join(rdir, "backups")); len(es) != 0 {
		t.Errorf("sobrou backup no servidor: %v", es)
	}

	// Restoring pushes the file, stops the service around the swap and puts the dump in place.
	if err := m.Restore("cache", file); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "restauração", func() bool {
		return m.Busy("cache") == "" && f.UnitsState([]string{"brpaneldb-cache.service"}) == "active" && fileHas(filepath.Join(rdir, "data", "dump.rdb"))
	})
	if read(t, filepath.Join(rdir, "data", "dump.rdb")) != "RDBDATA" {
		t.Error("dump.rdb não foi restaurado")
	}
	if !strings.Contains(strings.Join(f.ctls, "\n"), "stop brpaneldb-cache") {
		t.Errorf("restauração offline deveria parar o serviço: %v", f.ctls)
	}

	// A new password reaches the server on stdin and in the 0600 config, never in argv.
	if err := m.RegeneratePassword("cache"); err != nil {
		t.Fatal(err)
	}
	g2, _ := m.Store.GetDatabase("cache")
	if g2.Password == g.Password || !strings.Contains(read(t, filepath.Join(rdir, "redis.conf")), "requirepass "+g2.Password) {
		t.Error("senha nova não chegou ao redis.conf")
	}
	sawStdin := false
	for _, c := range f.execs {
		blob := strings.Join(c.Args, " ") + " " + strings.Join(c.Env[:0], " ")
		for _, pw := range []string{g.Password, g2.Password} {
			if strings.Contains(blob, pw) {
				t.Errorf("senha em argv: %s %v", c.Name, c.Args)
			}
		}
		if strings.Contains(string(c.Stdin), g2.Password) {
			sawStdin = true
		}
		if c.User != "brdbtest" || c.Name == "" {
			t.Errorf("todo comando roda como o usuário dos bancos: %+v", c)
		}
	}
	if !sawStdin {
		t.Error("a senha nova deveria ir por stdin")
	}

	// Opting into outside access binds 0.0.0.0 and rewrites the unit; turning it off goes back.
	if err := m.SetPublic("cache", true); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(read(t, filepath.Join(rdir, "redis.conf")), "bind 0.0.0.0\n") {
		t.Error("acesso externo deveria escutar em 0.0.0.0")
	}
	if err := m.SetPublic("cache", false); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(read(t, filepath.Join(rdir, "redis.conf")), "0.0.0.0") {
		t.Error("voltar ao privado deveria tirar o 0.0.0.0")
	}

	// Deleting cleans the server and the record.
	if err := m.Delete("cache"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(rdir); err == nil {
		t.Error("a pasta do banco deveria sumir do servidor")
	}
	if _, err := os.Stat(filepath.Join(f.remote, "units", "brpaneldb-cache.service")); err == nil {
		t.Error("a unit deveria sumir do servidor")
	}
	if _, ok := m.Store.GetDatabase("cache"); ok {
		t.Error("o registro deveria sumir")
	}
}

func fileHas(p string) bool { b, err := os.ReadFile(p); return err == nil && len(b) > 0 }

func TestRemoteBigFileChunks(t *testing.T) {
	h := newRemoteHarness(t)
	d := store.Database{Name: "cache", Kind: "redis", Port: 6380, Node: "srv2"}
	inst := h.m.Instance(d)
	r := h.m.runnerFor(inst)
	if err := h.f.Local.MkdirAll(filepath.Join(h.f.remote, "databases", "cache"), ""); err != nil {
		t.Fatal(err)
	}
	// Bigger than one chunk, not a multiple of it.
	data := make([]byte, 2*pushChunk+12345)
	for i := range data {
		data[i] = byte(i * 7)
	}
	src := filepath.Join(h.root, "databases", "cache", "backups", "20260101-000000.rdb")
	if err := os.MkdirAll(filepath.Dir(src), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(src, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(h.f.remote, "databases", "cache", "backups"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := r.push(context.Background(), src); err != nil {
		t.Fatal(err)
	}
	remote := filepath.Join(h.f.remote, "databases", "cache", "backups", "20260101-000000.rdb")
	if got := read(t, remote); got != string(data) {
		t.Fatalf("o arquivo enviado difere (%d x %d bytes)", len(got), len(data))
	}
	if err := os.Remove(src); err != nil {
		t.Fatal(err)
	}
	if err := r.pull(context.Background(), src); err != nil {
		t.Fatal(err)
	}
	if read(t, src) != string(data) {
		t.Error("o arquivo baixado difere")
	}
	if _, err := os.Stat(remote); err == nil {
		t.Error("o arquivo remoto deveria ser apagado depois de baixar")
	}
}
