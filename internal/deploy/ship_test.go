package deploy

import (
	"bytes"
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/viniciusdev772/br_panel/internal/agent"
	"github.com/viniciusdev772/br_panel/internal/docker"
	"github.com/viniciusdev772/br_panel/internal/docker/dockertest"
	"github.com/viniciusdev772/br_panel/internal/githubapp"
	"github.com/viniciusdev772/br_panel/internal/node"
	"github.com/viniciusdev772/br_panel/internal/settings"
	"github.com/viniciusdev772/br_panel/internal/store"
)

type shipFixture struct {
	d     *Deployer
	local *dockertest.Server
	srv2  *dockertest.Server
	srv3  *dockertest.Server
}

func newShipFixture(t *testing.T) *shipFixture {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "ship.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })

	localDk := dockertest.New(t)
	srv2Dk := dockertest.New(t)
	srv3Dk := dockertest.New(t)

	remotes := map[string]*node.Remote{}
	dkClients := map[string]*docker.Client{}
	for name, dk := range map[string]*dockertest.Server{"srv2": srv2Dk, "srv3": srv3Dk} {
		h := agent.Handler(node.Local{}, agent.Policy{Roots: []string{t.TempDir()}, DockerSocket: dk.Sock})
		hs := httptest.NewServer(h)
		t.Cleanup(hs.Close)
		addr := strings.TrimPrefix(hs.URL, "http://")
		dial := func(ctx context.Context) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "tcp", addr)
		}
		rem := node.NewRemote(name, dial)
		remotes[name] = rem
		dkClients[name] = docker.NewWithDialer(name, rem.DialAgent)
	}

	set := settings.Default()
	d := New(st, dir, func() settings.Settings { return set }, func() *githubapp.Client { return nil })
	d.Docker = func() *docker.Client { return localDk.Client() }
	d.Servers = func(name string) node.Node { return remotes[name] }
	d.DockerAt = func(name string) *docker.Client { return dkClients[name] }

	return &shipFixture{d: d, local: localDk, srv2: srv2Dk, srv3: srv3Dk}
}

func TestShipImageAllDirectionsAndSkipWhenPresent(t *testing.T) {
	f := newShipFixture(t)
	ctx := context.Background()
	wantID := f.local.AddImage("brpanel/loja:r2", dockertest.ImageSpec{Arch: "amd64", ExposedPorts: []string{"3000/tcp"}})

	// 1. Local (panel) -> Remote (srv2)
	var log bytes.Buffer
	if err := f.d.ShipImage(ctx, &log, "", "srv2", "brpanel/loja:r2"); err != nil {
		t.Fatalf("ShipImage(local->srv2): %v\n%s", err, log.String())
	}
	if !strings.Contains(log.String(), "enviada para srv2") {
		t.Fatalf("log sem resumo de tamanho/tempo:\n%s", log.String())
	}
	if gotID, _, err := f.srv2.Client().ImageMeta(ctx, "brpanel/loja:r2"); err != nil || gotID != wantID {
		t.Fatalf("srv2 ImageMeta = (%q, %v), quero %q", gotID, err, wantID)
	}

	// 2. Skip when destination already has the exact same ID (no /images/load call).
	before := len(f.srv2.CallsTo("POST /images/load"))
	log.Reset()
	if err := f.d.ShipImage(ctx, &log, "", "srv2", "brpanel/loja:r2"); err != nil {
		t.Fatalf("ShipImage repetido: %v", err)
	}
	if len(f.srv2.CallsTo("POST /images/load")) != before {
		t.Fatal("não deveria reenviar imagem que já existe com o mesmo ID no destino")
	}
	if !strings.Contains(log.String(), "envio dispensado") {
		t.Fatalf("log deveria avisar envio dispensado:\n%s", log.String())
	}

	// 3. Remote (srv2) -> Remote (srv3), streamed through the panel.
	log.Reset()
	if err := f.d.ShipImage(ctx, &log, "srv2", "srv3", "brpanel/loja:r2"); err != nil {
		t.Fatalf("ShipImage(srv2->srv3): %v\n%s", err, log.String())
	}
	if gotID, _, err := f.srv3.Client().ImageMeta(ctx, "brpanel/loja:r2"); err != nil || gotID != wantID {
		t.Fatalf("srv3 ImageMeta = (%q, %v), quero %q", gotID, err, wantID)
	}

	// 4. Remote (srv3) -> Local (panel) for a new image built on srv3.
	wantID3 := f.srv3.AddImage("brpanel/api:r9", dockertest.ImageSpec{Arch: "amd64"})
	log.Reset()
	if err := f.d.ShipImage(ctx, &log, "srv3", "", "brpanel/api:r9"); err != nil {
		t.Fatalf("ShipImage(srv3->local): %v\n%s", err, log.String())
	}
	if gotID, _, err := f.local.Client().ImageMeta(ctx, "brpanel/api:r9"); err != nil || gotID != wantID3 {
		t.Fatalf("local ImageMeta = (%q, %v), quero %q", gotID, err, wantID3)
	}
}

func TestShipImageRefusesMismatchedArchAndForeignRef(t *testing.T) {
	f := newShipFixture(t)
	ctx := context.Background()
	f.srv2.Arch = "arm64"
	f.local.AddImage("brpanel/loja:r1", dockertest.ImageSpec{Arch: "amd64"})

	var log bytes.Buffer
	err := f.d.ShipImage(ctx, &log, "", "srv2", "brpanel/loja:r1")
	if err == nil || !strings.Contains(err.Error(), "arquitetura incompatível") {
		t.Fatalf("arquitetura diferente deveria dar erro claro, veio: %v", err)
	}
	if len(f.srv2.CallsTo("POST /images/load")) != 0 {
		t.Fatal("não deveria tentar importar imagem de arquitetura incompatível")
	}

	// Non-brpanel ref must be rejected before contacting any daemon.
	if err := f.d.ShipImage(ctx, &log, "", "srv2", "nginx:1.27"); err == nil {
		t.Fatal("ShipImage com imagem fora de brpanel/ deveria ser recusado")
	}
}

func TestShipImageDaemonErrorPropagates(t *testing.T) {
	f := newShipFixture(t)
	ctx := context.Background()
	f.local.AddImage("brpanel/loja:r1", dockertest.ImageSpec{Arch: "amd64"})
	f.srv2.FailNext("POST /images/load", http.StatusInternalServerError, "no space left on device")

	var log bytes.Buffer
	err := f.d.ShipImage(ctx, &log, "", "srv2", "brpanel/loja:r1")
	if err == nil || !strings.Contains(err.Error(), "no space left") {
		t.Fatalf("esperava erro do daemon de destino, veio: %v", err)
	}
}
