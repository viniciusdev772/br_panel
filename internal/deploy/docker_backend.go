package deploy

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/viniciusdev772/br_panel/internal/docker"
	"github.com/viniciusdev772/br_panel/internal/store"
	"github.com/viniciusdev772/br_panel/internal/sysinfo"
	"github.com/viniciusdev772/br_panel/internal/systemd"
)

// dockerRuntime holds the state of the container backend inside Deployer: the cached container
// list that status reads (the dashboard polls it) and the timings tests shorten.
type dockerRuntime struct {
	listMu sync.Mutex
	lists  map[string]*listEntry // by server name ("" = this one)

	guardMu sync.Mutex      // guards guarded
	guarded map[string]bool // servers whose metadata block rule was installed in this run

	buildMu  sync.Mutex // guards buildSem, created at the first build with the size of the setting
	buildSem chan struct{}
	// diskFree reports the free and total bytes of the filesystem of a folder (a hook for tests).
	diskFree func(dir string) (free, total int64)

	dial                 func(ctx context.Context, network, addr string) (net.Conn, error)
	every, stable, grace time.Duration
}

// dockerBackend is the container runtime: one container per instance, started beside the running
// ones on another block of host ports (blue/green), switched in nginx once healthy.
type dockerBackend struct{ d *Deployer }

// instanceOf is the instance number a container carries in its label.
func instanceOf(c docker.ContainerSummary) int {
	n, _ := strconv.Atoi(c.Labels[labelInstance])
	return n
}

// ofRelease picks the containers of one app and release, ordered by instance.
func ofRelease(list []docker.ContainerSummary, app string, seq int) []docker.ContainerSummary {
	var out []docker.ContainerSummary
	for _, c := range list {
		if c.Labels[labelApp] == app && c.Labels[labelRelease] == strconv.Itoa(seq) && c.Labels[labelKind] == "app" {
			out = append(out, c)
		}
	}
	sort.Slice(out, func(i, j int) bool { return instanceOf(out[i]) < instanceOf(out[j]) })
	return out
}

// activeContainers lists the containers of the app's active release straight from the daemon.
func (d *Deployer) activeContainers(ctx context.Context, dk *docker.Client, app string) ([]docker.ContainerSummary, store.Release, error) {
	rel, ok := d.Store.ActiveRelease(app)
	if !ok {
		return nil, rel, nil
	}
	if a, found := d.Store.Get(app); found && a.Docker.Source == "compose" {
		list, err := d.composeContainers(ctx, dk, app)
		return list, rel, err
	}
	list, err := dk.ListContainers(ctx, docker.ListOpts{All: true, Filters: map[string][]string{"label": {labelApp + "=" + app}}})
	return ofRelease(list, app, rel.Seq), rel, err
}

// removeContainers stops and deletes containers, whatever state the request context is in.
func removeContainers(dk *docker.Client, stopSeconds int, ids ...string) {
	ctx, cancel := detached(time.Minute)
	defer cancel()
	for _, id := range ids {
		if stopSeconds >= 0 {
			_ = dk.StopContainer(ctx, id, stopSeconds)
		}
		_ = dk.RemoveContainer(ctx, id, true, false)
	}
}

// ---- build ----

// build makes the image of the release: for the `image` source it pulls the reference (a registry
// outage does not block a redeploy when the image is already here), tags it brpanel/<app>:r<seq>
// and reads what the activation needs from it.
func (b dockerBackend) build(ctx context.Context, rc *runCtx) (artifact, error) {
	d, a, log := b.d, rc.app, rc.log
	sp := a.Docker
	if sp.Source != "image" && sp.Source != "dockerfile" && sp.Source != "auto" && sp.Source != "compose" {
		return artifact{}, fmt.Errorf("a origem %q de apps Docker não existe; use imagem, Dockerfile, automática ou compose", sp.Source)
	}
	if err := d.remoteDockerOK(a); err != nil {
		return artifact{}, err
	}
	dk, err := d.clientFor(ctx, a)
	if err != nil {
		return artifact{}, err
	}
	if sp.Source == "compose" {
		return b.buildCompose(ctx, dk, rc)
	}
	repo, tag := releaseImage(a.Name, rc.release.Seq)
	switch {
	case rc.shippedImage != "":
		if err := dk.TagImage(ctx, rc.shippedImage, repo, tag); err != nil {
			return artifact{}, fmt.Errorf("etiquetar a imagem enviada para a versão: %w", err)
		}
	case sp.Source == "dockerfile" || sp.Source == "auto":
		if err := b.buildDockerfile(ctx, dk, rc, repo+":"+tag); err != nil {
			return artifact{}, err
		}
	default:
		fmt.Fprintf(log, "baixando a imagem %s\n", sp.Image)
		if err := dk.PullImage(ctx, sp.Image, d.authFor(sp.Registry, sp.Image), log); err != nil {
			if ok, _ := dk.ImageExists(ctx, sp.Image); !ok || ctx.Err() != nil {
				if docker.IsRateLimited(err) {
					return artifact{}, errRateLimited
				}
				return artifact{}, err
			}
			fmt.Fprintf(log, "AVISO: não consegui baixar de novo (%v); usando a imagem que já está no servidor.\n", err)
		}
		if err := dk.TagImage(ctx, sp.Image, repo, tag); err != nil {
			return artifact{}, fmt.Errorf("etiquetar a imagem da versão: %w", err)
		}
	}
	art, err := b.artifactOf(ctx, dk, a, repo+":"+tag, log)
	if err != nil {
		return artifact{}, err
	}
	if sp.ContainerPort == 0 && art.ExposedPort > 0 {
		a.Docker.ContainerPort = art.ExposedPort
		rc.app = a
		fmt.Fprintf(log, "a imagem expõe a porta %d: usando-a como porta do contêiner\n", art.ExposedPort)
		if err := d.Store.UpdateConfig(a); err != nil {
			return artifact{}, err
		}
	}
	for _, v := range art.ImageVolumes {
		if !mountCovers(d.Store.ListMounts(a.Name), v) {
			fmt.Fprintf(log, "AVISO: a imagem declara VOLUME %s sem armazenamento no painel: os dados dele se perdem a cada deploy. Adicione um armazenamento com esse destino.\n", v)
		}
	}
	return art, nil
}

func mountCovers(ms []store.Mount, path string) bool {
	for _, m := range ms {
		if m.Target == path {
			return true
		}
	}
	return false
}

// artifactOf reads an image already on the host into an artifact.
func (b dockerBackend) artifactOf(ctx context.Context, dk *docker.Client, a store.App, image string, log io.Writer) (artifact, error) {
	info, err := dk.InspectImage(ctx, image)
	if err != nil {
		return artifact{}, fmt.Errorf("a imagem %s não está no servidor: %w", image, err)
	}
	art := artifact{Image: image, ImageID: info.ID, ExposedPort: info.Config.FirstTCPPort(), HasHealthcheck: info.Config.HasHealthcheck()}
	for v := range info.Config.Volumes {
		art.ImageVolumes = append(art.ImageVolumes, v)
	}
	sort.Strings(art.ImageVolumes)
	art.Owner = b.d.resolveOwner(ctx, dk, a, image, info.Config.User, log)
	return art, nil
}

// ---- activate ----

// dockerSetup is what every container of one start shares.
type dockerSetup struct {
	mounts dockerMounts
	dbc    dbContext
	// projNet is the network of the app's project ("" when none): the containers join it under
	// the app's name once they pass the gate, so the other services of the project reach them by
	// name (joinProject, docker_project.go).
	projNet string
}

// cand is a container this deploy created.
type cand struct {
	id, name string
	k, port  int
}

func targets(cs []cand) []target {
	var out []target
	for _, c := range cs {
		out = append(out, target{id: c.id, name: c.name, hostPort: c.port})
	}
	return out
}

func ids(cs []cand) []string {
	var out []string
	for _, c := range cs {
		out = append(out, c.id)
	}
	return out
}

func (d *Deployer) prepareSetup(ctx context.Context, dk *docker.Client, a store.App, art artifact, log io.Writer) (dockerSetup, error) {
	var su dockerSetup
	if _, err := dk.EnsureNetwork(ctx, docker.NetworkSpec{Name: appNetwork(a.Name),
		Labels: map[string]string{labelManaged: "1", labelKind: "net", labelApp: a.Name}}); err != nil {
		return su, fmt.Errorf("criar a rede do app: %w", err)
	}
	var err error
	// The project is read again: a deploy carries the app as it was when it started, and a service
	// moved between projects during the build must join the network of the project it is in now
	// (SyncProjectNetwork waits for the app's lock, so it runs before or after this start).
	pa := a
	if cur, ok := d.Store.Get(a.Name); ok {
		pa.Project = cur.Project
	}
	if su.projNet, err = ensureProjectNetwork(ctx, dk, pa); err != nil {
		return su, err
	}
	if a.Remote() { // databases are reached at their address in the private network
		if su.dbc, err = d.remoteDBContextOpen(a); err != nil {
			return su, err
		}
	} else if su.dbc, err = d.dockerDBContext(ctx, a, log); err != nil {
		return su, err
	}
	if su.mounts, err = d.prepareDockerMounts(ctx, a, art.Owner); err != nil {
		return su, err
	}
	return su, nil
}

// startSet creates and starts the containers of instances ks of a release on the block at
// offset off. A missing image is pulled once. On any error the ones already created are removed.
func (d *Deployer) startSet(ctx context.Context, log io.Writer, dk *docker.Client, a store.App, rel store.Release, art artifact, su dockerSetup, off int, ks []int) ([]cand, error) {
	env, err := dockerEnv(a, su.dbc, su.mounts.Env)
	if err != nil {
		return nil, err
	}
	var out []cand
	if slices.Contains(ks, 0) {
		d.logPublishFor(log, a)
	}
	fail := func(err error) ([]cand, error) {
		removeContainers(dk, 0, ids(out)...)
		return nil, err
	}
	for _, k := range ks {
		port := a.Port + off + k
		spec, err := d.containerSpec(a, art, rel, k, port, env, su.mounts.Mounts)
		if err != nil {
			return fail(err)
		}
		created, err := dk.CreateContainer(ctx, spec)
		if errors.Is(err, docker.ErrNoImage) {
			fmt.Fprintf(log, "a imagem %s não está no servidor: baixando\n", spec.Image)
			if perr := dk.PullImage(ctx, spec.Image, d.authFor(a.Docker.Registry, spec.Image), log); perr != nil {
				return fail(perr)
			}
			created, err = dk.CreateContainer(ctx, spec)
		}
		if err != nil {
			return fail(fmt.Errorf("criar o contêiner %s: %w", spec.Name, err))
		}
		out = append(out, cand{id: created.ID, name: spec.Name, k: k, port: port})
		for _, w := range created.Warnings {
			fmt.Fprintf(log, "AVISO do Docker: %s\n", w)
		}
		for _, n := range su.dbc.Networks {
			if err := dk.ConnectNetwork(ctx, n, created.ID, nil); err != nil {
				return fail(fmt.Errorf("conectar %s à rede %s: %w", spec.Name, n, err))
			}
		}
		if su.projNet != "" {
			if err := dk.ConnectNetwork(ctx, su.projNet, created.ID, []string{a.Name}); err != nil {
				return fail(fmt.Errorf("conectar %s à rede do projeto: %w", spec.Name, err))
			}
		}
		if err := dk.StartContainer(ctx, created.ID); err != nil {
			return fail(fmt.Errorf("iniciar %s: %w", spec.Name, err))
		}
		fmt.Fprintf(log, "contêiner %s iniciado\n", spec.Name)
	}
	return out, nil
}

// bringUp starts instances 0..n-1 of a release at offset off and waits for the gate. On failure
// it shows the containers' last output in the log and removes them.
func (d *Deployer) bringUp(ctx context.Context, log io.Writer, dk *docker.Client, a store.App, rel store.Release, art artifact, off, n int) ([]cand, error) {
	su, err := d.prepareSetup(ctx, dk, a, art, log)
	if err != nil {
		return nil, err
	}
	ks := make([]int, n)
	for k := range ks {
		ks[k] = k
	}
	cs, err := d.startSet(ctx, log, dk, a, rel, art, su, off, ks)
	if err != nil {
		return nil, err
	}
	if err := d.waitReady(ctx, dk, targets(cs), d.gateFor(a, art.HasHealthcheck), log); err != nil {
		lctx, cancel := detached(20 * time.Second)
		for _, c := range cs {
			fmt.Fprintf(log, "últimas linhas de %s:\n%s", c.name, containerTail(lctx, dk, c.id, 60))
		}
		cancel()
		removeContainers(dk, 0, ids(cs)...)
		return nil, err
	}
	if err := joinProject(ctx, dk, su, a.Name, cs); err != nil {
		removeContainers(dk, 0, ids(cs)...)
		return nil, err
	}
	return cs, nil
}

// activate puts the release in service: the new containers start beside the running ones on the
// idle port block, must pass the gate, then nginx switches to them and the old ones drain.
// The recreate strategy (and an app with a port but no domain, which has no nginx to switch)
// replaces them in place and restores the previous version when the new one is not healthy.
func (b dockerBackend) activate(ctx context.Context, rc *runCtx, art artifact) error {
	if rc.app.Docker.Source == "compose" {
		return b.activateCompose(ctx, rc, art)
	}
	d, log := b.d, rc.log
	a := rc.app
	if live, ok := d.Store.Get(a.Name); ok {
		a.PortOff, a.ActiveN, a.ActiveRelease = live.PortOff, live.ActiveN, live.ActiveRelease
	}
	defer d.invalidateList()
	dk, err := d.clientFor(ctx, a)
	if err != nil {
		return err
	}
	if msg := d.PortConflict(a); msg != "" {
		return errors.New(msg)
	}
	rel := rc.release
	n := max(a.Replicas, 1)
	hasPort := a.Docker.ContainerPort > 0
	prev, hasPrev := d.Store.ActiveRelease(a.Name)
	prevOff, prevN := a.PortOff, a.ActiveN

	// Containers of earlier crashed deploys have unless-stopped and would restart forever.
	all, err := dk.ListContainers(ctx, docker.ListOpts{All: true, Filters: map[string][]string{"label": {labelApp + "=" + a.Name}}})
	if err != nil {
		return err
	}
	var stale []string
	for _, c := range all {
		if !hasPrev || c.Labels[labelRelease] != strconv.Itoa(prev.Seq) {
			stale = append(stale, c.ID)
		}
	}
	removeContainers(dk, 0, stale...)
	var old []string
	if hasPrev {
		for _, c := range ofRelease(all, a.Name, prev.Seq) {
			old = append(old, c.ID)
		}
	}

	bluegreen := a.Docker.IsBlueGreen() && !(hasPort && a.Domain == "")
	off := 0
	if bluegreen && hasPort {
		var ok bool
		if off, ok = idleOffset(a, n); !ok {
			bluegreen = false
			fmt.Fprintln(log, "as portas livres não cabem ao lado da versão atual: este deploy troca os contêineres no lugar (recreate)")
		}
	} else if !bluegreen && a.Docker.IsBlueGreen() && hasPort {
		fmt.Fprintln(log, "sem domínio não há Nginx para trocar de versão sem parada: o deploy troca os contêineres no lugar; o app fica só em 127.0.0.1:"+strconv.Itoa(a.Port))
	}
	if !bluegreen && len(old) > 0 {
		fmt.Fprintln(log, "parando a versão anterior antes de subir a nova")
		removeContainers(dk, stopSeconds(a), old...)
	}
	if hasPort {
		for k := 0; k < n; k++ {
			if p := a.Port + off + k; !a.Remote() && portBusy(p) {
				return fmt.Errorf("a porta %d já está em uso%s; escolha outra porta ou libere-a", p, holdersNote(p))
			}
		}
	}

	cs, err := d.bringUp(ctx, log, dk, a, rel, art, off, n)
	if err != nil {
		switch {
		case !bluegreen && hasPrev:
			return fmt.Errorf("%w; %s", err, d.restore(log, dk, a, prev, prevOff, prevN))
		case hasPrev:
			return fmt.Errorf("%w; a versão v%d continua no ar", err, prev.Seq)
		}
		return err
	}

	// Persist BEFORE publishing: siteFor and every InstancePort read the new block from the row.
	if err := d.Store.FinishRelease(rel.ID, store.ReleaseRetired, art.Image, art.ImageID, ""); err != nil {
		removeContainers(dk, 0, ids(cs)...)
		return err
	}
	_ = d.Store.SetReleaseOwner(rel.ID, art.Owner)
	if err := d.Store.ActivateRelease(a.Name, rel.ID, off, a.Stride(), n); err != nil {
		removeContainers(dk, 0, ids(cs)...)
		return err
	}
	a.PortOff, a.ActiveN, a.ActiveRelease = off, n, rel.ID
	rc.app = a
	var perr error
	if hasPort {
		perr = rc.publish(ctx)
	} else {
		fmt.Fprintln(log, "app sem porta: não há site no Nginx")
	}
	if perr != nil {
		removeContainers(dk, 0, ids(cs)...)
		if hasPrev {
			_ = d.Store.ActivateRelease(a.Name, prev.ID, prevOff, prev.Stride, prevN)
			if !bluegreen {
				fmt.Fprintf(log, "%s\n", d.restore(log, dk, a, prev, prevOff, prevN))
			}
		} else {
			// The first release must not stay "active" with its containers gone.
			_ = d.Store.RetractRelease(a.Name, rel.ID, perr.Error())
		}
		return perr
	}
	// The Nginx step above has just issued (or found) the certificate: hand it to the container.
	if _, err := d.syncTLS(ctx, a, dk, ids(cs), log, true); err != nil {
		fmt.Fprintf(log, "AVISO: o certificado não foi entregue ao contêiner (%v); o painel tenta de novo depois.\n", err)
	}

	if bluegreen && len(old) > 0 {
		drain := a.Docker.DrainSeconds
		if drain <= 0 {
			drain = d.Settings().DockerDrainSecondsN()
		}
		if drain > 0 && hasPort {
			fmt.Fprintf(log, "a versão anterior continua %ds no ar para terminar as requisições em andamento\n", drain)
			select {
			case <-ctx.Done():
			case <-time.After(time.Duration(drain) * time.Second):
			}
		}
		removeContainers(dk, stopSeconds(a), old...)
		fmt.Fprintf(log, "versão v%d removida\n", prev.Seq)
	}
	d.retainReleases(context.WithoutCancel(ctx), dk, a, log)
	d.watchStable(ctx, dk, targets(cs), log)
	fmt.Fprintf(log, "versão v%d no ar\n", rel.Seq)
	return nil
}

// restore starts the previous release again after a replace-in-place deploy failed, and says
// how that went.
func (d *Deployer) restore(log io.Writer, dk *docker.Client, a store.App, prev store.Release, off, n int) string {
	ctx, cancel := detached(5 * time.Minute)
	defer cancel()
	pa := appAt(a, prev)
	art := artifact{Image: prev.Image, ImageID: prev.ImageID, Owner: prev.Owner}
	if info, err := dk.InspectImage(ctx, prev.Image); err == nil {
		art.HasHealthcheck = info.Config.HasHealthcheck()
	} else {
		return fmt.Sprintf("não consegui restaurar a versão v%d: a imagem não está mais no servidor", prev.Seq)
	}
	if art.Owner == "" {
		art.Owner = "0:0"
	}
	if _, err := d.bringUp(ctx, log, dk, pa, prev, art, off, max(n, 1)); err != nil {
		return fmt.Sprintf("não consegui restaurar a versão v%d: %v", prev.Seq, err)
	}
	return fmt.Sprintf("restaurada a versão v%d", prev.Seq)
}

func stopSeconds(a store.App) int {
	if a.Docker.StopTimeout > 0 {
		return a.Docker.StopTimeout
	}
	return defaultStopTimeout
}

func holdersNote(port int) string {
	if h := sysinfo.PortHolders(port); len(h) > 0 {
		return " por " + strings.Join(h, ", ")
	}
	return ""
}

// ---- scale / restart / control ----

// scale starts or removes instances of the active release without a deploy.
func (b dockerBackend) scale(ctx context.Context, a store.App, n int, log io.Writer) error {
	d := b.d
	if a.Docker.Source == "compose" {
		return errors.New("apps compose rodam uma instância de cada serviço; o número de réplicas não se aplica")
	}
	defer d.invalidateList()
	rel, ok := d.Store.ActiveRelease(a.Name)
	if !ok {
		return errors.New("a aplicação ainda não foi publicada")
	}
	cur, ok := d.Store.Get(a.Name)
	if !ok {
		return errors.New("aplicação não encontrada")
	}
	old, n := max(cur.ActiveN, 1), max(n, 1)
	if n == old {
		return nil
	}
	if n > rel.Stride {
		return fmt.Errorf("a reserva de portas dessa versão comporta %d instâncias: faça um deploy para aplicar a nova reserva", rel.Stride)
	}
	dk, err := d.clientFor(ctx, a)
	if err != nil {
		return err
	}
	grown := appAt(cur, rel)
	grown.Domain, grown.Replicas, grown.Port = cur.Domain, n, cur.Port
	grown.PortOff, grown.ActiveN, grown.ActiveRelease = cur.PortOff, cur.ActiveN, cur.ActiveRelease
	if msg := d.PortConflict(grown); msg != "" {
		return errors.New(msg)
	}
	hasPort := grown.Docker.ContainerPort > 0
	list, _, err := d.activeContainers(ctx, dk, a.Name)
	if err != nil {
		return err
	}
	if n > old {
		art := artifact{Image: rel.Image, ImageID: rel.ImageID, Owner: rel.Owner}
		if art.Owner == "" {
			art.Owner = "0:0"
		}
		info, ierr := dk.InspectImage(ctx, rel.Image)
		if ierr != nil {
			return fmt.Errorf("a imagem %s não está no servidor: %w", rel.Image, ierr)
		}
		art.HasHealthcheck = info.Config.HasHealthcheck()
		su, err := d.prepareSetup(ctx, dk, grown, art, log)
		if err != nil {
			return err
		}
		var ks []int
		for k := old; k < n; k++ {
			ks = append(ks, k)
		}
		cs, err := d.startSet(ctx, log, dk, grown, rel, art, su, cur.PortOff, ks)
		if err != nil {
			return err
		}
		if err := d.waitReady(ctx, dk, targets(cs), d.gateFor(grown, art.HasHealthcheck), log); err != nil {
			removeContainers(dk, 0, ids(cs)...)
			return err
		}
		if err := joinProject(ctx, dk, su, grown.Name, cs); err != nil {
			removeContainers(dk, 0, ids(cs)...)
			return err
		}
	}
	if hasPort && a.Domain != "" {
		if err := d.reloadSite(ctx, log, grown); err != nil {
			if n > old {
				var fresh []string
				for _, c := range d.freshAbove(ctx, dk, a.Name, rel.Seq, old) {
					fresh = append(fresh, c)
				}
				removeContainers(dk, 0, fresh...)
			}
			return err
		}
	}
	if n < old {
		if hasPort {
			select {
			case <-ctx.Done():
			case <-time.After(time.Duration(d.drainOf(cur)) * time.Second):
			}
		}
		var gone []string
		for _, c := range list {
			if instanceOf(c) >= n {
				gone = append(gone, c.ID)
			}
		}
		removeContainers(dk, stopSeconds(grown), gone...)
	}
	if err := d.Store.ActivateRelease(a.Name, rel.ID, cur.PortOff, rel.Stride, n); err != nil {
		return err
	}
	return d.Store.SetScaled(a.Name, n, time.Now())
}

// freshAbove lists the ids of containers of the release with instance >= from.
func (d *Deployer) freshAbove(ctx context.Context, dk *docker.Client, app string, seq, from int) []string {
	list, err := dk.ListContainers(ctx, docker.ListOpts{All: true, Filters: map[string][]string{"label": {labelApp + "=" + app}}})
	if err != nil {
		return nil
	}
	var out []string
	for _, c := range ofRelease(list, app, seq) {
		if instanceOf(c) >= from {
			out = append(out, c.ID)
		}
	}
	return out
}

func (d *Deployer) drainOf(a store.App) int {
	if a.Docker.DrainSeconds > 0 {
		return a.Docker.DrainSeconds
	}
	return d.Settings().DockerDrainSecondsN()
}

// restart restarts the instances one at a time, waiting for each to be ready when there are
// several so that nginx always has a live one.
func (b dockerBackend) restart(ctx context.Context, a store.App, log io.Writer) error {
	d := b.d
	defer d.invalidateList()
	if a.Docker.Source == "compose" {
		return b.composeRun(ctx, a, log, "restart")
	}
	dk, err := d.clientFor(ctx, a)
	if err != nil {
		return err
	}
	list, rel, err := d.activeContainers(ctx, dk, a.Name)
	if err != nil {
		return err
	}
	if len(list) == 0 {
		return errors.New("não há contêineres desta aplicação; faça um deploy")
	}
	ra := appAt(a, rel)
	ra.Port, ra.Domain = a.Port, a.Domain
	hasHC := false
	if info, err := dk.InspectImage(ctx, rel.Image); err == nil {
		hasHC = info.Config.HasHealthcheck()
	}
	for _, c := range list {
		before := 0 // restarts the container had already: only new ones mean a crash loop
		if info, err := dk.InspectContainer(ctx, c.ID); err == nil {
			before = info.RestartCount
		}
		if err := dk.RestartContainer(ctx, c.ID, stopSeconds(ra)); err != nil {
			return fmt.Errorf("reiniciar %s: %w", c.Name(), err)
		}
		if len(list) > 1 {
			hp, _ := strconv.Atoi(c.Labels[labelHostPort])
			if err := d.waitReady(ctx, dk, []target{{id: c.ID, name: c.Name(), hostPort: hp, restarts: before}}, d.gateFor(ra, hasHC), log); err != nil {
				fmt.Fprintf(log, "AVISO: %v; seguindo para a próxima.\n", err)
			}
		}
	}
	return nil
}

// control starts, stops or restarts every container of the active release.
func (b dockerBackend) control(ctx context.Context, a store.App, action string) (string, error) {
	d := b.d
	defer d.invalidateList()
	if a.Docker.Source == "compose" {
		var out bytes.Buffer
		if err := b.composeRun(ctx, a, &out, action); err != nil {
			return strings.TrimSpace(err.Error() + "\n" + out.String()), err
		}
		return "", nil
	}
	dk, err := d.clientFor(ctx, a)
	if err != nil {
		return err.Error(), err
	}
	list, rel, err := d.activeContainers(ctx, dk, a.Name)
	if err != nil {
		return err.Error(), err
	}
	if len(list) == 0 {
		err := errors.New("não há contêineres desta aplicação; faça um deploy")
		return err.Error(), err
	}
	t := stopSeconds(appAt(a, rel))
	for _, c := range list {
		switch action {
		case "start":
			err = dk.StartContainer(ctx, c.ID)
		case "stop":
			err = dk.StopContainer(ctx, c.ID, t)
		default:
			err = dk.RestartContainer(ctx, c.ID, t)
		}
		if err != nil {
			return err.Error(), err
		}
	}
	return "", nil
}

// ---- status / logs ----

// stateOf folds the states of a set of containers into systemd's vocabulary.
func stateOf(cs []docker.ContainerSummary) string {
	if len(cs) == 0 {
		return "unknown"
	}
	running, activating, failed := 0, false, false
	for _, c := range cs {
		switch c.State {
		case "running":
			running++
			if strings.Contains(c.Status, "health: starting") {
				activating = true
			}
			if strings.Contains(c.Status, "(unhealthy)") {
				failed = true
			}
		case "restarting":
			activating = true
		case "dead":
			failed = true
		case "exited":
			if !strings.HasPrefix(c.Status, "Exited (0)") && !strings.HasPrefix(c.Status, "Exited (143)") && !strings.HasPrefix(c.Status, "Exited (137)") { // stopped by SIGTERM/SIGKILL is a stop, not a crash
				failed = true
			}
		}
	}
	switch {
	case failed:
		return "failed"
	case activating:
		return "activating"
	case running == len(cs):
		return "active"
	}
	return "inactive"
}

func (b dockerBackend) containersOf(ctx context.Context, a store.App) ([]docker.ContainerSummary, error) {
	list, err := b.d.managedContainers(ctx, a)
	if err != nil {
		return nil, err
	}
	rel, ok := b.d.Store.ActiveRelease(a.Name)
	if !ok {
		return nil, nil
	}
	if a.Docker.Source == "compose" { // one project, every service: the release is the model, not a label
		var out, done []docker.ContainerSummary
		running := false
		for _, c := range list {
			if c.Labels[labelApp] != a.Name || c.Labels[labelKind] != "app" {
				continue
			}
			// A one-shot service (a migration) that finished with 0 is part of a healthy stack, not
			// a stopped one: it only counts when nothing else runs.
			if c.State == "exited" && strings.HasPrefix(c.Status, "Exited (0)") {
				done = append(done, c)
				continue
			}
			running = running || c.State == "running"
			out = append(out, c)
		}
		if !running {
			out = append(out, done...)
		}
		return out, nil
	}
	return ofRelease(list, a.Name, rel.Seq), nil
}

func (b dockerBackend) state(a store.App) string {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cs, err := b.containersOf(ctx, a)
	if err != nil {
		return "unknown"
	}
	return stateOf(cs)
}

func (b dockerBackend) status(a store.App) Status {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cs, err := b.containersOf(ctx, a)
	if err != nil {
		return Status{State: "unknown", Info: systemd.ServiceInfo{State: "unknown", SubState: "Docker parado"}}
	}
	st := Status{State: stateOf(cs)}
	st.Info.State = st.State
	dk := b.d.DockerFor(a)
	var oldest time.Time
	for _, c := range cs[:min(len(cs), 8)] {
		info, err := dk.InspectContainer(ctx, c.ID)
		if err != nil {
			continue
		}
		st.Info.Restarts += info.RestartCount
		if st.Info.SubState == "" {
			st.Info.SubState = info.State.Status
		}
		if info.State.Running {
			if st.Info.PID == 0 {
				st.Info.PID = info.State.Pid
			}
			if s := info.State.Started(); !s.IsZero() && (oldest.IsZero() || s.Before(oldest)) {
				oldest = s
			}
		}
	}
	if !oldest.IsZero() {
		st.Info.Uptime = int64(time.Since(oldest).Seconds())
	}
	return st
}

// logs merges the output of the active release's containers, oldest first, in the journal-like
// "time message" shape the log viewer reads.
func (b dockerBackend) logs(ctx context.Context, a store.App, lines int) string {
	dk, err := b.d.clientFor(ctx, a)
	if err != nil {
		return err.Error() + "\n"
	}
	if a.Docker.Source == "compose" {
		return b.composeLogs(ctx, dk, a, lines)
	}
	list, _, err := b.d.activeContainers(ctx, dk, a.Name)
	if err != nil || len(list) == 0 {
		return "(nenhum contêiner em execução; faça um deploy)\n"
	}
	var sets [][]docker.LogLine
	for _, c := range list {
		ls, err := dk.Logs(ctx, c.ID, docker.LogOpts{Tail: lines, Timestamps: true})
		if err != nil {
			continue
		}
		if len(list) > 1 {
			for i := range ls {
				ls[i].Text = "[" + strconv.Itoa(instanceOf(c)) + "] " + ls[i].Text
			}
		}
		sets = append(sets, ls)
	}
	merged := docker.MergeLogs(sets...)
	if len(merged) > lines {
		merged = merged[len(merged)-lines:]
	}
	var sb strings.Builder
	for _, l := range merged {
		sb.WriteString(l.Format() + "\n")
	}
	return sb.String()
}

// ---- remove / published ----

// remove deletes everything the app has in Docker: every release's containers (with their
// anonymous volumes), the release images and the app network. A daemon that is down is not an
// error: the janitor (sweepOrphans) and the next Reconcile remove what belongs to apps that no
// longer exist.
func (b dockerBackend) remove(ctx context.Context, a store.App, log io.Writer) error {
	d := b.d
	defer d.invalidateList()
	dk, err := d.clientFor(ctx, a)
	if err != nil {
		return nil
	}
	if a.Docker.Source == "compose" {
		b.composeRemove(ctx, dk, a)
	}
	list, err := dk.ListContainers(ctx, docker.ListOpts{All: true, Filters: map[string][]string{"label": {labelApp + "=" + a.Name}}})
	if err == nil {
		for _, c := range list {
			_ = dk.StopContainer(ctx, c.ID, 5)
			_ = dk.RemoveContainer(ctx, c.ID, true, true)
		}
	}
	d.removeAppImages(ctx, dk, a.Name)
	_ = dk.RemoveNetwork(ctx, appNetwork(a.Name))
	return nil
}

// removeAppImages deletes every brpanel/<app>:* tag.
func (d *Deployer) removeAppImages(ctx context.Context, dk *docker.Client, app string) {
	imgs, err := dk.ListImages(ctx, map[string][]string{"reference": {"brpanel/" + app + ":*", "brpanel/" + app + "/*"}})
	if err != nil {
		return
	}
	for _, im := range imgs {
		for _, t := range im.RepoTags {
			if strings.HasPrefix(t, "brpanel/"+app+":") || strings.HasPrefix(t, "brpanel/"+app+"/") {
				_, _ = dk.RemoveImage(ctx, t, false)
			}
		}
	}
}

func (b dockerBackend) published(a store.App) bool {
	_, ok := b.d.Store.ActiveRelease(a.Name)
	return ok
}
