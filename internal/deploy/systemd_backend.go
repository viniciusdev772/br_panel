package deploy

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"time"

	"github.com/viniciusdev772/br_panel/internal/store"
	"github.com/viniciusdev772/br_panel/internal/systemd"
	"github.com/viniciusdev772/br_panel/internal/validate"
)

// systemdBackend runs an app as one generated systemd unit per instance. It is the original
// runtime, moved here unchanged: the helpers it calls (writeInstance, restartInstances,
// removeSurplusInstances, siteFor, unitFile) keep their names and signatures.
type systemdBackend struct{ d *Deployer }

// build runs the build command, skipping a leading dependency install when the lockfile did not
// change since the last deploy.
func (b systemdBackend) build(ctx context.Context, rc *runCtx) (artifact, error) {
	d, a, log := b.d, rc.app, rc.log
	build := a.BuildCmd
	if a.Remote() {
		// The build runs on the app's server, with that server's own shared cache (rc.env) and
		// lockfile shortcut.
		return artifact{}, b.buildRemote(ctx, rc)
	}
	plan := planDeps(build, rc.proj, rc.src, depsExtra(d.Settings().NodeVersion, rc.env), d.savedDeps(a.Name))
	switch {
	case plan.skip:
		fmt.Fprintf(log, "dependências iguais às do último deploy: pulando \"%s\"\n", plan.step.cmd)
		build = plan.rest
	case plan.step != nil:
		_ = os.Remove(d.depsFile(a.Name)) // a build that fails halfway must not be trusted next time
	}
	if build != "" {
		if err := d.run(ctx, log, rc.proj, rc.env, "/bin/sh", "-c", build); err != nil {
			return artifact{}, err
		}
	}
	if plan.step != nil && !plan.skip && plan.hash != "" {
		// The build that just ran owns this folder: never write through what it left under the name.
		_ = writeStateFile(d.depsFile(a.Name), []byte(plan.hash+"\n"), 0o600)
	}
	return artifact{}, nil
}

// activate writes one unit and one environment file per instance, restarts them one at a time and
// publishes the site last.
func (b systemdBackend) activate(ctx context.Context, rc *runCtx, _ artifact) error {
	d, a, log := b.d, rc.app, rc.log
	if msg := d.PortConflict(a); msg != "" {
		return errors.New(msg)
	}
	mounts, err := rc.mounts()
	if err != nil {
		return err
	}
	for k := 0; k < a.Replicas; k++ {
		if err := d.writeInstance(a, k, mounts); err != nil {
			return err
		}
	}
	d.removeSurplusInstances(ctx, log, a)
	units := systemd.ReplicaUnits(a.Name, a.Replicas)
	for _, args := range [][]string{{"daemon-reload"}, append([]string{"enable"}, units...)} {
		if err := d.serverFor(a).Systemctl(ctx, log, args...); err != nil {
			return fmt.Errorf("systemctl %s: %w", args[0], err)
		}
	}
	if err := d.restartInstances(ctx, a, log); err != nil {
		return err
	}
	if err := rc.publish(ctx); err != nil {
		return err
	}
	return d.moveToNodeEdge(ctx, log, a, mounts)
}

// scale starts or removes instances without a deploy; see Deployer.Scale.
func (b systemdBackend) scale(ctx context.Context, a store.App, n int, log io.Writer) error {
	d := b.d
	old, n := max(a.Replicas, 1), max(n, 1)
	if n == old {
		return nil
	}
	if !b.published(a) {
		return errors.New("a aplicação ainda não foi publicada")
	}
	grown := a
	grown.Replicas = n
	if msg := d.PortConflict(grown); msg != "" {
		return errors.New(msg)
	}
	if n > old && d.IgnoresPort(a.Name) {
		// More instances of such an app can only crash on the port the first one holds.
		return errors.New("o app não escuta na porta PORT que o painel dá a cada instância (veja o aviso do último deploy); " +
			"corrija o código para ler PORT e publique de novo antes de ter mais de uma instância")
	}
	if n > old {
		mounts, err := d.prepareMounts(ctx, grown)
		if err != nil {
			return err
		}
		var fresh []string
		for k := old; k < n; k++ {
			if err := d.writeInstance(grown, k, mounts); err != nil {
				return err
			}
			fresh = append(fresh, systemd.ReplicaUnitName(a.Name, k))
		}
		for _, args := range [][]string{{"daemon-reload"}, append([]string{"enable", "--now"}, fresh...)} {
			if err := d.serverFor(a).Systemctl(ctx, log, args...); err != nil {
				d.removeSurplusInstances(ctx, log, a) // put things back as they were
				return fmt.Errorf("systemctl %s: %w", args[0], err)
			}
		}
		for k := old; k < n; k++ {
			if !d.serverFor(a).Listening(ctx, d.instanceHost(a), a.InstancePort(k), instanceReadyTimeout) {
				d.removeSurplusInstances(ctx, log, a)
				return fmt.Errorf("a instância %d não respondeu na porta %d em %s", k, a.InstancePort(k), instanceReadyTimeout)
			}
		}
	}
	if a.Domain != "" {
		if err := d.reloadSite(ctx, log, grown); err != nil {
			if n > old {
				d.removeSurplusInstances(ctx, log, a)
			}
			return err
		}
	}
	if n < old {
		select {
		case <-ctx.Done():
		case <-time.After(drainDelay):
		}
		d.removeSurplusInstances(ctx, log, grown)
	}
	return d.Store.SetScaled(a.Name, n, time.Now())
}

func (b systemdBackend) restart(ctx context.Context, a store.App, log io.Writer) error {
	return b.d.restartInstances(ctx, a, log)
}

func (b systemdBackend) control(_ context.Context, a store.App, action string) (string, error) {
	return b.d.serverFor(a).Ctl(append([]string{action}, systemd.ReplicaUnits(a.Name, a.Replicas)...)...)
}

func (b systemdBackend) status(a store.App) Status {
	srv, units := b.d.serverFor(a), systemd.ReplicaUnits(a.Name, a.Replicas)
	return Status{State: srv.UnitsState(units), Info: srv.UnitsInfo(units)}
}

func (b systemdBackend) state(a store.App) string {
	return b.d.serverFor(a).UnitsState(systemd.ReplicaUnits(a.Name, a.Replicas))
}

func (b systemdBackend) logs(_ context.Context, a store.App, lines int) string {
	return b.d.serverFor(a).Journal(systemd.ReplicaUnits(a.Name, a.Replicas), lines)
}

// remove disables every unit that may exist, whatever the saved instance count says, and deletes
// the unit and environment files.
func (b systemdBackend) remove(_ context.Context, a store.App, _ io.Writer) error {
	d, srv := b.d, b.d.serverFor(a)
	disable := []string{"disable", "--now"}
	var paths []string
	for k := 0; k < validate.MaxReplicas; k++ {
		if srv.Exists(d.unitFile(a.Name, k)) {
			disable = append(disable, systemd.ReplicaUnitName(a.Name, k))
		}
		paths = append(paths, d.unitFile(a.Name, k), d.Paths.EnvFileN(a.Name, k))
	}
	if len(disable) > 2 { // one systemctl for all of them, and none for units that were never written
		_, _ = srv.Ctl(disable...)
	}
	for _, p := range paths {
		if err := srv.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	_, _ = srv.Ctl("daemon-reload")
	return nil
}

func (b systemdBackend) published(a store.App) bool {
	return b.d.serverFor(a).Exists(b.d.unitFile(a.Name, 0))
}
