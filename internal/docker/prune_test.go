package docker_test

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/viniciusdev772/br_panel/internal/docker"
	"github.com/viniciusdev772/br_panel/internal/docker/dockertest"
)

func imageTags(t *testing.T, dk *docker.Client) []string {
	t.Helper()
	list, err := dk.ListImages(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, i := range list {
		if len(i.RepoTags) == 0 {
			out = append(out, "<dangling>")
		}
		out = append(out, i.RepoTags...)
	}
	return out
}

// pruneFixture has: a dangling image, a retired release image, an unused public image, an image
// kept by the caller and one used by a container.
func pruneFixture(t *testing.T) (*dockertest.Server, *docker.Client) {
	t.Helper()
	srv := dockertest.New(t)
	dk := srv.Client()
	ctx := context.Background()
	srv.AddImage("old:1", dockertest.ImageSpec{})
	id := srv.AddImage("new:1", dockertest.ImageSpec{})
	if err := dk.TagImage(ctx, id, "old", "1"); err != nil { // old:1 moves: the first image is dangling
		t.Fatal(err)
	}
	srv.AddImage("brpanel/loja:r1", dockertest.ImageSpec{})
	srv.AddImage("ghcr.io/x/unused:2", dockertest.ImageSpec{})
	srv.AddImage("keepme:3", dockertest.ImageSpec{})
	srv.AddImage("used:4", dockertest.ImageSpec{Cmd: []string{"sleep", "99"}})
	c, err := dk.CreateContainer(ctx, docker.ContainerSpec{Name: "uses-image", Image: "used:4"})
	if err != nil {
		t.Fatal(err)
	}
	if err := dk.StartContainer(ctx, c.ID); err != nil {
		t.Fatal(err)
	}
	return srv, dk
}

func TestPruneImagesKeepsReleaseImages(t *testing.T) {
	srv, dk := pruneFixture(t)
	ctx := context.Background()

	// Images only: the dangling one goes, and nothing else.
	res, err := dk.Prune(ctx, docker.PruneSpec{Images: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Images != 1 {
		t.Fatalf("images removed = %d, want 1 (%+v)", res.Images, res)
	}
	tags := imageTags(t, dk)
	if slices.Contains(tags, "<dangling>") || !slices.Contains(tags, "ghcr.io/x/unused:2") {
		t.Fatalf("tags after dangling prune: %v", tags)
	}
	// The list call asked the daemon for dangling images only.
	var asked bool
	for _, c := range srv.CallsTo("GET /images/json") {
		if strings.Contains(c.Query.Get("filters"), "dangling") {
			asked = true
		}
	}
	if !asked {
		t.Fatal("dangling filter not sent")
	}

	// All images: everything unused except brpanel/*, the caller's keep list and used images.
	_, err = dk.Prune(ctx, docker.PruneSpec{AllImages: true, KeepImage: func(i docker.ImageSummary) bool {
		return slices.Contains(i.RepoTags, "keepme:3")
	}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	tags = imageTags(t, dk)
	for _, want := range []string{"brpanel/loja:r1", "keepme:3", "used:4"} {
		if !slices.Contains(tags, want) {
			t.Errorf("%s was pruned; remaining %v", want, tags)
		}
	}
	for _, gone := range []string{"ghcr.io/x/unused:2", "new:1", "old:1"} {
		// new:1/old:1 are the same image after the retag; it is unused, so it goes too
		if slices.Contains(tags, gone) {
			t.Errorf("%s survived all-images; remaining %v", gone, tags)
		}
	}
}

func TestPruneBuildCacheFilters(t *testing.T) {
	srv := dockertest.New(t)
	dk := srv.Client()
	res, err := dk.Prune(context.Background(), docker.PruneSpec{BuildCache: true, UntilHours: 168}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.BuildCacheBytes != 2048 {
		t.Fatalf("reclaimed = %d", res.BuildCacheBytes)
	}
	calls := srv.CallsTo("POST /build/prune")
	if len(calls) != 1 {
		t.Fatalf("calls = %d", len(calls))
	}
	q := calls[0].Query
	if !strings.Contains(q.Get("filters"), `"until":["168h"]`) || q.Get("keep-storage") == "" {
		t.Fatalf("query = %v", q)
	}
	// Nothing else is touched by a build-cache prune.
	for _, c := range srv.Calls() {
		if c.Method == "DELETE" {
			t.Fatalf("unexpected delete %s", c.Path)
		}
	}
}

func TestPruneContainersOnlyOursNeverDatabases(t *testing.T) {
	srv := dockertest.New(t)
	dk := srv.Client()
	ctx := context.Background()
	srv.AddImage("a:1", dockertest.ImageSpec{Cmd: []string{"echo", "x"}})
	mk := func(name string, labels map[string]string) {
		c, err := dk.CreateContainer(ctx, docker.ContainerSpec{Name: name, Image: "a:1", Labels: labels})
		if err != nil {
			t.Fatal(err)
		}
		if err := dk.StartContainer(ctx, c.ID); err != nil {
			t.Fatal(err)
		}
		_, _ = dk.WaitContainer(ctx, c.ID, "")
	}
	mk("brp-job-1", map[string]string{"brpanel.managed": "1", "brpanel.kind": "job"})
	mk("brp-old-r1-0", map[string]string{"brpanel.managed": "1", "brpanel.kind": "app", "brpanel.app": "old"})
	mk("brp-live-r2-0", map[string]string{"brpanel.managed": "1", "brpanel.kind": "app", "brpanel.app": "live"})
	mk("brpaneldb-pg", map[string]string{"brpanel.managed": "1", "brpanel.kind": "db"})
	mk("someone-elses", nil)

	_, err := dk.Prune(ctx, docker.PruneSpec{Containers: true, KeepContainer: func(c docker.ContainerSummary) bool {
		return c.Labels["brpanel.app"] == "live"
	}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	left := srv.ContainerNames()
	want := []string{"brp-live-r2-0", "brpaneldb-pg", "someone-elses"}
	if !slices.Equal(left, want) {
		t.Fatalf("containers left = %v, want %v", left, want)
	}
}

func TestPruneVolumesSkipsPanelOnes(t *testing.T) {
	srv := dockertest.New(t)
	dk := srv.Client()
	ctx := context.Background()
	for name, labels := range map[string]map[string]string{
		"plain":       nil,
		"app-data":    {"brpanel.app": "loja"},
		"stack_db":    {"com.docker.compose.project": "brp-loja"},
		"other-stack": {"com.docker.compose.project": "mine"},
	} {
		if _, err := dk.CreateVolume(ctx, name, labels); err != nil {
			t.Fatal(err)
		}
	}
	// Without the Volumes flag nothing happens.
	if _, err := dk.Prune(ctx, docker.PruneSpec{Images: true, Containers: true}, nil); err != nil {
		t.Fatal(err)
	}
	if got := srv.CallsTo("DELETE /volumes"); len(got) != 0 {
		t.Fatalf("volumes touched without the flag: %d", len(got))
	}
	res, err := dk.Prune(ctx, docker.PruneSpec{Volumes: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Volumes != 2 {
		t.Fatalf("volumes removed = %d, want 2", res.Volumes)
	}
	vols, _ := dk.ListVolumes(ctx, nil)
	var names []string
	for _, v := range vols {
		names = append(names, v.Name)
	}
	slices.Sort(names)
	if !slices.Equal(names, []string{"app-data", "stack_db"}) {
		t.Fatalf("volumes left = %v", names)
	}
}

func TestPruneMinimumAge(t *testing.T) {
	srv := dockertest.New(t)
	dk := srv.Client()
	srv.AddImage("recent:1", dockertest.ImageSpec{})
	res, err := dk.Prune(context.Background(), docker.PruneSpec{AllImages: true, UntilHours: 24}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Images != 0 {
		t.Fatalf("a recent image was pruned: %+v", res)
	}
	res, err = dk.Prune(context.Background(), docker.PruneSpec{AllImages: true, UntilHours: 24, Now: func() time.Time { return time.Now().Add(48 * time.Hour) }}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Images != 1 {
		t.Fatalf("an old image survived: %+v", res)
	}
}
