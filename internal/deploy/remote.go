package deploy

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/viniciusdev772/br_panel/internal/githubapp"
	"github.com/viniciusdev772/br_panel/internal/nginx"
	"github.com/viniciusdev772/br_panel/internal/node"
	"github.com/viniciusdev772/br_panel/internal/store"
	"github.com/viniciusdev772/br_panel/internal/templates"
)

// An app on another server (store.App.Node, docs/adr/0010) is cloned, detected and built on that
// server through its agent, and runs there as the same systemd units. Nginx and the certificates
// stay on the panel's server, which reaches the instances at the server's address in the private
// WireGuard network. Docker apps have their own rules (docker_remote.go); templates are written
// through the agent (remote_runtime.go) and storage is made on the app's server through
// node.Storage (volumes_remote.go).

// offline is the server called name when the panel has no way to reach it.
func offline(name string) node.Node {
	return node.NewRemote(name, func(context.Context) (net.Conn, error) { return nil, node.ErrUnreachable })
}

// ErrRemoteDocker is the answer to a docker app on another server.
var ErrRemoteDocker = errors.New("apps Docker ainda rodam só neste servidor; escolha \"Este servidor\" ou use o runtime systemd")

// wgIP is the address of the app's server in the private network.
func (d *Deployer) wgIP(a store.App) (string, error) {
	n, ok := d.Store.GetNode(a.Node)
	if !ok {
		return "", fmt.Errorf("o servidor %q não existe mais no painel", a.Node)
	}
	if n.WGIP == "" || n.WGPubKey == "" {
		return "", fmt.Errorf("o servidor %q ainda não entrou na rede privada (WireGuard): sem ela o Nginx deste servidor não alcança a app. Veja em Servidores se ele está ligado e se a porta UDP do WireGuard está aberta aqui", a.Node)
	}
	return n.WGIP, nil
}

// viaPanel reports whether the panel's Nginx carries, or may still carry, the traffic of a remote
// app over the private network: always with the edge on the panel, and with the edge on the app's
// server until that edge took over (nginx installed, vhost applied, DNS pointed) and the panel's
// vhost was removed (leavePanelEdge, moveToNodeEdge). Until then the instances keep answering on
// the private network, so a switch that fails halfway never leaves the domain without a route.
func (d *Deployer) viaPanel(a store.App) bool {
	return !a.EdgeOnNode() || d.nginx().Published(a.Name)
}

// listenHost is where the app binds: ListenHost, except that an app with a domain (or a clone
// waiting to receive one upon promotion) on another server whose traffic goes through the panel
// (viaPanel) listens on its address in the private network (so the panel's Nginx reaches it
// without exposing the app to the internet). Once the edge on the app's own server took over, the
// app listens on 127.0.0.1 there.
func (d *Deployer) listenHost(a store.App) string {
	if a.Remote() && (a.Domain != "" || a.ClonedFrom != "") && d.viaPanel(a) {
		if ip, err := d.wgIP(a); err == nil {
			return ip
		}
	}
	return ListenHost(a)
}

// instanceHost is the address an instance answers at on its own server ("" = 127.0.0.1).
func (d *Deployer) instanceHost(a store.App) string {
	if h := d.listenHost(a); h != "0.0.0.0" && h != "127.0.0.1" {
		return h
	}
	return ""
}

// site is the nginx vhost of the app, pointing at the server its instances run on: the server's
// WireGuard IP when the panel holds the edge, and 127.0.0.1 when the edge runs on the app's own
// server, except for systemd instances still listening on the private network during the switch
// (containers of a remote app always answer on loopback too, see publishIPs).
func (d *Deployer) site(a store.App) nginx.Site {
	if a.Remote() && d.viaPanel(a) && !(a.EdgeOnNode() && a.IsDocker()) {
		if ip, err := d.wgIP(a); err == nil {
			return siteAt(a, ip)
		}
	}
	return siteFor(a)
}

// InstanceAddr is host:port where the first instance of the app answers, as seen from this panel
// (the address the vhost proxies to): loopback here, the private network for another server.
func (d *Deployer) InstanceAddr(a store.App) string { return d.site(a).Upstream }

// remoteUser is the account commands run as on another server: the agent never runs repository
// code as root.
func (d *Deployer) remoteUser() (string, error) {
	u := d.Settings().AppUser
	if u == "" {
		return "", errors.New("publicar em outro servidor exige o usuário das apps (Configurações → usuário das aplicações)")
	}
	return u, nil
}

// runOn is run on the server srv: the command and its output go to log, never its environment.
func (d *Deployer) runOn(ctx context.Context, srv node.Node, log io.Writer, dir string, env []string, name string, args ...string) error {
	user, err := d.remoteUser()
	if err != nil {
		return err
	}
	fmt.Fprintf(log, "$ %s %s\n", name, strings.Join(args, " "))
	return srv.Exec(ctx, node.Cmd{Name: name, Args: args, Dir: dir, Env: env, User: user}, log)
}

// captureOn is capture on the server srv (standard error included, trimmed).
func (d *Deployer) captureOn(ctx context.Context, srv node.Node, dir string, env []string, name string, args ...string) (string, error) {
	user, err := d.remoteUser()
	if err != nil {
		return "", err
	}
	var out bytes.Buffer
	err = srv.Exec(ctx, node.Cmd{Name: name, Args: args, Dir: dir, Env: env, User: user}, &out)
	return strings.TrimSpace(out.String()), err
}

// deployRemote is deploy for a systemd app on another server.
func (d *Deployer) deployRemote(ctx context.Context, a store.App, log io.Writer, opts startOpts) error {
	if a.IsDocker() {
		return ErrRemoteDocker
	}
	tpl, fromTemplate := templates.ForRepo(a.Repo)
	if strings.HasPrefix(a.Repo, templates.RefPrefix) && !fromTemplate {
		return fmt.Errorf("o template %q não existe mais nesta versão do painel", strings.TrimPrefix(a.Repo, templates.RefPrefix))
	}
	user, err := d.remoteUser()
	if err != nil {
		return err
	}
	if a.Domain != "" && !a.EdgeOnNode() {
		if _, err := d.wgIP(a); err != nil {
			return err
		}
	}
	srv := d.serverFor(a)
	fmt.Fprintf(log, "servidor: %s (o código é baixado, construído e executado lá)\n", a.Node)
	if err := srv.EnsureUser(user); err != nil {
		return fmt.Errorf("usuário das apps no servidor %s: %w", a.Node, err)
	}
	// The shared build cache of that server (<data>/cache): the same variables as on this one.
	useCache := d.prepareRemoteCache(ctx, srv, user, log)
	env, err := d.buildEnv(a, useCache)
	if err != nil {
		return err
	}
	if fromTemplate {
		if err := checkTemplateVersion(env); err != nil {
			return err
		}
	}
	appDir, src := d.Paths.AppDir(a.Name), d.Paths.SrcDir(a.Name)
	// The installation token reaches git only, through GIT_CONFIG_* in its environment; the
	// environment crosses the encrypted tunnel in the request body and is never logged there.
	gitEnv := githubapp.AuthEnv(ctx, d.GitHub(), a.Repo, env, log)
	if err := srv.MkdirAll(appDir, user); err != nil {
		return fmt.Errorf("pasta da aplicação no servidor %s: %w", a.Node, err)
	}
	if opts.clean {
		fmt.Fprintln(log, "limpando o código baixado, as dependências e o cache do app (build do zero)")
		for _, p := range append([]string{src}, privateCaches...) {
			if p != src {
				p = filepath.Join(appDir, p)
			}
			if err := srv.RemoveAll(p); err != nil {
				return err
			}
		}
		if err := srv.Remove(d.depsFile(a.Name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	if fromTemplate && tpl.FilesBased() {
		if err := d.writeTemplateFilesOn(srv, tpl, src, user, log); err != nil {
			return err
		}
	} else if err := d.fetchGitOn(ctx, srv, a, appDir, src, gitEnv, log); err != nil {
		return err
	}
	info, err := srv.Project(src, a.RootDir)
	if err != nil {
		return err
	}
	if a.RootDir != "" {
		fmt.Fprintf(log, "monorepo: a aplicação vive em %s\n", a.RootDir)
	}
	if fromTemplate {
		if err := d.ensureRequiresOn(ctx, srv, a, tpl.Requires, log); err != nil {
			return err
		}
	}
	if a, err = d.autoConfigureRemote(ctx, srv, a, src, info, log); err != nil {
		return err
	}
	if env, err = d.buildEnv(a, useCache); err != nil {
		return err
	}
	rc := &runCtx{app: a, env: env, src: src, proj: d.ProjectDir(a), useCache: useCache, log: log, clean: opts.clean}
	rc.mounts = func() (mountSetup, error) { return d.prepareMounts(ctx, rc.app) }
	rc.publish = func(ctx context.Context) error { return d.publishStep(ctx, rc.app, log, opts) }
	be := systemdBackend{d}
	art, err := be.build(ctx, rc)
	if err != nil {
		return err
	}
	unlock, err := d.lockApp(ctx, a.Name)
	if err != nil {
		return err
	}
	defer unlock()
	return be.activate(ctx, rc, art)
}

// fetchGitOn is fetchGit on the app's server.
func (d *Deployer) fetchGitOn(ctx context.Context, srv node.Node, a store.App, appDir, src string, gitEnv []string, log io.Writer) error {
	if srv.Exists(filepath.Join(src, ".git")) {
		if url, _ := d.captureOn(ctx, srv, src, gitEnv, "git", "config", "--get", "remote.origin.url"); url != a.Repo {
			fmt.Fprintln(log, "repositório mudou; clonando novamente")
			if err := srv.RemoveAll(src); err != nil {
				return err
			}
		}
	} else if err := srv.RemoveAll(src); err != nil {
		return err
	}
	if !srv.Exists(src) {
		return d.runOn(ctx, srv, log, appDir, gitEnv, "git", "clone", "--depth", "1", "--branch", a.Branch, "--", a.Repo, src)
	}
	if err := d.runOn(ctx, srv, log, src, gitEnv, "git", "fetch", "--depth", "1", "origin", a.Branch); err != nil {
		return err
	}
	return d.runOn(ctx, srv, log, src, gitEnv, "git", "reset", "--hard", "FETCH_HEAD")
}

// autoConfigureRemote is autoConfigure with what the app's server detected and lacks.
func (d *Deployer) autoConfigureRemote(ctx context.Context, srv node.Node, a store.App, src string, info node.ProjectInfo, log io.Writer) (store.App, error) {
	if a.StartCmd != "" {
		return a, nil
	}
	det := info.Det
	if det == nil {
		return a, fmt.Errorf("não consegui detectar o tipo do código (procurei package.json, go.mod, requirements.txt, Cargo.toml, Gemfile, composer.json, index.html…). Informe o comando de início ou adicione um Procfile")
	}
	fmt.Fprintf(log, "detectado: %s\n", det.Kind)
	for _, n := range det.Notes {
		fmt.Fprintf(log, "  nota: %s\n", n)
	}
	if det.Start == "" {
		return a, fmt.Errorf("código %s detectado, mas sem comando de início conhecido; informe-o ou adicione um Procfile", det.Kind)
	}
	if len(info.Missing) > 0 {
		// Like on this server: install what the closed list of runtimes covers and look again.
		progs := make([]string, len(info.Missing))
		for i, m := range info.Missing {
			progs[i] = programOf(m)
		}
		if _, err := d.installRuntimes(ctx, srv, progs, log); err != nil {
			return a, err
		}
		again, err := srv.Project(src, a.RootDir)
		if err != nil {
			return a, err
		}
		if len(again.Missing) > 0 {
			return a, fmt.Errorf("faltam programas no servidor %s: %s. Instale-os lá", a.Node, strings.Join(again.Missing, ", "))
		}
	}
	return d.applyDetection(a, det, log)
}

// verifyRemotePorts is the post-deploy check of an app on another server: each instance must
// answer on its address there and, with a domain, the panel must reach it through the private
// network (what Nginx does). Only warnings, like verifyPorts.
func (d *Deployer) verifyRemotePorts(ctx context.Context, a store.App, log io.Writer) {
	if a.Port == 0 {
		return
	}
	srv, host := d.serverFor(a), d.instanceHost(a)
	wait := d.watchTimes.idle
	if a.Domain != "" {
		wait = d.watchTimes.site
	}
	for k := 0; k < max(a.Replicas, 1); k++ {
		port := a.InstancePort(k)
		if !srv.Listening(ctx, host, port, wait) {
			fmt.Fprintf(log, "AVISO: a instância %d não respondeu na porta %d do servidor %s em %s. Confira os logs do app: ele precisa escutar em $HOST:$PORT.\n", k, port, a.Node, wait)
			continue
		}
		if host != "" && d.Server != nil && !d.Server.Listening(ctx, host, port, wait) {
			fmt.Fprintf(log, "AVISO: o painel não alcança %s pela rede privada; o site vai responder 502 até isso mudar. Confira se a porta UDP do WireGuard está aberta neste servidor.\n", net.JoinHostPort(host, strconv.Itoa(port)))
		}
	}
}

// execJobRemote runs a scheduled task of an app on another server.
func (d *Deployer) execJobRemote(ctx context.Context, a store.App, j store.Job, w io.Writer) (int, error) {
	env, err := d.buildEnv(a, false)
	if err != nil {
		return -1, err
	}
	env = append(env, "BRPANEL_APP="+a.Name, "BRPANEL_JOB="+j.Name)
	user, err := d.remoteUser()
	if err != nil {
		return -1, err
	}
	err = d.serverFor(a).Exec(ctx, node.Cmd{Name: "/bin/sh", Args: []string{"-c", j.Command}, Dir: d.ProjectDir(a), Env: env, User: user}, w)
	if err == nil {
		return 0, nil
	}
	// The exit code crosses the tunnel as text ("/bin/sh: exit status 3").
	if _, code, ok := strings.Cut(err.Error(), "exit status "); ok && ctx.Err() == nil {
		if n, cerr := strconv.Atoi(strings.TrimSpace(code)); cerr == nil {
			return n, nil
		}
	}
	return -1, err
}
