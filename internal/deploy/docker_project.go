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

// Container services of the same project share a network, like EasyPanel: each one is reachable
// from the others by its own name (http://api:3000), without a domain or a published port. Only
// on the same server (a bridge network does not span machines) and not for Compose stacks, which
// keep their own project network. Databases keep the ${{db.VAR}} references, which already put
// the app on the database's network.

// labelProject marks the network of a project.
const labelProject = "brpanel.project"

// projectSyncLockWait is how long SyncProjectNetwork waits for an operation on the same app (a
// deploy holds the lock while it activates, which includes the gate).
const projectSyncLockWait = 30 * time.Minute

// projectNetwork is the network the container services of project p share.
func projectNetwork(p string) string { return "brpanel-proj-" + p }

// projectNetworkFor is the project network the app's containers join, "" when none.
func projectNetworkFor(a store.App) string {
	if a.Project == "" || !a.IsDocker() || a.Remote() || a.Docker.Source == "compose" {
		return ""
	}
	return projectNetwork(a.Project)
}

// ensureProjectNetwork creates the network of the app's project when it has one and returns its
// name ("" when the app has none).
func ensureProjectNetwork(ctx context.Context, dk *docker.Client, a store.App) (string, error) {
	pn := projectNetworkFor(a)
	if pn == "" {
		return "", nil
	}
	if _, err := dk.EnsureNetwork(ctx, docker.NetworkSpec{Name: pn,
		Labels: map[string]string{labelManaged: "1", labelKind: "net", labelProject: a.Project}}); err != nil {
		return "", fmt.Errorf("criar a rede do projeto %s: %w", a.Project, err)
	}
	return pn, nil
}

// joinProject puts containers that passed the gate on the project network under the app's name.
// Only after the gate: the name answers for every container that has it, so a container that is
// not ready yet (or a release that fails) must not receive the calls of the other services.
func joinProject(ctx context.Context, dk *docker.Client, su dockerSetup, app string, cs []cand) error {
	if su.projNet == "" {
		return nil
	}
	for _, c := range cs {
		if err := dk.ConnectNetwork(ctx, su.projNet, c.id, []string{app}); err != nil {
			return fmt.Errorf("conectar %s à rede do projeto: %w", c.name, err)
		}
	}
	return nil
}

// projectNetworkInUse reports whether a container service of this server still belongs to the
// project of network pn. The daemon only refuses to remove a network with RUNNING containers: a
// stopped (or restarting) one would be left pointing at a network that no longer exists and fail
// to start.
func (d *Deployer) projectNetworkInUse(pn string) bool {
	for _, a := range d.Store.List() {
		if projectNetworkFor(a) == pn {
			return true
		}
	}
	return false
}

// SyncProjectNetwork puts the containers of app on the network of its current project and takes
// them off the network of oldProject, so a service moved between projects reaches (and is reached
// by) its new neighbours at once, without a new deploy. It waits for any operation on the app (a
// deploy that is activating) so that it sees the containers that operation leaves. Best effort:
// the next deploy sets the networks again anyway; failures become events. The old network is
// removed when no service of that project is left on this server.
func (d *Deployer) SyncProjectNetwork(app, oldProject string, log io.Writer) {
	if d.Docker == nil {
		return
	}
	if a, ok := d.Store.Get(app); !ok || !a.IsDocker() || a.Remote() || a.Docker.Source == "compose" {
		return
	}
	dk := d.Docker()
	if dk == nil {
		return
	}
	lctx, lcancel := context.WithTimeout(context.Background(), projectSyncLockWait)
	unlock, err := d.lockApp(lctx, app)
	lcancel()
	if err != nil {
		d.projectWarn(log, app, "outra operação do serviço demorou demais; a rede do projeto muda no próximo deploy")
		return
	}
	defer unlock()
	a, ok := d.Store.Get(app) // read again: the project may have changed while waiting
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	list, err := dk.ListContainers(ctx, docker.ListOpts{All: true, Filters: map[string][]string{"label": {labelApp + "=" + app, labelKind + "=app"}}})
	if err != nil {
		d.projectWarn(log, app, fmt.Sprintf("não consegui listar os contêineres para a rede do projeto: %v", err))
		return
	}
	pn, err := ensureProjectNetwork(ctx, dk, a)
	if err != nil {
		d.projectWarn(log, app, err.Error())
	}
	old := ""
	if oldProject != "" && oldProject != a.Project {
		old = projectNetwork(oldProject)
	}
	for _, c := range list {
		if old != "" {
			_ = dk.DisconnectNetwork(ctx, old, c.ID, true) // not connected is fine
		}
		if pn != "" {
			if err := dk.ConnectNetwork(ctx, pn, c.ID, []string{a.Name}); err != nil && !alreadyOn(err) {
				d.projectWarn(log, app, fmt.Sprintf("o contêiner %s não entrou na rede do projeto: %v", c.Name(), err))
			}
		}
	}
	if old != "" && !d.projectNetworkInUse(old) {
		_ = dk.RemoveNetwork(ctx, old) // best effort: the periodic check removes it with the project
	}
}

// projectWarn shows a problem of SyncProjectNetwork in log and in the events, since it runs in the
// background after the request that moved the service has been answered.
func (d *Deployer) projectWarn(log io.Writer, app, msg string) {
	fmt.Fprintf(log, "AVISO: %s\n", msg)
	d.Store.AddEventT("", "warn", "docker", app, "Rede do projeto: "+msg)
}

// RemoveProjectNetwork deletes the network of a project that was deleted (it is empty by then).
func (d *Deployer) RemoveProjectNetwork(project string) {
	if d.Docker == nil {
		return
	}
	if dk := d.Docker(); dk != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		_ = dk.RemoveNetwork(ctx, projectNetwork(project))
	}
}

// alreadyOn reports the daemon's answer to connecting a container that is already on the network.
func alreadyOn(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "already exists") || strings.Contains(msg, "already attached")
}
