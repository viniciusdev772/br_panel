package deploy

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/viniciusdev772/br_panel/internal/docker"
	"github.com/viniciusdev772/br_panel/internal/store"
)

// The janitor on the other servers (docs/adr/0010). Each server that answers gets what this one
// gets: the orphan containers swept, the safe scopes (dangling images, stopped panel containers,
// old build cache) on the configured schedule, and the same reaction to a nearly full disk, with
// the notification naming the server. A server that does not answer is skipped: nothing is judged
// from silence.

// janitorNodes sweeps every other server at the current time.
func (d *Deployer) janitorNodes(ctx context.Context) { d.janitorNodesAt(ctx, time.Now()) }

func (d *Deployer) janitorNodesAt(ctx context.Context, now time.Time) {
	for _, n := range d.Store.ListNodes() {
		if ctx.Err() != nil {
			return
		}
		d.janitorNode(ctx, n.Name, now)
	}
}

// remoteResource is the activity feed resource of the janitor of one server (the events of each
// server are throttled apart).
func remoteResource(base, node string) string { return base + "@" + node }

// PruneDockerOn is PruneDocker for the daemon of the server called name ("" = this one).
func (d *Deployer) PruneDockerOn(ctx context.Context, name string, spec docker.PruneSpec, log io.Writer) (docker.PruneResult, error) {
	if name == "" {
		return d.PruneDocker(ctx, spec, log)
	}
	if d.Busy() {
		return docker.PruneResult{}, ErrDockerBusy
	}
	dk, err := d.clientAt(ctx, name)
	if err != nil {
		return docker.PruneResult{}, err
	}
	if spec.UntilHours < 0 {
		spec.UntilHours = 0
	}
	// The build cache reserve follows the disk of that server: measured here it would follow the
	// panel's disk, and a small panel would wipe the layers of a big server on every cleanup.
	if spec.KeepStorageGB == 0 && d.dkw.remoteDisk != nil {
		if _, total := d.dkw.remoteDisk(name); total > 0 {
			spec.KeepStorageGB = docker.KeepStorageForTotal(total)
		}
	}
	return dk.Prune(ctx, d.dockerKeep(spec), log)
}

// diskLowOn looks at the filesystem that holds the Docker data of the server called name.
func (d *Deployer) diskLowOn(ctx context.Context, dk *docker.Client, name string) bool {
	if d.dkw.remoteDisk != nil {
		free, total := d.dkw.remoteDisk(name)
		return diskLow(free, total)
	}
	root := "/var/lib/docker"
	if info, err := dk.Info(ctx); err == nil && strings.TrimSpace(info.DockerRootDir) != "" {
		root = info.DockerRootDir
	}
	h := d.serverFor(store.App{Node: name}).Host(root)
	if h.DiskTotal <= 0 {
		return false // unknown, never "full"
	}
	return lowDisk(h.DiskTotal-h.DiskUsed, h.DiskTotal)
}

func (d *Deployer) janitorNode(ctx context.Context, name string, now time.Time) {
	dk, err := d.clientAt(ctx, name)
	if err != nil {
		return // no contact, no Docker: nothing to clean and nothing to report
	}
	d.sweepOrphansOn(ctx, dk, name)
	pruneRes, diskRes := remoteResource(pruneResource, name), remoteResource(diskResource, name)
	run := func(why string, urgent bool) (docker.PruneResult, bool) {
		res, err := d.PruneDockerOn(ctx, name, d.safePruneSpec(urgent), io.Discard)
		if err != nil {
			d.Store.AddEventT("", "warn", "docker", pruneRes, fmt.Sprintf("Limpeza do Docker em %s falhou: %v", name, err))
			return res, false
		}
		d.Store.AddEventT("", "info", "docker", pruneRes, fmt.Sprintf("Limpeza do Docker em %s (%s): %s", name, why, res.Summary()))
		return res, true
	}
	if d.diskLowOn(ctx, dk, name) {
		if last, ok := d.Store.LastEvent("docker", pruneRes); !ok || now.Sub(last.TS) >= time.Hour {
			res, ok := run("pouco espaço em disco", true)
			if l, seen := d.Store.LastEvent("docker", diskRes); ok && (!seen || now.Sub(l.TS) >= 6*time.Hour) {
				d.Store.AddEventT(store.TopicDiskLow, "warn", "docker", diskRes,
					fmt.Sprintf("Pouco espaço em disco em %s: o painel limpou o Docker de lá (%s).", name, res.Summary()))
			}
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
	if last, ok := d.Store.LastEvent("docker", pruneRes); ok && now.Sub(last.TS) < every-time.Hour {
		return
	}
	run("agendada", false)
}
