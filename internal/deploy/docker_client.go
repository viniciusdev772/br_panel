package deploy

import (
	"context"
	"errors"
	"time"

	"github.com/viniciusdev772/br_panel/internal/docker"
	"github.com/viniciusdev772/br_panel/internal/store"
)

// errNoDocker is what the user reads when the daemon is not there.
var errNoDocker = errors.New("O Docker não está instalado ou não está rodando. Abra Docker no menu para instalar.")

// listEntry is the cached container list of one server.
type listEntry struct {
	at   time.Time
	list []docker.ContainerSummary
	err  error
}

// DockerFor is the Docker daemon the app's containers live in: this server's, or the one reached
// through the agent of the app's server (docs/adr/0010). nil means there is none to ask.
func (d *Deployer) DockerFor(a store.App) *docker.Client { return d.dockerAt(a.Node) }

// dockerAt is the daemon of the server called name ("" = this one).
func (d *Deployer) dockerAt(name string) *docker.Client {
	if name == "" {
		if d.Docker == nil {
			return nil
		}
		return d.Docker()
	}
	if d.DockerAt == nil {
		return nil
	}
	return d.hookCLI(name, d.DockerAt(name))
}

// clientFor returns a client of the app's daemon, after checking that it answers. An unreachable
// server is "unknown", never "no containers": the error says so and nothing is concluded.
func (d *Deployer) clientFor(ctx context.Context, a store.App) (*docker.Client, error) {
	return d.clientAt(ctx, a.Node)
}

func (d *Deployer) clientAt(ctx context.Context, node string) (*docker.Client, error) {
	dk := d.dockerAt(node)
	if dk == nil {
		if node != "" {
			return nil, errors.New("sem contato com o servidor " + node + ": o Docker dele só responde quando o servidor estiver ligado ao painel")
		}
		return nil, errNoDocker
	}
	if _, err := dk.Ping(ctx); err != nil {
		if errors.Is(err, docker.ErrNoDocker) {
			if node != "" {
				return nil, errors.New("o Docker do servidor " + node + " não responde (sem contato, não instalado ou parado); instale-o lá e confira o agente")
			}
			return nil, errNoDocker
		}
		return nil, err
	}
	return dk, nil
}

// invalidateList forgets every cached container list.
func (d *Deployer) invalidateList() {
	d.dk.listMu.Lock()
	d.dk.lists = nil
	d.dk.listMu.Unlock()
}

// managedContainers is every panel container of the app's server, cached for 2 s: the dashboard
// asks for the state of every app at once and one list answers them all.
func (d *Deployer) managedContainers(ctx context.Context, a store.App) ([]docker.ContainerSummary, error) {
	d.dk.listMu.Lock()
	defer d.dk.listMu.Unlock()
	if e := d.dk.lists[a.Node]; e != nil && time.Since(e.at) < 2*time.Second {
		return e.list, e.err
	}
	var list []docker.ContainerSummary
	var err error
	if dk := d.DockerFor(a); dk == nil {
		err = errNoDocker
	} else {
		list, err = dk.ListContainers(ctx, docker.ListOpts{All: true, Filters: map[string][]string{"label": {labelManaged + "=1"}}})
		if err != nil && errors.Is(err, docker.ErrNoDocker) {
			err = errNoDocker
		}
	}
	if d.dk.lists == nil {
		d.dk.lists = map[string]*listEntry{}
	}
	d.dk.lists[a.Node] = &listEntry{at: time.Now(), list: list, err: err}
	return list, err
}
