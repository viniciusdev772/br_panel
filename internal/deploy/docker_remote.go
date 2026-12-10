package deploy

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"

	"github.com/viniciusdev772/br_panel/internal/dbengine"
	"github.com/viniciusdev772/br_panel/internal/docker"
	"github.com/viniciusdev772/br_panel/internal/githubapp"
	"github.com/viniciusdev772/br_panel/internal/node"
	"github.com/viniciusdev772/br_panel/internal/store"
)

// Docker apps on another server (docs/adr/0010, 0008). The containers run in that server's
// daemon, reached through its agent (docker.NewWithDialer); the release images brpanel/<app>:rN
// live there; the container health gate probes from there (node.Prober), because a container's
// address exists only on its own machine; the ports are published on the server's address in the
// private network so the Nginx of this server reaches them.
//
// Every source but compose works there: `image` is pulled by that daemon, `dockerfile` and `auto`
// are built there too: the repository is cloned there (as for a systemd app) and the agent runs
// `docker buildx build` on that checkout (docker_remotebuild.go). Compose reads and writes the
// checkout, the models and the volume folders from the panel's own file system. Storage (volumes,
// mounted files) is made on the app's server (volumes_remote.go).

// ErrRemoteDockerSource is the answer to a compose app on another server.
var ErrRemoteDockerSource = errors.New("em outro servidor, apps Docker aceitam as origens \"imagem\", \"Dockerfile\" e \"automática\"; a origem \"compose\" ainda só funciona em \"Este servidor\"")

// remoteDockerOK checks what an app on another server may use. A local app always passes.
func (d *Deployer) remoteDockerOK(a store.App) error {
	if !a.Remote() || !a.IsDocker() {
		return nil
	}
	if a.Docker.Source == "compose" {
		return ErrRemoteDockerSource
	}
	if strings.Contains(a.Env, "${{") {
		if _, err := d.remoteDBContext(a); err != nil {
			return err
		}
	}
	return nil
}

// remoteDBContext resolves the database references of a container app on another server: a
// database on a server of the private network is reached at that server's address there, the
// same one the app's server uses to reach another (the databases of a remote server listen on it).
// A database of the panel's own server listens on loopback only and cannot be reached from there.
func (d *Deployer) remoteDBContext(a store.App) (dbContext, error) {
	dbs := d.Store.ListDatabases()
	out := dbContext{DBs: dbs, Target: dbengine.TargetForNode(a.Node, d.Store.ListNodes())}
	out.Target.Docker = true
	if _, unknown := dbengine.ResolveFor(a.Env, dbs, out.Target); len(unknown) > 0 {
		return out, fmt.Errorf("as referências %s não alcançam o servidor %s: o banco não existe ou a rede privada ainda não está pronta", strings.Join(unknown, ", "), a.Node)
	}
	return out, nil
}

// remoteDBContextOpen is remoteDBContext for a deploy: the databases of the panel's own server
// that the app mentions are opened on the private network first (dbexpose.go).
func (d *Deployer) remoteDBContextOpen(a store.App) (dbContext, error) {
	if err := d.exposeRefs(a); err != nil {
		return dbContext{}, err
	}
	return d.remoteDBContext(a)
}

// publishIP is the address a container's host port is bound to: loopback, except for an app with a
// domain on another server reached through the panel (viaPanel), which listens on its address in
// the private network (Nginx is on the panel's server, and the app must not be reachable from the
// internet).
func (d *Deployer) publishIP(a store.App) string {
	if a.Remote() {
		return cmp.Or(d.instanceHost(a), "127.0.0.1")
	}
	return "127.0.0.1"
}

// publishIPs are all the addresses a container's host port is bound to: publishIP and, on another
// server, loopback as well. Both vhosts then reach every container whatever the edge: the panel's
// through the private network, the server's own through loopback. That keeps the domain routed
// while the edge moves either way, and after a failed deploy restores the previous version.
func (d *Deployer) publishIPs(a store.App) []string {
	if ip := d.publishIP(a); ip != "127.0.0.1" {
		return []string{ip, "127.0.0.1"}
	}
	return []string{"127.0.0.1"}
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

// deployRemoteDocker is deploy for a docker app on another server: an image is pulled by that
// server's daemon; a Dockerfile (or the automatic one) is built there, on a checkout made there.
func (d *Deployer) deployRemoteDocker(ctx context.Context, a store.App, log io.Writer, opts startOpts) error {
	if err := d.remoteDockerOK(a); err != nil {
		return err
	}
	if a.Domain != "" && !a.EdgeOnNode() {
		if _, err := d.wgIP(a); err != nil {
			return err
		}
	}
	srv := d.serverFor(a)
	fmt.Fprintf(log, "servidor: %s (a imagem é %s e os contêineres rodam lá)\n", a.Node, map[bool]string{true: "construída", false: "baixada"}[a.Docker.Source != "image"])
	env, err := d.buildEnv(a, false)
	if err != nil {
		return err
	}
	d.ensureRemoteGuard(ctx, a, log)
	rc := &runCtx{app: a, env: env, log: log, clean: opts.clean}
	rc.publish = func(ctx context.Context) error { return d.publishApp(ctx, rc.app, log) }
	shippedRef, commit, msg := d.tryShipMoveImage(ctx, a, opts, log)
	rc.shippedImage = shippedRef
	if shippedRef == "" && a.Docker.NeedsRepo() {
		if commit, msg, err = d.remoteCheckout(ctx, srv, rc, opts); err != nil {
			return err
		}
	}
	if rc.release, err = d.Store.BeginRelease(a.Name, opts.reason, commit, msg, snapshotOf(a)); err != nil {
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

// remoteCheckout clones (or updates) the repository on the app's server, as the apps' user, and
// fills rc.src and rc.proj. It returns the commit and its subject for the release.
func (d *Deployer) remoteCheckout(ctx context.Context, srv node.Node, rc *runCtx, opts startOpts) (commit, msg string, err error) {
	a, log := rc.app, rc.log
	user, err := d.remoteUser()
	if err != nil {
		return "", "", err
	}
	if err := srv.EnsureUser(user); err != nil {
		return "", "", fmt.Errorf("usuário das apps no servidor %s: %w", a.Node, err)
	}
	appDir, src := d.Paths.AppDir(a.Name), d.Paths.SrcDir(a.Name)
	gitEnv := githubapp.AuthEnv(ctx, d.GitHub(), a.Repo, rc.env, log)
	if err := srv.MkdirAll(appDir, user); err != nil {
		return "", "", fmt.Errorf("pasta da aplicação no servidor %s: %w", a.Node, err)
	}
	if opts.clean {
		fmt.Fprintln(log, "limpando o código baixado e o cache do app (build do zero)")
		for _, p := range append([]string{src}, privateCaches...) {
			if p != src {
				p = filepath.Join(appDir, p)
			}
			if err := srv.RemoveAll(p); err != nil {
				return "", "", err
			}
		}
	}
	if err := d.fetchGitOn(ctx, srv, a, appDir, src, gitEnv, log); err != nil {
		return "", "", err
	}
	if _, err := srv.Project(src, a.RootDir); err != nil { // the folder is a real one, no link on the way
		return "", "", err
	}
	if a.RootDir != "" {
		fmt.Fprintf(log, "monorepo: a aplicação vive em %s\n", a.RootDir)
	}
	rc.src, rc.proj = src, d.ProjectDir(a)
	commit, _ = d.captureOn(ctx, srv, src, gitEnv, "git", "rev-parse", "HEAD")
	msg, _ = d.captureOn(ctx, srv, src, gitEnv, "git", "log", "-1", "--format=%s")
	return commit, msg, nil
}

// CheckRemoteDocker is what the form of an app on another server must satisfy (nil for a local
// app or a systemd one).
func (d *Deployer) CheckRemoteDocker(a store.App) error { return d.remoteDockerOK(a) }

// hookCLI attaches the CLI of the server's agent (build, compose) to the client of its daemon.
func (d *Deployer) hookCLI(name string, dk *docker.Client) *docker.Client {
	if dk == nil || !dk.Remote() || d.Servers == nil {
		return dk
	}
	if cli, ok := d.Servers(name).(node.DockerCLI); ok {
		dk.UseRemoteCLI(remoteCLI{cli})
	}
	return dk
}

// InstallDockerOn installs Docker Engine on the server called name through its agent and streams
// the log. Nothing is touched when an engine already answers there.
func (d *Deployer) InstallDockerOn(ctx context.Context, name string, log io.Writer) error {
	var srv node.Node
	if d.Servers != nil {
		srv = d.Servers(name)
	}
	cli, ok := srv.(node.DockerCLI)
	if !ok {
		return fmt.Errorf("sem contato com o servidor %s", name)
	}
	if err := cli.DockerInstall(ctx, log); err != nil {
		return fmt.Errorf("instalar o Docker no servidor %s: %w", name, err)
	}
	return nil
}

// ensureRemoteGuard makes the app's server drop the cloud metadata address for containers (the
// DOCKER-USER rule the panel keeps on its own server) once per server and panel run: it writes
// the same oneshot unit through the agent and enables it. Only a warning when it fails: the
// server may have no iptables.
func (d *Deployer) ensureRemoteGuard(ctx context.Context, a store.App, log io.Writer) {
	if !a.Remote() || !d.Settings().DockerBlocksMetadata() {
		return
	}
	d.dk.guardMu.Lock()
	done := d.dk.guarded[a.Node]
	d.dk.guardMu.Unlock()
	if done {
		return
	}
	srv := d.serverFor(a)
	unit := filepath.Join(d.Settings().UnitDir, docker.MetadataUnitName)
	err := srv.WriteFile(unit, []byte(docker.MetadataUnit()), 0o644)
	if err == nil {
		if err = srv.Systemctl(ctx, io.Discard, "daemon-reload"); err == nil {
			err = srv.Systemctl(ctx, io.Discard, "enable", "--now", docker.MetadataUnitName)
		}
	}
	if err != nil {
		fmt.Fprintf(log, "AVISO: não consegui ligar o bloqueio do endereço de metadados da nuvem em %s: %v\n", a.Node, err)
		return
	}
	d.dk.guardMu.Lock()
	if d.dk.guarded == nil {
		d.dk.guarded = map[string]bool{}
	}
	d.dk.guarded[a.Node] = true
	d.dk.guardMu.Unlock()
}

// onServer is " no servidor X" for an app on another server.
func onServer(a store.App) string {
	if a.Remote() {
		return " no servidor " + a.Node
	}
	return ""
}
