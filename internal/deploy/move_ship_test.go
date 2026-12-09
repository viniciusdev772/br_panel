package deploy

import (
	"context"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/viniciusdev772/br_panel/internal/agent"
	"github.com/viniciusdev772/br_panel/internal/docker"
	"github.com/viniciusdev772/br_panel/internal/docker/dockertest"
	"github.com/viniciusdev772/br_panel/internal/githubapp"
	"github.com/viniciusdev772/br_panel/internal/node"
	"github.com/viniciusdev772/br_panel/internal/secretbox"
	"github.com/viniciusdev772/br_panel/internal/settings"
	"github.com/viniciusdev772/br_panel/internal/store"
)

type moveShipEnv struct {
	d      *Deployer
	st     *store.Store
	local  *dockertest.Server
	remote *dockertest.Server
}

func newMoveShipEnv(t *testing.T, remoteArch string) *moveShipEnv {
	t.Helper()
	fakeNginxTools(t)
	dir := t.TempDir()
	for _, sub := range []string{"logs", "env", "apps", "tmp"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o750); err != nil {
			t.Fatal(err)
		}
	}
	st, err := store.Open(filepath.Join(dir, "move-ship.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	box, err := secretbox.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	st.UseKey(box)

	if err := st.AddNode(store.Node{Name: "srv2", CertFP: "fp2", PublicIP: "192.0.2.20"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AssignWGIP("srv2"); err != nil {
		t.Fatal(err)
	}
	if err := st.SetNodeWGKey("srv2", "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="); err != nil {
		t.Fatal(err)
	}

	localDk := dockertest.New(t)
	remoteDk := dockertest.New(t)
	remoteDk.Arch = remoteArch

	// Probe dial succeeds immediately against the fake container IP.
	probeDial := func(_ context.Context, _, _ string) (net.Conn, error) {
		a, b := net.Pipe()
		_ = b.Close()
		return a, nil
	}
	h := agent.Handler(node.Local{}, agent.Policy{
		Roots:        []string{t.TempDir()},
		DockerSocket: remoteDk.Sock,
		ProbeDial:    probeDial,
	})
	hs := httptest.NewServer(h)
	t.Cleanup(hs.Close)
	addr := strings.TrimPrefix(hs.URL, "http://")
	rem := node.NewRemote("srv2", func(ctx context.Context) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", addr)
	})
	remDkClient := docker.NewWithDialer("srv2", rem.DialAgent)

	set := settings.Default()
	set.AppUser = "brapp"
	set.NginxDir = filepath.Join(dir, "nginx")
	set.AcmeRoot = filepath.Join(dir, "acme")
	set.CertDir = filepath.Join(dir, "certs")
	set.AcmeEmail = ""
	set.DockerDrainSeconds = "0"
	set.DockerBlockMetadata = ""

	d := New(st, dir, func() settings.Settings { return set }, func() *githubapp.Client { return nil })
	d.Docker = func() *docker.Client { return localDk.Client() }
	d.Servers = func(name string) node.Node {
		if name == "srv2" {
			return rem
		}
		return nil
	}
	d.DockerAt = func(name string) *docker.Client {
		if name == "srv2" {
			return remDkClient
		}
		return nil
	}
	d.dk.dial = probeDial
	d.dk.every = 5 * time.Millisecond
	d.dk.stable = 5 * time.Millisecond
	d.dk.grace = 5 * time.Millisecond
	d.watchTimes = portWatch{site: 10 * time.Millisecond, idle: 10 * time.Millisecond}

	return &moveShipEnv{d: d, st: st, local: localDk, remote: remoteDk}
}

func TestMoveDockerAppShipsReadyImageWithoutRebuilding(t *testing.T) {
	e := newMoveShipEnv(t, "amd64")

	// A dockerfile app whose repo does not exist: moving MUST succeed by shipping the ready
	// active release image from local to srv2 without cloning or building.
	wantID := e.local.AddImage("brpanel/loja:r1", dockertest.ImageSpec{Arch: "amd64", ExposedPorts: []string{"3000/tcp"}})
	app := store.App{
		Name: "loja", Repo: "https://github.com/exemplo/nao-existe", Branch: "main",
		Port: 3100, Domain: "loja.example.com", Replicas: 1,
		Runtime: store.RuntimeDocker,
		Docker:  store.DockerSpec{Source: "dockerfile", ContainerPort: 3000, Stride: 1, HealthTimeout: 10},
	}
	if err := e.st.Create(app); err != nil {
		t.Fatal(err)
	}
	rel, err := e.st.BeginRelease("loja", "deploy inicial", "abc1234", "msg inicial", snapshotOf(app))
	if err != nil {
		t.Fatal(err)
	}
	if err := e.st.FinishRelease(rel.ID, store.ReleaseBuilding, "brpanel/loja:r1", wantID, ""); err != nil {
		t.Fatal(err)
	}
	if err := e.st.ActivateRelease("loja", rel.ID, 0, 1, 1); err != nil {
		t.Fatal(err)
	}
	e.st.FinishDeploy("loja", true)

	done := make(chan error, 1)
	if err := e.d.Move("loja", "srv2", func(err error) { done <- err }); err != nil {
		t.Fatalf("Move: %v", err)
	}
	if err := <-done; err != nil {
		logText, _ := os.ReadFile(e.d.Paths.LogFile("loja"))
		t.Fatalf("Move falhou: %v\nlog:\n%s", err, logText)
	}

	got, _ := e.st.Get("loja")
	if got.Node != "srv2" || got.Status != store.StatusDeployed {
		t.Fatalf("app após move: node=%q status=%q", got.Node, got.Status)
	}
	if len(e.remote.CallsTo("POST /images/load")) == 0 {
		t.Fatal("esperava POST /images/load no destino (envio de imagem pronta)")
	}
	gotID, _, err := e.remote.Client().ImageMeta(context.Background(), "brpanel/loja:r2")
	if err != nil || gotID != wantID {
		t.Fatalf("imagem da nova release no destino: id=%q err=%v, quero %q", gotID, err, wantID)
	}
	logText, _ := os.ReadFile(e.d.Paths.LogFile("loja"))
	if !strings.Contains(string(logText), "enviada para srv2") {
		t.Fatalf("log do move deveria registrar o envio da imagem:\n%s", logText)
	}
}

func TestMoveDockerAppFallsBackWhenShipFails(t *testing.T) {
	e := newMoveShipEnv(t, "arm64") // mismatched arch forces ShipImage to fail

	oldID := e.local.AddImage("brpanel/site:r1", dockertest.ImageSpec{Arch: "amd64", ExposedPorts: []string{"80/tcp"}})
	// Fallback pulls nginx:1.27 on the arm64 destination.
	e.remote.AddRemoteImage("nginx:1.27", dockertest.ImageSpec{Arch: "arm64", ExposedPorts: []string{"80/tcp"}})

	app := store.App{
		Name: "site", Port: 3200, Domain: "site.example.com", Replicas: 1,
		Runtime: store.RuntimeDocker,
		Docker:  store.DockerSpec{Source: "image", Image: "nginx:1.27", ContainerPort: 80, Stride: 1, HealthTimeout: 10},
	}
	if err := e.st.Create(app); err != nil {
		t.Fatal(err)
	}
	rel, err := e.st.BeginRelease("site", "deploy inicial", "", "", snapshotOf(app))
	if err != nil {
		t.Fatal(err)
	}
	if err := e.st.FinishRelease(rel.ID, store.ReleaseBuilding, "brpanel/site:r1", oldID, ""); err != nil {
		t.Fatal(err)
	}
	if err := e.st.ActivateRelease("site", rel.ID, 0, 1, 1); err != nil {
		t.Fatal(err)
	}
	e.st.FinishDeploy("site", true)

	done := make(chan error, 1)
	if err := e.d.Move("site", "srv2", func(err error) { done <- err }); err != nil {
		t.Fatalf("Move: %v", err)
	}
	if err := <-done; err != nil {
		logText, _ := os.ReadFile(e.d.Paths.LogFile("site"))
		t.Fatalf("Move com fallback falhou: %v\nlog:\n%s", err, logText)
	}

	got, _ := e.st.Get("site")
	if got.Node != "srv2" || got.Status != store.StatusDeployed {
		t.Fatalf("app após fallback move: node=%q status=%q", got.Node, got.Status)
	}
	if len(e.remote.CallsTo("POST /images/create")) == 0 {
		t.Fatal("esperava fallback para pull (POST /images/create) no destino")
	}
	logText, _ := os.ReadFile(e.d.Paths.LogFile("site"))
	if !strings.Contains(string(logText), "AVISO: não foi possível enviar a imagem pronta") {
		t.Fatalf("log deveria avisar sobre o fallback:\n%s", logText)
	}
}
