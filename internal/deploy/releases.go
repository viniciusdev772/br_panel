package deploy

import (
	"context"
	"io"
	"time"

	"github.com/viniciusdev772/br_panel/internal/docker"
	"github.com/viniciusdev772/br_panel/internal/store"
)

// authFor returns the registry credential to pull ref with: only the registry the app selected,
// and only when the image's registry host is that registry's server (docker.AuthFor checks it),
// so a credential never travels to another host.
func (d *Deployer) authFor(registry, ref string) *docker.Auth {
	if registry == "" {
		return nil
	}
	r, ok := d.Store.GetRegistry(registry)
	if !ok {
		return nil
	}
	return docker.AuthFor(ref, []docker.Registry{{Name: r.Name, Server: r.Server, Username: r.Username, Password: r.Password}})
}

// appAt is the app as the release ran: environment, spec, commands and limits come from the
// release's snapshot, so a restore or a scale-out never picks up edits made after it. The app
// row itself is not touched.
func appAt(a store.App, rel store.Release) store.App {
	s := rel.Snapshot
	if s.Spec.Source == "" && s.Env == "" && s.StartCmd == "" {
		return a // no usable snapshot (damaged or unreadable): the current configuration
	}
	a.Env, a.Docker, a.StartCmd = s.Env, s.Spec, s.StartCmd
	a.MemoryMB, a.CPUPercent = s.MemoryMB, s.CPUPercent
	if s.ContainerPort > 0 {
		a.Docker.ContainerPort = s.ContainerPort
	}
	return a
}

// snapshotOf is what a release needs to be run again later.
func snapshotOf(a store.App) store.ReleaseSnapshot {
	return store.ReleaseSnapshot{Env: a.Env, Spec: a.Docker, StartCmd: a.StartCmd, MemoryMB: a.MemoryMB, CPUPercent: a.CPUPercent, ContainerPort: a.Docker.ContainerPort}
}

// keepReleases is how many releases an app keeps for rollback.
func (d *Deployer) keepReleases(a store.App) int {
	if a.Docker.Keep > 0 {
		return a.Docker.Keep
	}
	return d.Settings().DockerKeepReleasesN()
}

// retainReleases applies the retention window and removes the image tag of every pruned release
// that no remaining release uses (a rollback release shares its target's tag).
func (d *Deployer) retainReleases(ctx context.Context, dk *docker.Client, a store.App, log io.Writer) {
	removed := map[string]bool{}
	for _, r := range d.Store.PruneReleases(a.Name, d.keepReleases(a)) {
		if r.Image == "" || removed[r.Image] || d.Store.ImageReferenced(r.Image) {
			continue
		}
		removed[r.Image] = true
		if _, err := dk.RemoveImage(ctx, r.Image, false); err != nil && !docker.IsNotFound(err) && !docker.IsConflict(err) {
			_, _ = io.WriteString(log, "AVISO: não consegui remover a imagem "+r.Image+": "+err.Error()+"\n")
		}
	}
}

// detached is a context for cleanup that must run even after the deploy was cancelled or timed
// out (start() cancels it when the app is deleted).
func detached(d time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), d)
}
