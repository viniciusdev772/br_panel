package deploy

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/viniciusdev772/br_panel/internal/docker"
	"github.com/viniciusdev772/br_panel/internal/store"
)

// ErrDockerBusy is what a manual prune answers while a deploy or a build runs: removing images
// under a build would break it.
var ErrDockerBusy = errors.New("há um deploy ou build em andamento: espere terminar para limpar o Docker")

// janitorInterval is how often the janitor looks at the clock and the disk.
const janitorInterval = 15 * time.Minute

// Event identifiers of the janitor in the activity feed.
const (
	pruneResource = "prune"
	diskResource  = "disk"
)

// dockerKeep builds the protections that only the store knows: the images of every release that
// still has one (the active one and the rollback window) and the containers of the active release
// of each app. The panel-side prune (docker.Client.Prune) adds the built-in ones: nothing tagged
// brpanel/, nothing labelled as a panel volume.
func (d *Deployer) dockerKeep(spec docker.PruneSpec) docker.PruneSpec {
	tags, ids := map[string]bool{}, map[string]bool{}
	active := map[string]int{}
	compose := map[string]bool{} // compose apps in service: their containers carry no release label
	for _, a := range d.Store.List() {
		if a.IsDocker() && a.Docker.Source == "compose" {
			if _, ok := d.Store.ActiveRelease(a.Name); ok {
				compose[a.Name] = true
			}
		}
		for _, r := range d.Store.ListReleases(a.Name, 0) {
			if r.Status == store.ReleasePruned || r.Status == store.ReleaseFailed {
				continue
			}
			if r.Image != "" {
				tags[imageKey(r.Image)] = true
			}
			// A compose release has no image of its own: its model names the images (pulled ones
			// included) that a rollback to it starts again without a pull.
			if a.IsDocker() && a.Docker.Source == "compose" {
				for _, img := range d.composeModelImages(a.Name, r.Seq) {
					tags[imageKey(img)] = true
				}
			}
			if r.ImageID != "" {
				ids[r.ImageID] = true
			}
			if r.Status == store.ReleaseActive {
				active[a.Name] = r.Seq
			}
		}
		// An `image` app keeps its upstream reference too: it is what a re-pull would use.
		if ref := a.Docker.Image; ref != "" {
			tags[imageKey(ref)] = true
		}
	}
	spec.KeepImage = func(i docker.ImageSummary) bool {
		if ids[i.ID] {
			return true
		}
		for _, t := range i.RepoTags {
			if tags[imageKey(t)] {
				return true
			}
		}
		return false
	}
	spec.KeepContainer = func(c docker.ContainerSummary) bool {
		app := c.Labels["brpanel.app"]
		if app == "" {
			return false
		}
		// A stopped compose project (the owner's "stop", or a one-shot service that finished) is
		// started again by `compose start`, which needs its containers.
		if compose[app] && c.Labels[composeLabelProj] == composeProject(app) {
			return true
		}
		seq, ok := active[app]
		return ok && c.Labels["brpanel.release"] == fmt.Sprint(seq)
	}
	return spec
}

// ImageKeeper returns the test the prune uses to spare an image (brpanel/ tags, the images of
// every kept release, compose models included, and the upstream reference of image apps). The
// Docker page applies it too: removing such an image by hand would break a rollback that is
// supposed to start again without a pull.
func (d *Deployer) ImageKeeper() func(docker.ImageSummary) bool {
	keep := d.dockerKeep(docker.PruneSpec{}).KeepImage
	return func(i docker.ImageSummary) bool { return docker.IsReleaseImage(i) || keep(i) }
}

// imageKey is the canonical spelling of an image reference: "redis:7" in a model and
// "docker.io/library/redis:7" in an app (or the other way round) are the same tag.
func imageKey(ref string) string {
	if r, err := docker.ParseRef(ref); err == nil {
		return r.String()
	}
	return ref
}

// PruneDocker runs a prune with the store's protections. It refuses while a deploy runs.
func (d *Deployer) PruneDocker(ctx context.Context, spec docker.PruneSpec, log io.Writer) (docker.PruneResult, error) {
	if d.Busy() {
		return docker.PruneResult{}, ErrDockerBusy
	}
	if spec.UntilHours < 0 {
		spec.UntilHours = 0
	}
	res, err := d.Docker().Prune(ctx, d.dockerKeep(spec), log)
	return res, err
}

// safePruneSpec is what the janitor removes: dangling images, stopped panel containers (never
// databases, never the active release) and the build cache older than the configured age. Never
// volumes and never images that are merely unused: those may be somebody's, and every release
// image is protected anyway.
func (d *Deployer) safePruneSpec(urgent bool) docker.PruneSpec {
	hours := d.Settings().DockerPruneHoursN()
	if urgent {
		hours = 0 // a full disk does not wait for the minimum age
	}
	return docker.PruneSpec{Images: true, BuildCache: true, Containers: true, UntilHours: hours, Now: d.dkw.clock}
}

// PruneSafe runs the janitor's scopes now and records the result in the activity feed.
func (d *Deployer) PruneSafe(ctx context.Context, why string, urgent bool) (docker.PruneResult, error) {
	res, err := d.PruneDocker(ctx, d.safePruneSpec(urgent), io.Discard)
	if err != nil {
		if !errors.Is(err, ErrDockerBusy) {
			d.Store.AddEventT("", "warn", "docker", pruneResource, "Limpeza do Docker falhou: "+err.Error())
		}
		return res, err
	}
	d.Store.AddEventT("", "info", "docker", pruneResource, "Limpeza do Docker ("+why+"): "+res.Summary())
	return res, nil
}

// RunDockerJanitor cleans Docker on a schedule (docker_prune: daily or weekly) and reacts to a
// nearly full disk, while ctx is alive.
func (d *Deployer) RunDockerJanitor(ctx context.Context) {
	tick := time.NewTicker(janitorInterval)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			d.janitorTick(ctx, time.Now())
		}
	}
}

// diskLow reports whether the filesystem is nearly full (the same limit that refuses a build).
func diskLow(free, total uint64) bool { return lowDisk(int64(free), int64(total)) }

// janitorTick is one look: the scheduled prune when it is due, or the safe scopes at once when
// the disk is low (at most once per hour), then a notification (at most once per 6 hours).
func (d *Deployer) janitorTick(ctx context.Context, now time.Time) {
	if d.Busy() {
		return
	}
	d.janitorNodesAt(ctx, now)
	dk := d.Docker()
	if _, err := dk.Ping(ctx); err != nil {
		return // no Docker: nothing to clean, and never an error
	}
	d.sweepOrphans(ctx, dk)
	if d.diskLowNow(ctx, dk) {
		if last, ok := d.Store.LastEvent("docker", pruneResource); !ok || now.Sub(last.TS) >= time.Hour {
			res, err := d.PruneSafe(ctx, "pouco espaço em disco", true)
			if err == nil {
				if l, ok := d.Store.LastEvent("docker", diskResource); !ok || now.Sub(l.TS) >= 6*time.Hour {
					d.Store.AddEventT(store.TopicDiskLow, "warn", "docker", diskResource,
						"Pouco espaço em disco: o painel limpou o Docker ("+res.Summary()+"). Confira a tela Docker, aba Limpeza.")
				}
			}
			return
		}
		return
	}
	var every time.Duration
	switch d.Settings().DockerPruneMode() {
	case "daily":
		every = 24 * time.Hour
	case "weekly":
		every = 7 * 24 * time.Hour
	default:
		return
	}
	if last, ok := d.Store.LastEvent("docker", pruneResource); ok && now.Sub(last.TS) < every-time.Hour {
		return
	}
	_, _ = d.PruneSafe(ctx, "agendada", false)
}

// sweepOrphans removes the app containers whose app no longer exists (or no longer runs in
// Docker). An app deleted while the daemon did not answer keeps its containers, restarted by their
// unless-stopped policy and holding their ports, and Reconcile only runs when the panel starts.
func (d *Deployer) sweepOrphans(ctx context.Context, dk *docker.Client) {
	d.sweepOrphansOn(ctx, dk, "")
}

// sweepOrphansOn is sweepOrphans for the daemon of the server called node ("" = this one): a
// container of an app that lives on another server is an orphan here too.
func (d *Deployer) sweepOrphansOn(ctx context.Context, dk *docker.Client, node string) {
	list, err := dk.ListContainers(ctx, docker.ListOpts{All: true, Filters: map[string][]string{"label": {labelManaged + "=1", labelKind + "=app"}}})
	if err != nil {
		return
	}
	var gone []string
	for _, c := range list {
		if a, ok := d.Store.Get(c.Labels[labelApp]); !ok || !a.IsDocker() || a.Node != node {
			gone = append(gone, c.ID)
		}
	}
	if len(gone) > 0 {
		removeContainers(dk, 5, gone...)
		d.invalidateList()
	}
}

// diskLowNow looks at the filesystem that holds Docker's data.
func (d *Deployer) diskLowNow(ctx context.Context, dk *docker.Client) bool {
	if d.dkw.diskFree != nil {
		free, total := d.dkw.diskFree()
		return diskLow(free, total)
	}
	root := "/var/lib/docker"
	if info, err := dk.Info(ctx); err == nil && strings.TrimSpace(info.DockerRootDir) != "" {
		root = info.DockerRootDir
	}
	free, total := docker.DiskFree(root)
	return diskLow(free, total)
}

// HoldRunForTest marks a deploy of the app as running until the returned func is called. It
// exists so tests of other packages can check what the panel refuses while a deploy runs.
func (d *Deployer) HoldRunForTest(name string) (release func()) {
	_, cancel := context.WithCancel(context.Background())
	r := d.beginRun(name, cancel)
	return func() { cancel(); d.endRun(name, r) }
}
