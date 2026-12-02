package deploy

import (
	"context"
	"errors"
	"io"

	"github.com/viniciusdev772/br_panel/internal/store"
)

// errDockerUnavailable is what every docker operation answers until the Docker packages that
// implement it land. No form, CLI command or template can create a docker app yet, so this only
// guards a database edited by hand: a docker app must never fall through to systemd.
var errDockerUnavailable = errors.New("o runtime Docker ainda não está disponível nesta versão do painel")

// dockerBackend is the container runtime. It is filled in by the Docker app packages; until then
// it refuses to act and reports the app as unknown.
type dockerBackend struct{ d *Deployer }

func (dockerBackend) build(context.Context, *runCtx) (artifact, error) {
	return artifact{}, errDockerUnavailable
}
func (dockerBackend) activate(context.Context, *runCtx, artifact) error { return errDockerUnavailable }
func (dockerBackend) scale(context.Context, store.App, int, io.Writer) error {
	return errDockerUnavailable
}
func (dockerBackend) restart(context.Context, store.App, io.Writer) error {
	return errDockerUnavailable
}
func (dockerBackend) control(context.Context, store.App, string) (string, error) {
	return errDockerUnavailable.Error(), errDockerUnavailable
}
func (dockerBackend) status(store.App) Status { return Status{State: "unknown"} }
func (dockerBackend) state(store.App) string  { return "unknown" }
func (dockerBackend) logs(context.Context, store.App, int) string {
	return errDockerUnavailable.Error() + "\n"
}
func (dockerBackend) remove(context.Context, store.App, io.Writer) error { return nil }
func (dockerBackend) published(store.App) bool                           { return false }
