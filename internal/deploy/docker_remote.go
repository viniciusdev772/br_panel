package deploy

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/viniciusdev772/br_panel/internal/node"
	"github.com/viniciusdev772/br_panel/internal/store"
)

// Docker apps on another server (docs/adr/0010, 0008). The containers run in that server's
// daemon, reached through its agent (docker.NewWithDialer); the release images brpanel/<app>:rN
// live there; the container health gate probes from there (node.Prober), because a container's
// address exists only on its own machine; the ports are published on the server's address in the
// private network so the Nginx of this server reaches them. Only the `image` source is supported:
// building (Dockerfile, automatic, compose) needs the docker CLI, which runs on the panel's own
// machine. Storage, databases and raw published ports stay local too.

// ErrRemoteDockerSource is the answer to an app that builds its image on another server.
var ErrRemoteDockerSource = errors.New("em outro servidor, apps Docker aceitam só a origem \"imagem\" (uma imagem pronta de um registro). Para construir a partir de um repositório, publique a app em \"Este servidor\"")

// remoteDockerOK checks what an app on another server may use. A local app always passes.
func (d *Deployer) remoteDockerOK(a store.App) error {
	if !a.Remote() || !a.IsDocker() {
		return nil
	}
	if a.Docker.Source != "image" {
		return ErrRemoteDockerSource
	}
	if len(a.Docker.Publish) > 0 {
		return errors.New("portas TCP/UDP extras ainda só funcionam em \"Este servidor\"; tire-as da aplicação ou mude de servidor")
	}
	if strings.Contains(a.Env, "${{") {
		return errors.New("referências a bancos (${{banco.VAR}}) ainda só funcionam em \"Este servidor\"; use o endereço do banco como variável comum")
	}
	return d.noRemoteMounts(a)
}

// publishIP is the address a container's host port is bound to: loopback, except for an app with a
// domain on another server, which listens on its address in the private network (Nginx is on the
// panel's server, and the app must not be reachable from the internet).
func (d *Deployer) publishIP(a store.App) string {
	if a.Remote() {
		return cmp.Or(d.instanceHost(a), "127.0.0.1")
	}
	return "127.0.0.1"
}

// unprobeable is the "prober" of a server that cannot probe (an old agent): it says why.
type unprobeable struct{ name string }

func (u unprobeable) ProbeHTTP(context.Context, node.ProbeReq) (bool, string) {
	return false, "o agente do servidor " + u.name + " não sabe sondar contêineres: atualize-o"
}

// prober is how the gate probes the app's containers on its own server.
func (d *Deployer) prober(a store.App) node.Prober {
	if p, ok := d.serverFor(a).(node.Prober); ok {
		return p
	}
	return unprobeable{a.Node}
}

// deployRemoteDocker is deploy for a docker app on another server: no checkout, no build here;
// the image is pulled by that server's daemon.
func (d *Deployer) deployRemoteDocker(ctx context.Context, a store.App, log io.Writer, opts startOpts) error {
	if err := d.remoteDockerOK(a); err != nil {
		return err
	}
	if a.Domain != "" {
		if _, err := d.wgIP(a); err != nil {
			return err
		}
	}
	fmt.Fprintf(log, "servidor: %s (a imagem é baixada e os contêineres rodam lá)\n", a.Node)
	env, err := d.buildEnv(a, false)
	if err != nil {
		return err
	}
	rc := &runCtx{app: a, env: env, log: log, clean: opts.clean}
	rc.publish = func(ctx context.Context) error { return d.publishApp(ctx, rc.app, log) }
	if rc.release, err = d.Store.BeginRelease(a.Name, opts.reason, "", "", snapshotOf(a)); err != nil {
		return fmt.Errorf("registrar a versão: %w", err)
	}
	be := dockerBackend{d}
	art, err := be.build(ctx, rc)
	if err != nil {
		return d.failRelease(rc, art, err)
	}
	unlock, err := d.lockApp(ctx, a.Name)
	if err != nil {
		return d.failRelease(rc, art, err)
	}
	defer unlock()
	return d.failRelease(rc, art, be.activate(ctx, rc, art))
}

// CheckRemoteDocker is what the form of an app on another server must satisfy (nil for a local
// app or a systemd one).
func (d *Deployer) CheckRemoteDocker(a store.App) error { return d.remoteDockerOK(a) }

// janitorNodes sweeps the orphan containers (an app that was deleted while the server did not
// answer) of every other server that answers. Pruning images and the disk check stay local: they
// look at this machine's file systems.
func (d *Deployer) janitorNodes(ctx context.Context) {
	for _, n := range d.Store.ListNodes() {
		if ctx.Err() != nil {
			return
		}
		if dk, err := d.clientAt(ctx, n.Name); err == nil {
			d.sweepOrphansOn(ctx, dk, n.Name)
		}
	}
}
