package dockertest

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/viniciusdev772/br_panel/internal/docker"
)

// Images that real-daemon tests may use (Docker Hub is rate limited on the dev boxes; these come
// from mirrors and are already present there).
const (
	Alpine = "mirror.gcr.io/library/alpine:3.20"
	Nginx  = "public.ecr.aws/docker/library/nginx:alpine"
)

// RequireDaemon returns a client for the machine's Docker daemon, or skips the test when none
// answers. Real-daemon tests must call it first.
func RequireDaemon(t testing.TB) *docker.Client {
	t.Helper()
	dk := docker.New("", docker.WithDataDir(t.TempDir()))
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := dk.Ping(ctx); err != nil {
		t.Skipf("sem daemon do Docker: %v", err)
	}
	return dk
}

// RealImage makes sure ref is present on the real daemon (pulling it when missing) and returns
// it; the test is skipped when it cannot be had (offline, rate limited).
func RealImage(t testing.TB, dk *docker.Client, ref string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	if ok, err := dk.ImageExists(ctx, ref); err == nil && ok {
		return ref
	}
	if err := dk.PullImage(ctx, ref, nil, nil); err != nil {
		t.Skipf("imagem %s indisponível: %v", ref, err)
	}
	return ref
}

// Label is the label every object a test creates on the real daemon carries.
func Label(t testing.TB) string { return "brpanel.test=" + t.Name() }

// Labels is Label as a map, ready for a ContainerSpec.
func Labels(t testing.TB) map[string]string { return map[string]string{"brpanel.test": t.Name()} }

// Unique returns prefix plus a random suffix: parallel packages share one daemon, so every name
// a test creates must be unique.
func Unique(prefix string) string {
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	return prefix + "-" + hex.EncodeToString(b)
}

// FreePort returns a TCP port on 127.0.0.1 that was free a moment ago (never in the panel's
// 3001-3999 app range: the OS picks from the ephemeral range).
func FreePort(t testing.TB) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

// Cleanup registers the removal of everything labelled brpanel.test=<t.Name()> on dk:
// containers (forced, with their anonymous volumes), networks, volumes and images. It runs with
// a context of its own, after the test.
func Cleanup(t testing.TB, dk *docker.Client) {
	t.Helper()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		f := map[string][]string{"label": {Label(t)}}
		if cs, err := dk.ListContainers(ctx, docker.ListOpts{All: true, Filters: f}); err == nil {
			for _, c := range cs {
				_ = dk.RemoveContainer(ctx, c.ID, true, true)
			}
		}
		if ns, err := dk.ListNetworks(ctx, f); err == nil {
			for _, n := range ns {
				for id := range n.Containers {
					_ = dk.DisconnectNetwork(ctx, n.ID, id, true)
				}
				_ = dk.RemoveNetwork(ctx, n.ID)
			}
		}
		if vs, err := dk.ListVolumes(ctx, f); err == nil {
			for _, v := range vs {
				_ = dk.RemoveVolume(ctx, v.Name, true)
			}
		}
		if is, err := dk.ListImages(ctx, f); err == nil {
			for _, i := range is {
				if len(i.RepoTags) == 0 && !strings.HasPrefix(i.ID, "sha256:") {
					continue
				}
				_, _ = dk.RemoveImage(ctx, i.ID, true)
			}
		}
	})
}
