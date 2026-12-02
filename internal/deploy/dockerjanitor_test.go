package deploy

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/viniciusdev772/br_panel/internal/docker"
	"github.com/viniciusdev772/br_panel/internal/docker/dockertest"
	"github.com/viniciusdev772/br_panel/internal/settings"
	"github.com/viniciusdev772/br_panel/internal/store"
)

// janitorFixture has an app with a retired and an active release, an image only a release row
// protects, a dangling image, an unused public image and a volume.
func janitorFixture(t *testing.T) (*Deployer, *store.Store, *dockertest.Server) {
	t.Helper()
	d, st := mountDeployer(t)
	fake := dockertest.New(t)
	d.Docker = func() *docker.Client { return fake.Client() }
	set := settings.Default()
	set.DockerPrune = "weekly"
	d.Settings = func() settings.Settings { return set }

	if err := st.Create(store.App{Name: "loja", Repo: "-", Branch: "main", Port: 3100, Runtime: store.RuntimeDocker,
		Docker: store.DockerSpec{Source: "image", Image: "mirror.gcr.io/library/nginx:1"}}); err != nil {
		t.Fatal(err)
	}
	fake.AddImage("brpanel/loja:r1", dockertest.ImageSpec{})
	id2 := fake.AddImage("brpanel/loja:r2", dockertest.ImageSpec{})
	// The release row points at an image ID that carries no brpanel/ tag at all.
	idUpstream := fake.AddImage("mirror.gcr.io/library/nginx:1", dockertest.ImageSpec{})
	for seq, img := range []struct{ tag, id string }{{"brpanel/loja:r1", ""}, {"brpanel/loja:r2", id2}} {
		rel, err := st.BeginRelease("loja", "deploy", "", "", store.ReleaseSnapshot{})
		if err != nil {
			t.Fatal(err)
		}
		status := store.ReleaseRetired
		if seq == 1 {
			status = store.ReleaseActive
		}
		if err := st.FinishRelease(rel.ID, status, img.tag, idUpstream, ""); err != nil {
			t.Fatal(err)
		}
		if seq == 1 {
			if err := st.ActivateRelease("loja", rel.ID, 0, 1, 1); err != nil {
				t.Fatal(err)
			}
		}
	}
	fake.AddImage("old:1", dockertest.ImageSpec{})
	ext := fake.AddImage("ext:1", dockertest.ImageSpec{})
	if err := fake.Client().TagImage(context.Background(), ext, "old", "1"); err != nil { // old:1 -> dangling
		t.Fatal(err)
	}
	fake.AddImage("ghcr.io/o/unused:9", dockertest.ImageSpec{})
	if _, err := fake.Client().CreateVolume(context.Background(), "plain-vol", nil); err != nil {
		t.Fatal(err)
	}
	return d, st, fake
}

func remainingTags(t *testing.T, fake *dockertest.Server) []string {
	t.Helper()
	list, err := fake.Client().ListImages(context.Background(), nil)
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

func TestPruneDockerAllImagesKeepsReleaseWindow(t *testing.T) {
	d, _, fake := janitorFixture(t)
	if _, err := d.PruneDocker(context.Background(), docker.PruneSpec{AllImages: true}, nil); err != nil {
		t.Fatal(err)
	}
	tags := remainingTags(t, fake)
	for _, want := range []string{"brpanel/loja:r1", "brpanel/loja:r2", "mirror.gcr.io/library/nginx:1"} {
		if !slices.Contains(tags, want) {
			t.Errorf("%s was pruned: %v", want, tags)
		}
	}
	for _, gone := range []string{"<dangling>", "ghcr.io/o/unused:9"} {
		if slices.Contains(tags, gone) {
			t.Errorf("%s survived: %v", gone, tags)
		}
	}
}

func TestPruneDockerRefusesWhileDeploying(t *testing.T) {
	d, _, fake := janitorFixture(t)
	d.runs["web"] = &run{}
	if _, err := d.PruneDocker(context.Background(), docker.PruneSpec{Images: true}, nil); err != ErrDockerBusy {
		t.Fatalf("err = %v", err)
	}
	if got := fake.CallsTo("DELETE /images"); len(got) != 0 {
		t.Fatalf("deleted %d images during a deploy", len(got))
	}
}

func TestJanitorTickScheduleAndSafeScopes(t *testing.T) {
	d, st, fake := janitorFixture(t)
	d.dkw.diskFree = func() (uint64, uint64) { return 500 << 30, 1000 << 30 }
	ctx := context.Background()
	d.dkw.now = func() time.Time { return time.Now().Add(30 * 24 * time.Hour) } // everything is "old"
	now := time.Now()

	d.janitorTick(ctx, now)
	tags := remainingTags(t, fake)
	if slices.Contains(tags, "<dangling>") {
		t.Fatalf("dangling image survived the scheduled prune: %v", tags)
	}
	if !slices.Contains(tags, "ghcr.io/o/unused:9") || !slices.Contains(tags, "brpanel/loja:r1") {
		t.Fatalf("scheduled prune is too aggressive: %v", tags)
	}
	if vols, _ := fake.Client().ListVolumes(ctx, nil); len(vols) != 1 {
		t.Fatalf("the scheduler touched volumes: %v", vols)
	}
	ev, ok := st.LastEvent("docker", "prune")
	if !ok || ev.Level != "info" {
		t.Fatalf("no prune event: %+v", ev)
	}

	// Not due again within the week; due after it.
	n := len(fake.CallsTo("GET /images/json"))
	d.janitorTick(ctx, now.Add(24*time.Hour))
	if len(fake.CallsTo("GET /images/json")) != n {
		t.Fatal("pruned again before the weekly interval")
	}
}

func TestJanitorTickSkipsWhileBusyAndWhenOff(t *testing.T) {
	d, _, fake := janitorFixture(t)
	d.dkw.diskFree = func() (uint64, uint64) { return 500 << 30, 1000 << 30 }
	d.runs["web"] = &run{}
	d.janitorTick(context.Background(), time.Now())
	if len(fake.CallsTo("GET /images/json")) != 0 {
		t.Fatal("pruned while a deploy runs")
	}
	delete(d.runs, "web")
	set := d.Settings()
	set.DockerPrune = "off"
	d.Settings = func() settings.Settings { return set }
	d.janitorTick(context.Background(), time.Now())
	if len(fake.CallsTo("GET /images/json")) != 0 {
		t.Fatal("pruned with the schedule off")
	}
}

func TestJanitorLowDiskPrunesNowAndNotifiesOnce(t *testing.T) {
	d, st, fake := janitorFixture(t)
	set := d.Settings()
	set.DockerPrune = "off" // the disk reaction does not depend on the schedule
	d.Settings = func() settings.Settings { return set }
	d.dkw.diskFree = func() (uint64, uint64) { return 1 << 30, 100 << 30 }
	now := time.Now()
	d.janitorTick(context.Background(), now)
	if slices.Contains(remainingTags(t, fake), "<dangling>") {
		t.Fatal("low disk did not prune")
	}
	ev, ok := st.LastEvent("docker", "disk")
	if !ok || ev.Topic != store.TopicDiskLow {
		t.Fatalf("disk_low event = %+v", ev)
	}
	// An hour later it prunes again but the owner is not told again within 6 hours.
	d.janitorTick(context.Background(), now.Add(61*time.Minute))
	if n := st.CountEvents("docker", "disk", "", now.Add(-time.Minute)); n != 1 {
		t.Fatalf("disk_low notifications = %d, want 1", n)
	}
}

// An app deleted while the daemon did not answer left its containers running: the janitor takes
// them away instead of waiting for the next panel restart.
func TestJanitorTickRemovesOrphanContainers(t *testing.T) {
	d, _, fake := janitorFixture(t)
	d.dkw.diskFree = func() (uint64, uint64) { return 500 << 30, 1000 << 30 }
	ctx := context.Background()
	dk := fake.Client()
	for _, c := range []struct{ name, app string }{{"brp-fantasma-r1-0", "fantasma"}, {"brp-loja-r1-0", "loja"}} {
		id, err := dk.CreateContainer(ctx, docker.ContainerSpec{Name: c.name, Image: "brpanel/loja:r1",
			Labels: map[string]string{labelManaged: "1", labelKind: "app", labelApp: c.app, labelRelease: "1", labelInstance: "0"}})
		if err != nil {
			t.Fatal(err)
		}
		_ = dk.StartContainer(ctx, id.ID)
	}
	d.janitorTick(ctx, time.Now())
	names := fake.ContainerNames()
	if slices.Contains(names, "brp-fantasma-r1-0") {
		t.Errorf("orphan container survived: %v", names)
	}
	if !slices.Contains(names, "brp-loja-r1-0") {
		t.Errorf("container of an existing app was removed: %v", names)
	}
}

// The containers of a compose app carry no release label: a stopped project must survive the
// prune, or `compose start` has nothing to start.
func TestDockerKeepProtectsStoppedComposeProject(t *testing.T) {
	d, st := mountDeployer(t)
	if err := st.Create(store.App{Name: "pilha", Branch: "main", Port: 3200, Runtime: store.RuntimeDocker,
		Docker: store.DockerSpec{Source: "compose", ComposeInline: "services: {}", Strategy: store.DockerStrategyRecreate}}); err != nil {
		t.Fatal(err)
	}
	rel, err := st.BeginRelease("pilha", "deploy", "", "", store.ReleaseSnapshot{})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.FinishRelease(rel.ID, store.ReleaseRetired, "", "", ""); err != nil {
		t.Fatal(err)
	}
	if err := st.ActivateRelease("pilha", rel.ID, 0, 1, 1); err != nil {
		t.Fatal(err)
	}
	keep := d.dockerKeep(docker.PruneSpec{}).KeepContainer
	mine := docker.ContainerSummary{Labels: map[string]string{"brpanel.managed": "1", "brpanel.kind": "app", "brpanel.app": "pilha",
		composeLabelProj: composeProject("pilha")}}
	if !keep(mine) {
		t.Error("stopped compose container of an app in service was not protected")
	}
	gone := docker.ContainerSummary{Labels: map[string]string{"brpanel.managed": "1", "brpanel.kind": "app", "brpanel.app": "sumiu",
		composeLabelProj: composeProject("sumiu")}}
	if keep(gone) {
		t.Error("compose container of an app that no longer exists was protected")
	}
}

// A compose release has no image of its own: the images its model names (pulled from upstream)
// are what a rollback to it starts again, so a prune of unused images must keep them.
func TestDockerKeepProtectsComposeRollbackImages(t *testing.T) {
	d, st := mountDeployer(t)
	if err := st.Create(store.App{Name: "pilha", Branch: "main", Port: 3200, Runtime: store.RuntimeDocker,
		Docker: store.DockerSpec{Source: "compose", ComposeInline: "services: {}", Strategy: store.DockerStrategyRecreate}}); err != nil {
		t.Fatal(err)
	}
	for _, img := range []string{"redis:7", "redis:8"} { // v1 (retired) used redis:7, v2 (active) uses redis:8
		rel, err := st.BeginRelease("pilha", "deploy", "", "", store.ReleaseSnapshot{})
		if err != nil {
			t.Fatal(err)
		}
		if err := writeFile(d.composeModel("pilha", rel.Seq), `{"services":{"cache":{"image":"`+img+`"}}}`, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := st.FinishRelease(rel.ID, store.ReleaseRetired, "", "", ""); err != nil {
			t.Fatal(err)
		}
		if err := st.ActivateRelease("pilha", rel.ID, 0, 1, 1); err != nil {
			t.Fatal(err)
		}
	}
	keep := d.dockerKeep(docker.PruneSpec{}).KeepImage
	if !keep(docker.ImageSummary{RepoTags: []string{"redis:7"}}) || !keep(docker.ImageSummary{RepoTags: []string{"docker.io/library/redis:8"}}) {
		t.Error("an image of a compose release in the window was not protected")
	}
	if keep(docker.ImageSummary{RepoTags: []string{"redis:6"}}) {
		t.Error("an image no release uses was protected")
	}
}

// The daemon does not count containers in GET /images/json (-1): an image a running container
// uses, with a second tag, must not lose its tags to a prune of unused images.
func TestPruneDockerAllImagesKeepsImagesInUse(t *testing.T) {
	d, _, fake := janitorFixture(t)
	ctx := context.Background()
	dk := fake.Client()
	id := fake.AddImage("postgres:17", dockertest.ImageSpec{})
	if err := dk.TagImage(ctx, id, "postgres", "latest"); err != nil {
		t.Fatal(err)
	}
	c, err := dk.CreateContainer(ctx, docker.ContainerSpec{Name: "brpaneldb-pg", Image: "postgres:17",
		Labels: map[string]string{"brpanel.managed": "1", "brpanel.kind": "db", "brpanel.db": "pg"}})
	if err != nil {
		t.Fatal(err)
	}
	_ = dk.StartContainer(ctx, c.ID)
	if _, err := d.PruneDocker(ctx, docker.PruneSpec{AllImages: true}, nil); err != nil {
		t.Fatal(err)
	}
	tags := remainingTags(t, fake)
	for _, want := range []string{"postgres:17", "postgres:latest"} {
		if !slices.Contains(tags, want) {
			t.Errorf("%s of an image in use was removed: %v", want, tags)
		}
	}
}

func TestDiskLow(t *testing.T) {
	for _, c := range []struct {
		free, total uint64
		low         bool
	}{{1 << 30, 100 << 30, true}, {50 << 30, 100 << 30, false}, {5 << 30, 100 << 30, true}, {30 << 30, 100 << 30, false}, {0, 0, false}} {
		if got := diskLow(c.free, c.total); got != c.low {
			t.Errorf("diskLow(%d, %d) = %v", c.free, c.total, got)
		}
	}
}
