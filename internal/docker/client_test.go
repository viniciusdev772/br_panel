package docker_test

import (
	"bytes"
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/viniciusdev772/br_panel/internal/docker"
	"github.com/viniciusdev772/br_panel/internal/docker/dockertest"
)

func TestAPINegotiation(t *testing.T) {
	cases := []struct {
		daemon  string
		want    string // version used in request paths; "" = refused
		wantErr string
	}{
		{"1.56", "1.44", ""},
		{"1.44", "1.44", ""},
		{"1.43", "1.43", ""}, // Ubuntu 22.04 docker.io
		{"1.41", "1.41", ""},
		{"1.40", "", "antiga"},
		{"1.24", "", "antiga"},
	}
	for _, c := range cases {
		t.Run(c.daemon, func(t *testing.T) {
			srv := dockertest.New(t)
			srv.SetAPIVersion(c.daemon)
			dk := srv.Client()
			info, err := dk.Ping(context.Background())
			if c.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), c.wantErr) {
					t.Fatalf("Ping err = %v, want %q", err, c.wantErr)
				}
				if errors.Is(err, docker.ErrNoDocker) {
					t.Fatal("an old daemon is not 'no docker'")
				}
				return
			}
			if err != nil || info.API != c.want || info.DaemonAPI != c.daemon {
				t.Fatalf("Ping = %+v, %v", info, err)
			}
			if _, err := dk.Info(context.Background()); err != nil {
				t.Fatal(err)
			}
			calls := srv.CallsTo("GET /info")
			if len(calls) != 1 || calls[0].Version != c.want {
				t.Fatalf("request version = %+v, want %s", calls, c.want)
			}
		})
	}
}

func TestLazyNegotiation(t *testing.T) {
	srv := dockertest.New(t)
	srv.SetAPIVersion("1.43")
	dk := srv.Client()
	if _, err := dk.Version(context.Background()); err != nil { // no explicit Ping
		t.Fatal(err)
	}
	if dk.APIVersion() != "1.43" {
		t.Fatalf("APIVersion = %q", dk.APIVersion())
	}
}

func TestNoDaemon(t *testing.T) {
	dir := t.TempDir()
	// 1. socket path that does not exist
	dk := docker.New(filepath.Join(dir, "missing.sock"))
	if _, err := dk.Ping(context.Background()); !errors.Is(err, docker.ErrNoDocker) {
		t.Fatalf("missing socket err = %v", err)
	}
	if _, err := dk.ListContainers(context.Background(), docker.ListOpts{}); !errors.Is(err, docker.ErrNoDocker) {
		t.Fatalf("ListContainers err = %v", err)
	}
	if dk.SocketExists() {
		t.Fatal("SocketExists true for a missing path")
	}
	// 2. a socket file nobody listens on (daemon stopped)
	p := filepath.Join(dir, "dead.sock")
	ln, err := net.Listen("unix", p)
	if err != nil {
		t.Fatal(err)
	}
	ln.(*net.UnixListener).SetUnlinkOnClose(false)
	ln.Close()
	dead := docker.New(p)
	if _, err := dead.Info(context.Background()); !errors.Is(err, docker.ErrNoDocker) {
		t.Fatalf("dead socket err = %v", err)
	}
	if !dead.SocketExists() {
		t.Fatal("SocketExists false for a leftover socket")
	}
	// 3. a regular file
	f := filepath.Join(dir, "file")
	if err := os.WriteFile(f, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := docker.New(f).Ping(context.Background()); !errors.Is(err, docker.ErrNoDocker) {
		t.Fatalf("regular file err = %v", err)
	}
}

func TestRecoversAfterDaemonReturns(t *testing.T) {
	srv := dockertest.New(t)
	dk := srv.Client()
	if _, err := dk.Ping(context.Background()); err != nil {
		t.Fatal(err)
	}
	srv.FailNext("GET /containers/json", 500, "boom")
	_, err := dk.ListContainers(context.Background(), docker.ListOpts{})
	var ae *docker.APIError
	if !errors.As(err, &ae) || ae.Status != 500 || ae.Message != "boom" {
		t.Fatalf("err = %v", err)
	}
	if _, err := dk.ListContainers(context.Background(), docker.ListOpts{}); err != nil {
		t.Fatalf("next call should work: %v", err)
	}
}

func TestErrorDecoding(t *testing.T) {
	srv := dockertest.New(t)
	dk := srv.Client()
	ctx := context.Background()
	_, err := dk.InspectContainer(ctx, "nope")
	var ae *docker.APIError
	if !errors.As(err, &ae) || ae.Status != 404 || !strings.Contains(ae.Message, "No such container") || !docker.IsNotFound(err) {
		t.Fatalf("404 err = %#v", err)
	}
	if !strings.Contains(err.Error(), "No such container") || !strings.Contains(err.Error(), "404") {
		t.Fatalf("Error() = %q", err.Error())
	}
	srv.FailNext("POST /containers/x/start", 304, "")
	if err := dk.StartContainer(ctx, "x"); err != nil {
		t.Fatalf("304 on start must be success: %v", err)
	}
	srv.FailNext("POST /containers/x/stop", 304, "")
	if err := dk.StopContainer(ctx, "x", 1); err != nil {
		t.Fatalf("304 on stop must be success: %v", err)
	}
	srv.FailNext("DELETE /containers/x", 409, "removal of container x is already in progress")
	if err := dk.RemoveContainer(ctx, "x", true, false); !docker.IsConflict(err) {
		t.Fatalf("409 err = %v", err)
	}
	srv.FailNext("POST /containers/create", 500, "oops")
	if _, err := dk.CreateContainer(ctx, docker.ContainerSpec{Image: "x"}); errors.Is(err, docker.ErrNoImage) {
		t.Fatal("a 500 is not ErrNoImage")
	}
	// a 404 that is not about an image must not match ErrNoImage
	srv.FailNext("POST /containers/create", 404, "network foo not found")
	if _, err := dk.CreateContainer(ctx, docker.ContainerSpec{Image: "x"}); errors.Is(err, docker.ErrNoImage) || !docker.IsNotFound(err) {
		t.Fatalf("network 404 err = %v", err)
	}
}

func TestDebugLogsMethodAndPathOnly(t *testing.T) {
	srv := dockertest.New(t)
	srv.AddRemoteImage("registry.example.com/team/app:1", dockertest.ImageSpec{})
	var dbg bytes.Buffer
	dk := srv.Client(docker.WithDebug(&dbg))
	err := dk.PullImage(context.Background(), "registry.example.com/team/app:1",
		&docker.Auth{Server: "registry.example.com", Username: "u", Password: "s3cr3t-pass"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = dk.ListContainers(context.Background(), docker.ListOpts{Filters: map[string][]string{"label": {"brpanel.app=zzz"}}})
	out := dbg.String()
	if !strings.Contains(out, "POST /v1.44/images/create") || !strings.Contains(out, "GET /v1.44/containers/json") {
		t.Fatalf("debug output:\n%s", out)
	}
	for _, bad := range []string{"s3cr3t-pass", "zzz", "fromImage", "?", "X-Registry-Auth"} {
		if strings.Contains(out, bad) {
			t.Fatalf("debug output leaks %q:\n%s", bad, out)
		}
	}
}

func TestFactoryReusesClientPerSocket(t *testing.T) {
	a, b := dockertest.New(t), dockertest.New(t)
	cur := a.Sock
	f := docker.Factory(func() string { return cur })
	c1, c2 := f(), f()
	if c1 != c2 {
		t.Fatal("the same socket must give the same client")
	}
	cur = b.Sock
	if c3 := f(); c3 == c1 || c3.Socket() != b.Sock {
		t.Fatal("a changed socket must give a new client")
	}
	cur = ""
	if f().Socket() != docker.DefaultSocket {
		t.Fatal("empty socket must mean the default")
	}
}

func TestVersionAtLeast(t *testing.T) {
	for _, c := range []struct {
		v, min string
		want   bool
	}{
		{"5.7.1", "2.24", true}, {"2.24.0", "2.24", true}, {"2.23.9", "2.24", false}, {"v2.30.1", "2.24", true},
		{"2.24.6-desktop.1", "2.24.6", true}, {"2.24.6+dev", "2.25", false}, {"", "2.24", false}, {"abc", "1", false},
		{"20.10.7", "20.10", true}, {"1.9", "1.10", false},
	} {
		if got := docker.VersionAtLeast(c.v, c.min); got != c.want {
			t.Errorf("VersionAtLeast(%q, %q) = %v", c.v, c.min, got)
		}
	}
}
