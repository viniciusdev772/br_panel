package agent

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/viniciusdev772/br_panel/internal/docker"
	"github.com/viniciusdev772/br_panel/internal/docker/dockertest"
	"github.com/viniciusdev772/br_panel/internal/node"
)

// The whole path of production: hub, mTLS, yamux stream, agent policy, daemon. The exec with
// stdin proves the half-close crosses a yamux stream.
func TestDockerThroughTheRealTunnel(t *testing.T) {
	hub, reg, addr := startHub(t)
	tok := invite(reg, "srv2")
	dir := t.TempDir()
	if _, err := Join(context.Background(), dir, addr, hub.ID.Pin(), tok, node.Hello{OS: "linux", Arch: "amd64"}); err != nil {
		t.Fatal(err)
	}
	fake := dockertest.New(t)
	fake.AddImage("nginx:alpine", dockertest.ImageSpec{ExposedPorts: []string{"80/tcp"}})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go Run(ctx, dir, func(c Config) http.Handler {
		return Handler(node.Local{}, Policy{Roots: c.Roots, DockerSocket: fake.Sock})
	})
	for deadline := time.Now().Add(10 * time.Second); !hub.Online("srv2"); {
		if time.Now().After(deadline) {
			t.Fatal("o agente não abriu o túnel")
		}
		time.Sleep(50 * time.Millisecond)
	}
	dd, ok := hub.Node("srv2").(node.DockerDialer)
	if !ok {
		t.Fatal("o nó remoto deve abrir conexões para o Docker")
	}
	dk := docker.NewWithDialer("srv2", dd.DialAgent)
	if _, err := dk.Ping(ctx); err != nil {
		t.Fatal(err)
	}
	cr, err := dk.CreateContainer(ctx, managedSpec("brp-loja-r1-0"))
	if err != nil {
		t.Fatal(err)
	}
	if err := dk.StartContainer(ctx, cr.ID); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	res, err := dk.Exec(ctx, cr.ID, docker.ExecSpec{Cmd: []string{"cat"}, Stdin: strings.NewReader("pelo túnel")}, &out, nil)
	if err != nil || res.ExitCode != 0 || out.String() != "pelo túnel" {
		t.Fatalf("exec: %+v %v %q", res, err, out.String())
	}
	if ok, why := hub.Node("srv2").(node.Prober).ProbeHTTP(ctx, node.ProbeReq{Addr: "8.8.8.8:80"}); ok || why == "" {
		t.Errorf("a sonda deveria recusar endereço público: %v %q", ok, why)
	}
	hub.Disconnect("srv2")
	if _, err := docker.NewWithDialer("srv2", dd.DialAgent).Ping(ctx); !errors.Is(err, docker.ErrNoDocker) {
		t.Errorf("sem túnel o Docker é desconhecido (ErrNoDocker): %v", err)
	}
}
