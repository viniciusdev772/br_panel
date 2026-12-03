package deploy

import (
	"context"
	"io"
	"net"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/viniciusdev772/br_panel/internal/agent"
	"github.com/viniciusdev772/br_panel/internal/githubapp"
	"github.com/viniciusdev772/br_panel/internal/node"
	"github.com/viniciusdev772/br_panel/internal/settings"
	"github.com/viniciusdev772/br_panel/internal/store"
)

// seqLog is the order in which the servers were touched, shared by all of them.
type seqLog struct {
	mu sync.Mutex
	l  []string
}

func (s *seqLog) add(x string) {
	s.mu.Lock()
	s.l = append(s.l, x)
	s.mu.Unlock()
}

func (s *seqLog) text() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return strings.Join(s.l, "\n")
}

// movable is an in-process server (see otherServer) that only records deletions: all the servers
// of a test share one file system, so a real removal on the old one would erase the new one.
type movable struct {
	*otherServer
	name string
	seq  *seqLog
}

func (m movable) Systemctl(ctx context.Context, _ io.Writer, args ...string) error {
	m.seq.add(m.name + " systemctl " + strings.Join(args, " "))
	return nil
}
func (m movable) Ctl(args ...string) (string, error) {
	m.seq.add(m.name + " ctl " + strings.Join(args, " "))
	return "", nil
}
func (m movable) Remove(p string) error    { m.seq.add(m.name + " remove " + p); return nil }
func (m movable) RemoveAll(p string) error { m.seq.add(m.name + " removeall " + p); return nil }

func serve(t *testing.T, n node.Node, name string, roots []string) node.Node {
	t.Helper()
	hs := httptest.NewServer(agent.Handler(n, agent.Policy{Roots: roots, PanelHost: "192.0.2.1"}))
	t.Cleanup(hs.Close)
	addr := strings.TrimPrefix(hs.URL, "http://")
	return node.NewRemote(name, func(ctx context.Context) (net.Conn, error) {
		var dl net.Dialer
		return dl.DialContext(ctx, "tcp", addr)
	})
}

// moveDeployer has an app "api" published on srv2 and a second server srv3.
func moveDeployer(t *testing.T) (*Deployer, *store.Store, *seqLog) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("precisa do git")
	}
	data := t.TempDir()
	st := openTestStore(t)
	set := settings.Default()
	set.AppUser = "brapp"
	set.UnitDir = filepath.Join(data, "units")
	set.NginxDir = filepath.Join(data, "nginx")
	d := New(st, data, func() settings.Settings { return set }, func() *githubapp.Client { return nil })
	d.gitProtocols = "file:https:ssh"
	d.Server = &fakeServer{files: map[string]string{}}
	seq := &seqLog{}
	if err := os.MkdirAll(filepath.Join(data, "logs"), 0o750); err != nil {
		t.Fatal(err)
	}
	roots := []string{data, set.UnitDir}
	s2 := serve(t, movable{&otherServer{}, "srv2", seq}, "srv2", roots)
	s3 := serve(t, movable{&otherServer{}, "srv3", seq}, "srv3", roots)
	d.Servers = func(name string) node.Node {
		switch name {
		case "srv2":
			return s2
		case "srv3":
			return s3
		}
		return nil
	}
	now := time.Now()
	for _, n := range []string{"srv2", "srv3", "srv4"} { // srv4 has no tunnel
		if err := st.AddNode(store.Node{Name: n, CertFP: "fp-" + n, Created: now, LastSeen: now}); err != nil {
			t.Fatal(err)
		}
	}
	repo := gitRepo(t, map[string]string{"brpanel.json": `{"build":"true","start":"echo rodando"}`}, nil)
	if err := st.Create(store.App{Name: "api", Repo: repo, Branch: "main", Replicas: 1, Node: "srv2"}); err != nil {
		t.Fatal(err)
	}
	if !d.Start("api", "teste") {
		t.Fatal("Start")
	}
	waitDeployed(t, d, "api")
	return d, st, seq
}

func moveAndWait(t *testing.T, d *Deployer, to string) error {
	t.Helper()
	done := make(chan error, 1)
	if err := d.Move("api", to, func(err error) { done <- err }); err != nil {
		return err
	}
	select {
	case err := <-done:
		return err
	case <-time.After(30 * time.Second):
		a, _ := d.Store.Get("api")
		t.Fatalf("a mudança não terminou: %+v\n%s", a, TailFile(d.Paths.LogFile("api"), 4000))
		return nil
	}
}

// The new server starts first; the old one is stopped and cleaned only afterwards.
func TestMoveAppBetweenServers(t *testing.T) {
	d, st, seq := moveDeployer(t)
	unit := d.unitFile("api", 0)
	if err := moveAndWait(t, d, "srv3"); err != nil {
		t.Fatal(err)
	}
	a, _ := st.Get("api")
	if a.Node != "srv3" || a.Status != store.StatusDeployed {
		t.Fatalf("depois da mudança: %+v", a)
	}
	got := seq.text()
	start3 := strings.Index(got, "srv3 systemctl restart brpanel-api.service")
	stop2 := strings.Index(got, "srv2 ctl disable --now brpanel-api.service")
	if start3 < 0 || stop2 < 0 || start3 > stop2 {
		t.Fatalf("o servidor novo deve subir antes de o antigo parar:\n%s", got)
	}
	for _, want := range []string{"srv2 remove " + unit, "srv2 removeall " + d.Paths.AppDir("api")} {
		if !strings.Contains(got, want) {
			t.Errorf("faltou %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "srv3 ctl disable") || strings.Contains(got, "srv3 remove") {
		t.Errorf("o servidor novo não deveria ser limpo:\n%s", got)
	}
}

// A destination that cannot be reached leaves the app untouched where it was.
func TestMoveFailureKeepsTheOldServer(t *testing.T) {
	d, st, seq := moveDeployer(t)
	before := len(seq.l)
	if err := moveAndWait(t, d, "srv4"); err == nil {
		t.Fatal("deveria falhar com o servidor sem contato")
	}
	a, _ := st.Get("api")
	if a.Node != "srv2" {
		t.Fatalf("a app deveria voltar ao servidor antigo: %q", a.Node)
	}
	if strings.Contains(strings.Join(seq.l[before:], "\n"), "srv2 ctl disable") {
		t.Errorf("o servidor antigo não podia ser parado:\n%s", seq.text())
	}
	if a.Status != store.StatusFailed {
		t.Logf("status após falha: %s", a.Status)
	}
}

func TestMoveRefusals(t *testing.T) {
	d, st, _ := moveDeployer(t)
	if err := d.Move("api", "srv2", nil); err == nil || !strings.Contains(err.Error(), "já está") {
		t.Errorf("mesmo servidor: %v", err)
	}
	if err := d.Move("api", "nao-existe", nil); err == nil {
		t.Error("servidor inexistente deveria ser recusado")
	}
	if _, err := st.AddMount(store.Mount{App: "api", Name: "dados", Kind: store.MountVolume, Target: "data"}); err != nil {
		t.Fatal(err)
	}
	if err := d.CheckMove(mustApp(t, st, "api"), "srv3"); err != nil {
		t.Errorf("pasta guardada agora se move com a aplicação: %v", err)
	}
	dk := store.App{Name: "img", Repo: "x", Runtime: store.RuntimeDocker, Docker: store.DockerSpec{Source: "compose"}}
	if err := d.Movable(dk); err == nil {
		t.Error("docker compose não se move")
	}
	tpl := store.App{Name: "kuma", Repo: "template:uptime-kuma"}
	if err := d.Movable(tpl); err != nil {
		t.Errorf("modelo sem pasta guardada se move: %v", err)
	}
	if _, err := st.AddMount(store.Mount{App: "kuma", Name: "data", Kind: store.MountVolume, Target: "data"}); err == nil {
		if err := d.Movable(tpl); err != nil {
			t.Errorf("modelo com pasta guardada também se move (a pasta vai junto): %v", err)
		}
	}
}
