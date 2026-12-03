package deploy

import (
	"context"
	"errors"
	"fmt"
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
	if a.Docker.Source == "compose" {
		d.retainCompose(ctx, dk, a, log)
		return
	}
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

// Rollback activates an earlier release again, without a build. It goes through start() so it
// shares the deploy's compare-and-set (a rollback is refused while a deploy runs), log, time limit
// and events. It returns false when a deploy is already running.
func (d *Deployer) Rollback(name string, seq int) bool {
	return d.start(name, fmt.Sprintf("rollback para v%d", seq), startOpts{rollbackTo: seq})
}

// CheckRollback says whether release seq of a can be activated again: it must be a finished
// release, not the one in service, and its image must still be on the host. The handler asks
// before starting the run so the person gets the answer at once; the run asks again.
func (d *Deployer) CheckRollback(ctx context.Context, a store.App, seq int) (store.Release, error) {
	if !a.IsDocker() {
		return store.Release{}, errors.New("o rollback está disponível só para apps Docker")
	}
	target, ok := d.Store.GetRelease(a.Name, seq)
	if !ok {
		return target, fmt.Errorf("a versão v%d não existe", seq)
	}
	switch {
	case target.Status == store.ReleaseActive:
		return target, fmt.Errorf("a versão v%d já está no ar", seq)
	case target.Status == store.ReleasePruned || (target.Image == "" && a.Docker.Source != "compose"):
		return target, fmt.Errorf("a imagem da versão v%d já foi removida", seq)
	case target.Status != store.ReleaseRetired:
		return target, fmt.Errorf("a versão v%d não chegou a ficar pronta (%s) e não pode ser reativada", seq, target.Status)
	}
	dk, err := d.clientFor(ctx, a)
	if err != nil {
		return target, err
	}
	if a.Docker.Source == "compose" {
		return target, d.checkComposeRollback(ctx, dk, a, target)
	}
	if _, err := dk.InspectImage(ctx, target.Image); err != nil {
		if docker.IsNotFound(err) {
			return target, fmt.Errorf("a imagem da versão v%d não está mais no servidor (alguém a removeu do Docker)", seq)
		}
		return target, err
	}
	return target, nil
}

// rollback is the whole of a deploy when startOpts.rollbackTo is set: no clone, no build, no pull.
// The target's image runs again with the environment and settings it had (its snapshot); the app
// row is not touched, so the next normal deploy uses today's configuration. It is a new release
// that shares the target's image tag, and goes through the same gate and blue/green switch.
func (d *Deployer) rollback(ctx context.Context, a store.App, seq int, log io.Writer) error {
	target, err := d.CheckRollback(ctx, a, seq)
	if err != nil {
		return err
	}
	dk, err := d.clientFor(ctx, a)
	if err != nil {
		return err
	}
	at := appAt(a, target)
	compose := a.Docker.Source == "compose"
	var art artifact
	if compose {
		fmt.Fprintf(log, "voltando para a versão v%d (o modelo compose dela), sem baixar nem construir nada\n", target.Seq)
	} else {
		fmt.Fprintf(log, "voltando para a versão v%d (imagem %s), sem baixar nem construir nada\n", target.Seq, target.Image)
		if art, err = (dockerBackend{d}).artifactOf(ctx, dk, at, target.Image, log); err != nil {
			return err
		}
		if target.Owner != "" {
			art.Owner = target.Owner
		}
	}
	rel, err := d.Store.BeginRelease(a.Name, fmt.Sprintf("rollback para v%d", seq), target.Commit, target.CommitMsg, target.Snapshot)
	if err != nil {
		return fmt.Errorf("registrar a versão: %w", err)
	}
	if compose {
		if art, err = d.composeRollbackArt(a, target, rel); err != nil {
			_ = d.Store.FinishRelease(rel.ID, store.ReleaseFailed, "", "", err.Error())
			return err
		}
	}
	rc := &runCtx{app: at, log: log, release: rel}
	rc.publish = func(ctx context.Context) error { return d.publishApp(ctx, rc.app, log) }
	unlock, err := d.lockApp(ctx, a.Name)
	if err != nil {
		return d.failRelease(rc, art, err)
	}
	defer unlock()
	if err := d.failRelease(rc, art, dockerBackend{d}.activate(ctx, rc, art)); err != nil {
		return err
	}
	d.Store.AddEventT(store.TopicRollback, "warn", "deploy", a.Name, fmt.Sprintf("Revertido para a versão v%d", seq))
	return nil
}

// DeleteRelease drops a finished release: the row stays as history and its image goes, unless
// another release still runs from the same tag. The release in service cannot be dropped.
func (d *Deployer) DeleteRelease(ctx context.Context, a store.App, seq int) error {
	if !a.IsDocker() {
		return errors.New("as versões existem só em apps Docker")
	}
	r, err := d.Store.DropRelease(a.Name, seq)
	if err != nil {
		return err
	}
	if a.Docker.Source == "compose" {
		if dk, err := d.clientFor(ctx, a); err == nil {
			d.sweepCompose(ctx, dk, a, []store.Release{r}, io.Discard)
		}
		return nil
	}
	if r.Image == "" || d.Store.ImageReferenced(r.Image) {
		return nil
	}
	dk, err := d.clientFor(ctx, a)
	if err != nil {
		return nil // the row is already history; the panel-side prune removes the tag later
	}
	if _, err := dk.RemoveImage(ctx, r.Image, false); err != nil && !docker.IsNotFound(err) && !docker.IsConflict(err) {
		return fmt.Errorf("a versão foi removida, mas não consegui apagar a imagem %s: %w", r.Image, err)
	}
	return nil
}

// Exec runs one command inside a running container of a docker app (the active release's
// instance) and copies its output to out. It returns the exit code once the process ended; when
// ctx ends first, the process is killed through its host PID (docker.Client.Exec). cmd is the
// argv: wrap it in {"sh","-c",…} for a shell line.
func (d *Deployer) Exec(ctx context.Context, a store.App, instance int, service string, cmd []string, out io.Writer) (int, error) {
	if !a.IsDocker() {
		return -1, errors.New("o console está disponível só para apps Docker")
	}
	compose := a.Docker.Source == "compose"
	if service != "" && !compose {
		return -1, errors.New("--service vale só para apps Docker Compose")
	}
	if len(cmd) == 0 {
		return -1, errors.New("informe o comando")
	}
	dk, err := d.clientFor(ctx, a)
	if err != nil {
		return -1, err
	}
	var id string
	if compose {
		if id, err = d.composeExecTarget(ctx, dk, a, service); err != nil {
			return -1, err
		}
	} else {
		list, _, err := d.activeContainers(ctx, dk, a.Name)
		if err != nil {
			return -1, err
		}
		for _, c := range list {
			if instanceOf(c) == instance && c.State == "running" {
				id = c.ID
			}
		}
		if id == "" {
			return -1, fmt.Errorf("a instância %d não está rodando; veja o estado do app e faça um deploy se preciso", instance)
		}
	}
	// The runtime's "executable file not found" arrives in the output, not as an error: keep its
	// tail to recognise it.
	tail := &tailBuffer{max: 4 << 10}
	w := io.MultiWriter(out, tail)
	res, err := dk.Exec(ctx, id, docker.ExecSpec{Cmd: cmd}, w, w)
	if err != nil {
		return -1, err
	}
	if execNotFound(res.ExitCode, tail.String()) {
		return -1, errors.New("o programa não existe na imagem (imagens enxutas não têm shell; use a opção \"sem shell\" com o caminho completo do programa)")
	}
	return res.ExitCode, nil
}
