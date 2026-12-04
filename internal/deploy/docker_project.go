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

// SyncProjectNetwork puts the running containers of app on the network of its current project and
// takes them off the network of oldProject, so a service moved between projects reaches (and is
// reached by) its new neighbours at once, without a new deploy. Best effort: the next deploy sets
// the networks again anyway. An empty network left behind is removed.
func (d *Deployer) SyncProjectNetwork(app, oldProject string, log io.Writer) {
	a, ok := d.Store.Get(app)
	if !ok || !a.IsDocker() || a.Remote() || a.Docker.Source == "compose" || d.Docker == nil {
		return
	}
	dk := d.Docker()
	if dk == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	list, err := dk.ListContainers(ctx, docker.ListOpts{All: true, Filters: map[string][]string{"label": {labelApp + "=" + app, labelKind + "=app"}}})
	if err != nil {
		return
	}
	pn, err := ensureProjectNetwork(ctx, dk, a)
	if err != nil {
		fmt.Fprintf(log, "AVISO: %v\n", err)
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
				fmt.Fprintf(log, "AVISO: o contêiner %s não entrou na rede do projeto: %v\n", c.ID, err)
			}
		}
	}
	if old != "" {
		_ = dk.RemoveNetwork(ctx, old) // refused while other services still use it
	}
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
