package deploy

import (
	"context"
	"errors"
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
	"github.com/viniciusdev772/br_panel/internal/node"
	"github.com/viniciusdev772/br_panel/internal/store"
)

// remoteRig is the dockerRig plus a second server: its own fake daemon, served by a real agent
// handler, reached through node.Remote and docker.NewWithDialer like in production (only the
// yamux tunnel is replaced by a TCP listener).
type remoteRig struct {
	*dockerRig
	far *dockertest.Server // the daemon of server srv2
}

func newRemoteRig(t *testing.T) *remoteRig {
	t.Helper()
	r := &remoteRig{dockerRig: newDockerRig(t), far: dockertest.New(t)}
	r.far.AddRemoteImage("nginx:alpine", dockertest.ImageSpec{ExposedPorts: []string{"80/tcp"}})
	ts := httptest.NewServer(agent.Handler(node.Local{}, agent.Policy{
		Roots:        []string{r.d.DataDir},
		DockerSocket: r.far.Sock,
		// Containers have no real address here: every probe reaches the rig's listener.
		ProbeDial: func(ctx context.Context, network, addr string) (net.Conn, error) {
			return r.d.dk.dial(ctx, network, addr)
		},
	}))
	t.Cleanup(ts.Close)
	dial := func(ctx context.Context) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", ts.Listener.Addr().String())
	}
	remote := node.NewRemote("srv2", dial)
	pool := &docker.Pool{Dialer: func(string) func(context.Context) (net.Conn, error) {
		return func(ctx context.Context) (net.Conn, error) { return remote.DialAgent(ctx) }
	}}
	r.d.Servers = func(string) node.Node { return remote }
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

func (r *remoteRig) createRemote(t *testing.T, a store.App) store.App {
	a.Node = "srv2"
	return r.create(t, a)
}

// An image app on another server: the containers run in that server's daemon, the port is bound
// to its private address, the vhost points there, the next deploy switches blue/green, and
// nothing touches this server's Docker.
func TestRemoteDockerImageDeployEndToEnd(t *testing.T) {
	r := newRemoteRig(t)
	r.createRemote(t, store.App{Name: "loja", Port: 3300, Domain: "loja.example.com"})

	log, err := r.deploy(t, "loja")
	if err != nil {
		t.Fatalf("deploy: %v\n%s", err, log)
	}
	if names := r.far.ContainerNames(); len(names) != 1 || names[0] != "brp-loja-r1-0" {
		t.Fatalf("contêineres no servidor remoto: %v\n%s", names, log)
	}
	if len(r.srv.ContainerNames()) != 0 {
		t.Fatalf("o Docker deste servidor não pode ser tocado: %v", r.srv.ContainerNames())
	}
	create := r.far.CallsTo("POST /containers/create")
	if len(create) != 1 || !strings.Contains(string(create[0].Body), `"HostIp":"10.77.0.2"`) {
		t.Fatalf("a porta deve ser publicada no endereço da rede privada: %s", create[len(create)-1].Body)
	}
	if imgs := r.far.CallsTo("POST /images/create"); len(imgs) == 0 {
		t.Error("a imagem deve ser baixada pelo Docker do servidor remoto")
	}
	vh, err := os.ReadFile(filepath.Join(r.d.Settings().NginxDir, "brpanel-loja.conf"))
	if err != nil || !strings.Contains(string(vh), "10.77.0.2:") {
		t.Fatalf("o vhost deve apontar para a rede privada: %v\n%s", err, vh)
	}
	if st := r.d.State(remoteApp(t, r, "loja")); st != "active" {
		t.Errorf("estado = %q", st)
	}

	// Second deploy: blue/green on the other block of ports; the old release goes away.
	if log, err = r.deploy(t, "loja"); err != nil {
		t.Fatalf("segundo deploy: %v\n%s", err, log)
	}
	if names := r.far.ContainerNames(); len(names) != 1 || names[0] != "brp-loja-r2-0" {
		t.Fatalf("depois do segundo deploy: %v\n%s", names, log)
	}

	// Gone from the daemon while the panel was away: a reconcile pass brings it back.
	_ = r.far.Client().RemoveContainer(context.Background(), "brp-loja-r2-0", true, false)
	r.d.ReconcileOnce(context.Background())
	if names := r.far.ContainerNames(); len(names) != 1 || names[0] != "brp-loja-r2-0" {
		t.Fatalf("reconcile: %v", names)
	}
}

func remoteApp(t *testing.T, r *remoteRig, name string) store.App {
	t.Helper()
	a, ok := r.st.Get(name)
	if !ok {
		t.Fatal("app sumiu")
	}
	return a
}

// What still stays on this server: compose (it reads and writes the checkout and the volume
// folders from the panel's file system), storage, and databases of the panel's own server.
func TestRemoteDockerRefusesWhatItCannotDo(t *testing.T) {
	r := newRemoteRig(t)
	if err := r.st.CreateDatabase(store.Database{Name: "pg", Kind: "postgres", Port: 5433, Username: "u", Password: "pw", DBName: "app"}); err != nil {
		t.Fatal(err)
	}
	for name, a := range map[string]store.App{
		"compose": {Name: "a2", Port: 3311, Docker: store.DockerSpec{Source: "compose"}},
		"banco":   {Name: "a3", Port: 3312, Env: "DB=${{pg.URL}}"},
	} {
		if err := r.d.CheckRemoteDocker(withNode(a)); err == nil {
			t.Errorf("%s: deveria ser recusado", name)
		}
	}
	for name, a := range map[string]store.App{
		"imagem pronta": {Name: "ok", Runtime: store.RuntimeDocker, Docker: store.DockerSpec{Source: "image"}},
		"dockerfile":    {Name: "a1", Port: 3310, Docker: store.DockerSpec{Source: "dockerfile"}},
		"automática":    {Name: "a5", Port: 3314, Docker: store.DockerSpec{Source: "auto"}},
		"porta extra":   {Name: "a4", Port: 3313, Docker: store.DockerSpec{Publish: []store.PublishedPort{{Host: 9000, Container: 9000}}}},
	} {
		if err := r.d.CheckRemoteDocker(withNode(a)); err != nil {
			t.Errorf("%s deveria passar: %v", name, err)
		}
	}
	a := r.createRemote(t, store.App{Name: "c1", Port: 3320, Docker: store.DockerSpec{Source: "compose", ComposeInline: "services: {}", Image: "x"}})
	_ = a
	if _, err := r.deploy(t, "c1"); err == nil || !errors.Is(err, ErrRemoteDockerSource) {
		t.Errorf("deploy com compose: %v", err)
	}
	// Nothing was built or started anywhere.
	if len(r.far.ContainerNames()) != 0 || len(r.srv.ContainerNames()) != 0 {
		t.Error("nada deveria ter sido criado")
	}
}

func withNode(a store.App) store.App {
	a.Node = "srv2"
	if a.Runtime == "" {
		a.Runtime = store.RuntimeDocker
	}
	if a.Docker.Source == "" {
		a.Docker.Source = "image"
	}
	return a
}

// A server without contact is "unknown": nothing is judged, nothing is removed, and the deploy
// says why.
func TestRemoteDockerUnreachableJudgesNothing(t *testing.T) {
	r := newRemoteRig(t)
	r.createRemote(t, store.App{Name: "loja", Port: 3330})
	if _, err := r.deploy(t, "loja"); err != nil {
		t.Fatal(err)
	}
	down := docker.NewWithDialer("srv2", func(context.Context) (net.Conn, error) { return nil, node.ErrUnreachable })
	r.d.DockerAt = func(string) *docker.Client { return down }
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	r.d.ReconcileOnce(ctx)
	r.d.janitorNodes(ctx)
	if names := r.far.ContainerNames(); len(names) != 1 {
		t.Fatalf("sem contato, nada pode ser removido nem recriado: %v", names)
	}
	if st := r.d.State(remoteApp(t, r, "loja")); st != "unknown" {
		t.Errorf("estado sem contato = %q, queria unknown", st)
	}
	_, err := r.deploy(t, "loja")
	if err == nil || !strings.Contains(err.Error(), "srv2") {
		t.Errorf("o deploy deve dizer qual servidor não responde: %v", err)
	}
}
