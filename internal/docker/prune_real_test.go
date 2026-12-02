package docker_test

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/viniciusdev772/br_panel/internal/docker"
	"github.com/viniciusdev772/br_panel/internal/docker/dockertest"
)

// importImage makes a tiny image from a tarball with unique content through `docker import` and
// returns its ID; ref may be empty (the image is then untagged, i.e. dangling).
func importImage(t *testing.T, ref string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "marca"), []byte(dockertest.Unique("conteudo")), 0o644); err != nil {
		t.Fatal(err)
	}
	var tarball bytes.Buffer
	tar := exec.Command("tar", "cf", "-", "-C", dir, ".")
	tar.Stdout = &tarball
	if err := tar.Run(); err != nil {
		t.Skipf("sem tar: %v", err)
	}
	args := []string{"import", "-"}
	if ref != "" {
		args = append(args, ref)
	}
	imp := exec.Command("docker", args...)
	imp.Stdin = &tarball
	out, err := imp.Output()
	if err != nil {
		t.Skipf("docker import falhou: %v", err)
	}
	return strings.TrimSpace(string(out))
}

// Real daemon: a dangling image created by the test goes away, and a retired release image
// (brpanel/<app>:rN with no container) survives even "all images".
func TestRealPruneKeepsReleaseImages(t *testing.T) {
	dk := dockertest.RequireDaemon(t)
	ctx := context.Background()
	dangling := importImage(t, "")
	release := dockertest.Unique("brpanel/brptest-prune") + ":r1"
	releaseID := importImage(t, release)
	t.Cleanup(func() {
		_, _ = dk.RemoveImage(context.Background(), dangling, true)
		_, _ = dk.RemoveImage(context.Background(), release, true)
	})
	// Only the two images of this test are candidates: other tests share the daemon.
	only := func(i docker.ImageSummary) bool { return i.ID != dangling && i.ID != releaseID }

	res, err := dk.Prune(ctx, docker.PruneSpec{Images: true, KeepImage: only}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Images != 1 {
		t.Fatalf("removed %d images, want the 1 dangling one: %+v", res.Images, res)
	}
	if ok, _ := dk.ImageExists(ctx, dangling); ok {
		t.Fatal("the dangling image survived")
	}
	if _, err := dk.Prune(ctx, docker.PruneSpec{AllImages: true, KeepImage: only}, nil); err != nil {
		t.Fatal(err)
	}
	if ok, err := dk.ImageExists(ctx, release); err != nil || !ok {
		t.Fatalf("the retired release image was pruned: %v %v", ok, err)
	}
}
