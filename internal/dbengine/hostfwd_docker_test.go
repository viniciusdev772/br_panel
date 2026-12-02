package dbengine

import (
	"bytes"
	"context"
	"net"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/viniciusdev772/br_panel/internal/docker"
	"github.com/viniciusdev772/br_panel/internal/docker/dockertest"
)

// A container app joins only the host networks of the databases it references (fake daemon).
func TestContainerJoinsHostNetwork(t *testing.T) {
	f := newHostFixture(t)
	ctx := context.Background()
	dk := f.dk.Client()
	f.dk.AddImage(dockertest.Alpine, dockertest.ImageSpec{})
	hn, err := f.m.EnsureHostForward(ctx, f.db(t, "pg", 5433))
	if err != nil {
		t.Fatal(err)
	}
	other, err := f.m.EnsureHostNet(ctx, "other")
	if err != nil {
		t.Fatal(err)
	}
	c, err := dk.CreateContainer(ctx, docker.ContainerSpec{Name: "brp-x-r1-0", Image: dockertest.Alpine})
	if err != nil {
		t.Fatal(err)
	}
	if err := dk.ConnectNetwork(ctx, hn.Name, c.ID, nil); err != nil {
		t.Fatal(err)
	}
	if err := dk.ConnectNetwork(ctx, hn.Name, c.ID, nil); err != nil { // idempotent
		t.Fatal(err)
	}
	info, err := dk.InspectNetwork(ctx, hn.Name)
	if err != nil || len(info.Containers) != 1 {
		t.Fatalf("%+v %v", info, err)
	}
	if o, _ := dk.InspectNetwork(ctx, other.Name); len(o.Containers) != 0 {
		t.Error("o contêiner só pode estar na rede do banco que referencia")
	}
}

// Real daemon: a container on brpanel-hostdb-<x> reaches a listener on the gateway of that
// network. The forwarder itself needs systemd, so the test listens on the gateway directly.
func TestRealContainerReachesHostNetworkGateway(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("precisa de root para ouvir no gateway da bridge")
	}
	dk := dockertest.RequireDaemon(t)
	dockertest.Cleanup(t, dk)
	dockertest.RealImage(t, dk, dockertest.Alpine)
	ctx := context.Background()

	m := newTestManager(t)
	saved := ""
	m.SaveHostSubnet = func(c string) error { saved = c; return nil }
	m.Docker = func() *docker.Client { return dk }
	name := dockertest.Unique("tdb")
	hn, err := m.EnsureHostNet(ctx, name) // creates a real network; label for cleanup below
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { // runs before dockertest.Cleanup: free the network of its container first
		cs, _ := dk.ListContainers(context.Background(), docker.ListOpts{All: true, Filters: map[string][]string{"label": {dockertest.Label(t)}}})
		for _, c := range cs {
			_ = dk.RemoveContainer(context.Background(), c.ID, true, true)
		}
		_ = dk.RemoveNetwork(context.Background(), hn.Name)
	})
	if saved == "" {
		t.Error("a faixa deveria ter sido persistida")
	}
	ln, err := net.Listen("tcp4", net.JoinHostPort(hn.Gateway, "0"))
	if err != nil {
		t.Skipf("não consegui ouvir no gateway %s: %v", hn.Gateway, err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	port := ln.Addr().(*net.TCPAddr).Port

	c, err := dk.CreateContainer(ctx, docker.ContainerSpec{
		Name: dockertest.Unique("brp-t"), Image: dockertest.Alpine, Network: hn.Name,
		Cmd: []string{"sleep", "60"}, Labels: dockertest.Labels(t),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := dk.StartContainer(ctx, c.ID); err != nil {
		t.Fatal(err)
	}
	ectx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	var out bytes.Buffer
	res, err := dk.Exec(ectx, c.ID, docker.ExecSpec{Cmd: []string{"nc", "-z", "-w", "3", hn.Gateway, strconv.Itoa(port)}}, &out, &out)
	if err != nil || res.ExitCode != 0 {
		t.Errorf("nc para %s:%d: exit %d err %v\n%s", hn.Gateway, port, res.ExitCode, err, out.String())
	}
}
