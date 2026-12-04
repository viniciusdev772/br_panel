package deploy

import (
	"context"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/viniciusdev772/br_panel/internal/docker"
	"github.com/viniciusdev772/br_panel/internal/store"
)

// Reconcile brings the containers back in line with the database after the panel (or the host)
// restarted. It waits for the daemon with a backoff: a daemon that does not answer means
// "unknown", never "no containers", so nothing is judged until it does. When the daemon only came
// up while waiting, it gives dockerd a moment to restart its own unless-stopped containers first
// (they come back asynchronously). It returns when the work is done or ctx ends.
func (d *Deployer) Reconcile(ctx context.Context) {
	if !d.anyDockerApp() && (d.Docker == nil || d.Docker() == nil || !d.Docker().SocketExists()) {
		return // nothing to look after and no daemon: stay out of the way
	}
	wait, waited := 2*time.Second, false
	for {
		if _, err := d.clientAt(ctx, ""); err == nil {
			break
		}
		waited = true
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		wait = min(wait*2, time.Minute)
	}
	if waited {
		grace := d.dk.grace
		if grace == 0 {
			grace = 60 * time.Second
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(grace):
		}
	}
	d.ReconcileOnce(ctx)
}

func (d *Deployer) anyDockerApp() bool {
	for _, a := range d.Store.List() {
		if a.IsDocker() && !a.Remote() { // the ones on other servers are reconciled per server
			return true
		}
	}
	return false
}

// ReconcileOnce is one pass: recreate the missing containers of deployed apps, start the ones
// that were only created, and remove what belongs to nobody (releases that are neither active nor
// being built, apps that no longer exist). A container that exited on its own is left alone:
// restarting it is Docker's job, and a user's `stop` must stay stopped.
func (d *Deployer) ReconcileOnce(ctx context.Context) {
	d.reconcileNode(ctx, "")
	// The other servers with Docker apps. A server that does not answer is skipped: nothing is
	// judged about what runs there until it does.
	for _, n := range d.Store.ListNodes() {
		if ctx.Err() != nil {
			return
		}
		d.reconcileNode(ctx, n.Name)
	}
}

// reconcileNode is ReconcileOnce for the daemon of one server ("" = this one).
func (d *Deployer) reconcileNode(ctx context.Context, node string) {
	dk, err := d.clientAt(ctx, node)
	if err != nil {
		return
	}
	defer d.invalidateList()
	list, err := dk.ListContainers(ctx, docker.ListOpts{All: true, Filters: map[string][]string{"label": {labelManaged + "=1"}}})
	if err != nil {
		return
	}
	apps := map[string]store.App{}
	for _, a := range d.Store.List() {
		apps[a.Name] = a
	}
	log := io.Discard
	var gone []string
	for _, c := range list {
		app := c.Labels[labelApp]
		if c.Labels[labelKind] != "app" {
			continue
		}
		a, ok := apps[app]
		if ok && a.IsDocker() && a.Node != node {
			continue // it belongs to another server
		}
		if !ok || !a.IsDocker() {
			gone = append(gone, c.ID) // an app removed while the daemon was down
			continue
		}
		if a.Deploying() {
			continue // the deploy owns its containers
		}
		if a.Docker.Source == "compose" {
			continue // one project, restarted by Docker itself; reconcileApp brings back a missing one
		}
		rel, hasActive := d.Store.ActiveRelease(app)
		seq, _ := strconv.Atoi(c.Labels[labelRelease])
		if hasActive && seq == rel.Seq {
			continue
		}
		if r, found := d.Store.GetRelease(app, seq); found && r.Status == store.ReleaseBuilding {
			continue
		}
		gone = append(gone, c.ID)
	}
	removeContainers(dk, 5, gone...)

	for _, a := range apps {
		// Not only "deployed": after a failed blue/green deploy the status says failed while the
		// previous release is still the one in service. reconcileApp goes by the active release.
		if !a.IsDocker() || a.Node != node {
			continue
		}
		if cur, ok := d.Store.Get(a.Name); ok && cur.Deploying() {
			continue
		}
		d.reconcileApp(ctx, dk, a, log)
	}

	// Networks and images of apps that no longer exist.
	if nets, err := dk.ListNetworks(ctx, map[string][]string{"label": {labelManaged + "=1"}}); err == nil {
		for _, n := range nets {
			if app := n.Labels[labelApp]; n.Labels[labelKind] == "net" && app != "" {
				if _, ok := apps[app]; !ok {
					_ = dk.RemoveNetwork(ctx, n.Name)
				}
			}
			// The network of a deleted project (the daemon refuses while a container is on it).
			if p := n.Labels[labelProject]; n.Labels[labelKind] == "net" && p != "" {
				if _, ok := d.Store.GetProject(p); !ok {
					_ = dk.RemoveNetwork(ctx, n.Name)
				}
			}
		}
	}
	// "*" does not cross a "/": compose images (brpanel/<app>/<service>) need their own pattern.
	if imgs, err := dk.ListImages(ctx, map[string][]string{"reference": {"brpanel/*", "brpanel/*/*"}}); err == nil {
		for _, im := range imgs {
			for _, t := range im.RepoTags {
				name, _, _ := strings.Cut(strings.TrimPrefix(t, "brpanel/"), ":")
				name, _, _ = strings.Cut(name, "/") // compose images are brpanel/<app>/<service>
				if !strings.HasPrefix(t, "brpanel/") {
					continue
				}
				if _, ok := apps[name]; !ok {
					_, _ = dk.RemoveImage(ctx, t, false)
				}
			}
		}
	}
}

// reconcileApp makes the active release of one deployed app whole again.
func (d *Deployer) reconcileApp(ctx context.Context, dk *docker.Client, a store.App, log io.Writer) {
	unlock, err := d.lockApp(ctx, a.Name)
	if err != nil {
		return
	}
	defer unlock()
	rel, ok := d.Store.ActiveRelease(a.Name)
	if !ok {
		return
	}
	cur, ok := d.Store.Get(a.Name)
	if !ok {
		return
	}
	existing, _, err := d.activeContainers(ctx, dk, a.Name)
	if err == nil && cur.Docker.Source == "compose" {
		if len(existing) == 0 {
			d.reconcileCompose(ctx, dk, cur, rel)
		}
		return
	}
	if err != nil {
		return
	}
	have := map[int]docker.ContainerSummary{}
	for _, c := range existing {
		have[instanceOf(c)] = c
	}
	var missing []int
	for k := 0; k < max(cur.ActiveN, 1); k++ {
		c, found := have[k]
		switch {
		case !found:
			missing = append(missing, k)
		case c.State == "created":
			_ = dk.StartContainer(ctx, c.ID) // a 409 earlier left it created
		}
	}
	if len(missing) == 0 {
		return
	}
	ra := appAt(cur, rel)
	ra.Port, ra.Domain, ra.Replicas = cur.Port, cur.Domain, max(cur.ActiveN, 1)
	info, err := dk.InspectImage(ctx, rel.Image)
	if err != nil {
		d.Store.AddEventT(store.TopicCrash, "error", "docker", a.Name, fmt.Sprintf("imagem da versão v%d não existe mais; faça um deploy", rel.Seq))
		return
	}
	art := artifact{Image: rel.Image, ImageID: rel.ImageID, Owner: rel.Owner, HasHealthcheck: info.Config.HasHealthcheck()}
	if art.Owner == "" {
		art.Owner = "0:0"
	}
	su, err := d.prepareSetup(ctx, dk, ra, art, log)
	if err != nil {
		d.Store.AddEventT(store.TopicCrash, "error", "docker", a.Name, "não consegui recriar os contêineres: "+err.Error())
		return
	}
	cs, err := d.startSet(ctx, log, dk, ra, rel, art, su, cur.PortOff, missing)
	if err != nil {
		if docker.IsConflict(err) {
			return // "name in use": it exists, and Docker's own restart policy brings it back
		}
		d.Store.AddEventT(store.TopicCrash, "error", "docker", a.Name, "não consegui recriar os contêineres: "+err.Error())
		return
	}
	if err := joinProject(ctx, dk, su, ra.Name, cs); err != nil {
		d.Store.AddEventT("", "warn", "docker", a.Name, err.Error())
	}
	d.Store.AddEventT("", "info", "docker", a.Name, fmt.Sprintf("%d contêiner(es) da versão v%d recriado(s)", len(cs), rel.Seq))
}
