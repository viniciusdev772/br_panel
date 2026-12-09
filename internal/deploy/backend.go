package deploy

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/viniciusdev772/br_panel/internal/store"
	"github.com/viniciusdev772/br_panel/internal/systemd"
)

// backend is the part of an app's life that depends on how it runs: as systemd services (the
// original runtime) or, from the Docker packages on, as containers. Everything the two share
// (checkout, detection, environment, nginx, the deploy log) stays in Deployer.
type backend interface {
	// build makes what will run, once the sources are in place and the project is configured.
	build(ctx context.Context, rc *runCtx) (artifact, error)
	// activate puts the artifact in service. rc.publish is the nginx step: systemd calls it last,
	// docker calls it between "healthy" and "drain".
	activate(ctx context.Context, rc *runCtx, art artifact) error
	// scale changes the number of running instances without a deploy (Deployer.Scale body).
	scale(ctx context.Context, a store.App, n int, log io.Writer) error
	// restart restarts the instances one at a time.
	restart(ctx context.Context, a store.App, log io.Writer) error
	// control runs start, stop or restart on every instance and returns the tool's output.
	control(ctx context.Context, a store.App, action string) (string, error)
	// status reads the state and the details; state is the cheap read of the state alone.
	status(a store.App) Status
	state(a store.App) string
	// logs returns the last lines of the running app's own output.
	logs(ctx context.Context, a store.App, lines int) string
	// remove takes the app's runtime objects away (units, containers); files and nginx are the
	// caller's.
	remove(ctx context.Context, a store.App, log io.Writer) error
	// published reports whether the app was ever put in service.
	published(a store.App) bool
}

// Status is the runtime state of an app, in the vocabulary of systemd's ActiveState
// (active, inactive, failed, activating, degraded, unknown), whatever the runtime.
type Status struct {
	State string
	Info  systemd.ServiceInfo
}

// artifact is what build hands to activate. Systemd has nothing to hand over (the code is in the
// project folder); docker carries the image.
type artifact struct {
	Image   string // image reference to run
	ImageID string // image ID of what was built or pulled

	ExposedPort    int      // first TCP port the image exposes (0 = none)
	ImageVolumes   []string // paths the image declares as VOLUME
	HasHealthcheck bool     // the image defines a HEALTHCHECK
	Owner          string   // "uid:gid" the container's user maps to (volume ownership)

	Compose *composeArt // source=compose: the sanitized model and what it needs
}

// runCtx is everything build and activate need, assembled once per deploy by Deployer.deploy.
type runCtx struct {
	app          store.App
	env          []string // build environment (PORT, HOST, cache, the app's variables)
	src          string   // the checkout
	proj         string   // the app's folder inside it
	useCache     bool
	log          io.Writer
	release      store.Release // zero for systemd
	clean        bool          // deploy --clean: builds ignore layer caches
	shippedImage string        // ready brpanel/<app>:rN image already shipped to the destination (move)

	// publish creates (or removes) the nginx vhost and runs the post-deploy checks.
	publish func(context.Context) error
	// mounts creates what the app's storage needs and says what the instances must mount.
	mounts func() (mountSetup, error)
}

// backendFor picks the implementation for the app's runtime.
func (d *Deployer) backendFor(a store.App) backend {
	if a.IsDocker() {
		return dockerBackend{d}
	}
	return systemdBackend{d}
}

// lockApp serializes the operations that change what runs for one app (activate, scale, restart,
// control, rollback): they share unit files, containers and ports. It waits for its turn or for
// ctx; the returned function lets the next one in.
func (d *Deployer) lockApp(ctx context.Context, name string) (func(), error) {
	d.appMu.Lock()
	if d.appSem == nil {
		d.appSem = map[string]chan struct{}{}
	}
	sem := d.appSem[name]
	if sem == nil {
		sem = make(chan struct{}, 1)
		d.appSem[name] = sem
	}
	d.appMu.Unlock()
	select {
	case sem <- struct{}{}:
		return func() { <-sem }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// Status is the state and details of an app's running instances.
func (d *Deployer) Status(a store.App) Status { return d.backendFor(a).status(a) }

// State is Status without the details: one cheap read for lists that poll many apps.
func (d *Deployer) State(a store.App) string { return d.backendFor(a).state(a) }

// Logs returns the last n lines of the running app's output.
func (d *Deployer) Logs(a store.App, n int) string {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	return d.backendFor(a).logs(ctx, a, n)
}

// Control starts, stops or restarts every instance of the app and returns the tool's output, which
// is the failure message when err is not nil.
func (d *Deployer) Control(a store.App, action string) (string, error) {
	switch action {
	case "start", "stop", "restart":
	default:
		return "", fmt.Errorf("ação desconhecida: %q", action)
	}
	// The wait for the lock stays under the HTTP server's 30 s write timeout (a deploy can hold it
	// for minutes), and says why instead of failing with nothing to show.
	lctx, lcancel := context.WithTimeout(context.Background(), controlLockWait)
	unlock, err := d.lockApp(lctx, a.Name)
	lcancel()
	if err != nil {
		msg := "outra operação deste app (deploy, escala ou reinício) está em andamento; tente de novo quando ela terminar"
		return msg, errors.New(msg)
	}
	defer unlock()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	return d.backendFor(a).control(ctx, a, action)
}

// controlLockWait is how long Control waits for another operation on the same app.
const controlLockWait = 20 * time.Second

// StopForMaintenance stops every instance so that the files under them can be replaced (a volume
// restore). Pair it with StartAfter.
func (d *Deployer) StopForMaintenance(a store.App) error {
	out, err := d.Control(a, "stop")
	if err != nil {
		return fmt.Errorf("%w: %s", err, out)
	}
	return nil
}

// StartAfter starts the instances again after StopForMaintenance.
func (d *Deployer) StartAfter(a store.App) error {
	out, err := d.Control(a, "start")
	if err != nil {
		return fmt.Errorf("%w: %s", err, out)
	}
	return nil
}

// Restart restarts every instance of an app the same way a deploy does (one at a time).
func (d *Deployer) Restart(a store.App) error {
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(max(a.Replicas, 1))*(instanceReadyTimeout+10*time.Second))
	defer cancel()
	unlock, err := d.lockApp(ctx, a.Name)
	if err != nil {
		return err
	}
	defer unlock()
	return d.backendFor(a).restart(ctx, a, io.Discard)
}

// Scale changes the number of running instances of an already deployed app to n, without a deploy
// (the contract of autoscale.Scaler). New instances must accept connections before nginx learns
// about them; removed ones leave nginx first. On success the new count and the time are saved
// (the time starts the autoscaler's cooldown).
func (d *Deployer) Scale(ctx context.Context, a store.App, n int, log io.Writer) error {
	if a.IsDocker() {
		// A deploy changes the live port block while it activates: scaling meanwhile would act on
		// the old one. The autoscaler turns the error into a cooldown.
		if cur, ok := d.Store.Get(a.Name); ok && cur.Deploying() {
			return errors.New("um deploy está em andamento; escale depois que ele terminar")
		}
	}
	unlock, err := d.lockApp(ctx, a.Name)
	if err != nil {
		return err
	}
	defer unlock()
	return d.backendFor(a).scale(ctx, a, n, log)
}
