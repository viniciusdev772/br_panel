// Package deploy turns an app definition into a running service: clone, detect, build,
// systemd unit, Nginx/SSL. It also owns the on-disk layout of an app.
package deploy

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/viniciusdev772/br_panel/internal/buildcache"
	"github.com/viniciusdev772/br_panel/internal/cloudflare"
	"github.com/viniciusdev772/br_panel/internal/dbengine"
	"github.com/viniciusdev772/br_panel/internal/docker"
	"github.com/viniciusdev772/br_panel/internal/githubapp"
	"github.com/viniciusdev772/br_panel/internal/nginx"
	"github.com/viniciusdev772/br_panel/internal/node"
	"github.com/viniciusdev772/br_panel/internal/nodeenv"
	"github.com/viniciusdev772/br_panel/internal/settings"
	"github.com/viniciusdev772/br_panel/internal/store"
	"github.com/viniciusdev772/br_panel/internal/systemd"
	"github.com/viniciusdev772/br_panel/internal/templates"
	"github.com/viniciusdev772/br_panel/internal/validate"
)

const (
	deployTimeout         = 20 * time.Minute
	templateDeployTimeout = 60 * time.Minute
)

// Paths is the on-disk layout of the data directory.
type Paths struct{ Data string }

func (p Paths) AppDir(n string) string { return filepath.Join(p.Data, "apps", n) }
func (p Paths) SrcDir(n string) string { return filepath.Join(p.AppDir(n), "src") }

// ProjectDir is where the app's code lives: the checkout, or the app's RootDir folder inside it
// (a monorepo). Builds run there and so does the service. RootDir is validated when the app is
// saved; checkProjectDir verifies the folder after every checkout.
func (d *Deployer) ProjectDir(a store.App) string {
	return filepath.Join(d.Paths.SrcDir(a.Name), filepath.FromSlash(a.RootDir))
}

// checkProjectDir makes sure the app's RootDir exists in the checkout, is a real folder and is
// not reached through a symbolic link: the repository is not trusted, and the panel (root)
// creates mount points inside the project.
func (d *Deployer) checkProjectDir(a store.App) error {
	if a.RootDir == "" {
		return nil
	}
	if _, err := validate.RootDir(a.RootDir); err != nil {
		return err
	}
	src, proj := d.Paths.SrcDir(a.Name), d.ProjectDir(a)
	if err := noSymlinks(src, proj); err != nil {
		return fmt.Errorf("diretório raiz %q: %w", a.RootDir, err)
	}
	if fi, err := os.Stat(proj); err != nil || !fi.IsDir() {
		return fmt.Errorf("o diretório raiz %q não existe no repositório (branch %s); confira o nome da pasta", a.RootDir, a.Branch)
	}
	return nil
}

func (p Paths) LogFile(n string) string { return filepath.Join(p.Data, "logs", n+".log") }
func (p Paths) EnvFile(n string) string { return filepath.Join(p.Data, "env", n+".env") }

// VolumesDir holds the volume mounts of an app; each subfolder is one volume, owned by the app
// user and shared by every instance.
func (p Paths) VolumesDir(n string) string { return filepath.Join(p.Data, "volumes", n) }

// VolumeDir is the folder of one volume mount of an app.
func (p Paths) VolumeDir(n, name string) string { return filepath.Join(p.VolumesDir(n), name) }

// FilesDir holds the contents of the "file" mounts of an app, one file per mount id.
func (p Paths) FilesDir(n string) string { return filepath.Join(p.Data, "files", n) }

// FileMount is the file written for a "file" mount, mounted read-only into the service.
func (p Paths) FileMount(n string, id int64) string {
	return filepath.Join(p.FilesDir(n), strconv.FormatInt(id, 10))
}

// VolumeBackupDir keeps the .tar.gz backups of an app's volumes, outside them (a backup inside a
// volume would copy the previous backups too).
func (p Paths) VolumeBackupDir(n string) string {
	return filepath.Join(p.Data, "backups", "volumes", n)
}

// VolumeLogFile is the log of the volume backups and restores of an app.
func (p Paths) VolumeLogFile(n string) string {
	return filepath.Join(p.Data, "logs", "volume-"+n+".log")
}

// EnvFileN is the environment file of instance k (instance 0 uses EnvFile). Each instance has its
// own file because PORT differs, and systemd lets EnvironmentFile override Environment=.
func (p Paths) EnvFileN(n string, k int) string {
	if k <= 0 {
		return p.EnvFile(n)
	}
	return filepath.Join(p.Data, "env", fmt.Sprintf("%s.r%d.env", n, k))
}

// Deployer deploys apps. Settings and GitHub are functions so that changes made in the UI apply immediately.
type Deployer struct {
	Store    *store.Store
	Paths    Paths
	DataDir  string
	Settings func() settings.Settings
	GitHub   func() *githubapp.Client
	Node     *nodeenv.Installer // installs Node.js (nvm) when a project needs it; may be nil
	// Server is the panel's own machine (docs/adr/0010): New sets node.Local, tests a fake.
	Server node.Node
	// Servers returns the other server called name (an app's Node); server.New sets it from the
	// agents' hub. nil, or a nil answer, means the server cannot be reached.
	Servers func(name string) node.Node
	Cache   *buildcache.Cache // package cache shared by every build; nil leaves the tools on their own caches
	// Docker yields the Engine API client for the socket in the settings. New sets it; tests assign
	// a client that points at dockertest. Nothing in the systemd runtime calls it.
	Docker func() *docker.Client
	// DockerAt yields the Docker client of the server called name, through its agent (nil = not
	// known). server.New sets it; docker apps on another server fail without it.
	DockerAt func(name string) *docker.Client
	// DBs prepares the host networks that let containers reach systemd databases
	// (dockerDBContext); set by server.New, nil in tests that never start a container.
	DBs *dbengine.Manager
	// Upload copies a local backup to the S3 destination called target, under key
	// ("apps/<app>/<file>"), and applies the destination's retention to that folder. Download is
	// the way back. server.New sets both; nil means no destination support (deploy never imports
	// the s3 package).
	Upload   func(ctx context.Context, target, path, key string) error
	Download func(ctx context.Context, target, key, dst string) error
	// EnsureDNS creates or updates the A record of domain pointing at ip and returns the outcome
	// ("criado", "atualizado", "já estava correto"), or "" with nil error when no DNS integration
	// is configured. server.New injects it; nil falls back to Cloudflare settings.
	EnsureDNS func(ctx context.Context, domain, ip string) (string, error)
	// SetDNS reconciles the set of A records of domain (DNS load balancing, docs/adr/0011) to ips
	// with a low TTL (120 s). adopt lists public IPv4s known to belong to the panel or its servers
	// so unmarked legacy A records for those IPs can be adopted or removed; foreign reports any
	// unmarked third-party A records left untouched. Returns "", nil, nil when no DNS integration
	// is configured. server.New injects it; nil falls back to Cloudflare settings.
	SetDNS func(ctx context.Context, domain string, ips, adopt []string) (result string, foreign []string, err error)
	// ListDNS returns the IPv4 addresses currently published as A records for domain, or nil with
	// nil error when no DNS integration is configured.
	ListDNS func(ctx context.Context, domain string) ([]string, error)

	appMu  sync.Mutex // guards appSem
	appSem map[string]chan struct{}

	pendMu  sync.Mutex
	pending map[string]bool

	runMu sync.Mutex // guards runs: the deploys in progress, by app
	runs  map[string]*run

	gitProtocols string // GIT_ALLOW_PROTOCOL of the build environment; tests set it to reach a local repository

	repoMu  sync.Mutex // guards repoSem: one deploy at a time per monorepo
	repoSem map[string]chan struct{}

	volMu   sync.Mutex // guards the volume backup/restore running on each app
	volBusy map[string]string

	moveMu sync.Mutex      // guards moves
	moves  map[string]bool // apps being moved between servers: deleting them waits (see Remove)

	dk      dockerRuntime // container backend state: cached list, test timings
	jobOnce sync.Once     // scheduled tasks (jobs.go)
	jobSt   *jobState
	dkw     dockerWatchState // container watcher and janitor state (dockerwatch.go, dockerjanitor.go)

	probe      portProbe // what the post-deploy port check looks at (portcheck.go)
	watchTimes portWatch

	lb lbState // in-memory health state and test hooks for DNS load balancing (lb.go, lb_health.go)
}

// New returns a Deployer rooted at dataDir.
func New(st *store.Store, dataDir string, set func() settings.Settings, gh func() *githubapp.Client) *Deployer {
	return &Deployer{Store: st, Paths: Paths{Data: dataDir}, DataDir: dataDir, Settings: set, GitHub: gh, Cache: buildcache.New(dataDir),
		Docker:  docker.Factory(func() string { return set().DockerSocketPath() }, docker.WithDataDir(dataDir)),
		appSem:  map[string]chan struct{}{},
		pending: map[string]bool{}, runs: map[string]*run{}, volBusy: map[string]string{}, repoSem: map[string]chan struct{}{},
		probe: liveProbe{}, watchTimes: defaultWatch, Server: node.Local{}}
}

// serverFor is the server the app runs on.
func (d *Deployer) serverFor(a store.App) node.Node {
	if !a.Remote() {
		return d.Server
	}
	if d.Servers != nil {
		if n := d.Servers(a.Node); n != nil {
			return n
		}
	}
	return offline(a.Node)
}

func (d *Deployer) unitFile(app string, k int) string {
	return filepath.Join(d.Settings().UnitDir, systemd.ReplicaUnitName(app, k))
}

// NginxFromSettings builds an nginx.Manager from a snapshot of the panel settings.
func NginxFromSettings(s settings.Settings) *nginx.Manager {
	return &nginx.Manager{Dir: s.NginxDir, AcmeRoot: s.AcmeRoot, CertDir: s.CertDir, Email: s.AcmeEmail}
}

func (d *Deployer) nginx() *nginx.Manager { return NginxFromSettings(d.Settings()) }

// MarkPending asks for one more deploy once the current one finishes.
func (d *Deployer) MarkPending(name string) {
	d.pendMu.Lock()
	d.pending[name] = true
	d.pendMu.Unlock()
}

func (d *Deployer) takePending(name string) bool {
	d.pendMu.Lock()
	defer d.pendMu.Unlock()
	p := d.pending[name]
	delete(d.pending, name)
	return p
}

// LastLines returns the last n lines of s.
func LastLines(s string, n int) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n") + "\n"
}

// command builds an exec.Cmd, optionally dropping privileges to the app user.
// Every argument is passed separately; nothing is interpreted by a shell
// unless the caller explicitly asks for `sh -c`.
func (d *Deployer) command(ctx context.Context, dir string, env []string, name string, args ...string) *exec.Cmd {
	if d.Settings().AppUser != "" {
		// -m keeps the given environment. Without it runuser replaces HOME with the account's
		// home (/home/<user>, which does not exist for a --no-create-home system user), and
		// npm, pip, cargo... fail with EACCES creating their cache there.
		args = append([]string{"-u", d.Settings().AppUser, "-m", "--", name}, args...)
		name = "runuser"
	}
	c := exec.CommandContext(ctx, name, args...)
	c.Dir = dir
	c.Env = env
	ownGroup(c)
	c.WaitDelay = 5 * time.Second
	return c
}

func (d *Deployer) run(ctx context.Context, log io.Writer, dir string, env []string, name string, args ...string) error {
	fmt.Fprintf(log, "$ %s %s\n", name, strings.Join(args, " "))
	c := d.command(ctx, dir, env, name, args...)
	c.Stdout, c.Stderr = log, log
	if err := c.Run(); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	return nil
}

func (d *Deployer) capture(ctx context.Context, dir string, env []string, name string, args ...string) (string, error) {
	var out bytes.Buffer
	c := d.command(ctx, dir, env, name, args...)
	c.Stdout = &out
	err := c.Run()
	return strings.TrimSpace(out.String()), err
}

// envPairs parses the app's variables and resolves ${{database.VAR}} references.
func (d *Deployer) envPairs(a store.App) ([][2]string, error) {
	kv, err := validate.ParseEnv(a.Env)
	if err != nil {
		return nil, err
	}
	dbs := d.Store.ListDatabases()
	if err := d.exposeRefs(a); err != nil {
		return nil, err
	}
	target := dbengine.TargetForNode(a.Node, d.Store.ListNodes())
	var unknown []string
	for i := range kv {
		var u []string
		kv[i][1], u = dbengine.ResolveFor(kv[i][1], dbs, target)
		unknown = append(unknown, u...)
	}
	if len(unknown) > 0 && a.Remote() {
		// On another server an unresolved ${{db.VAR}} would reach the app as literal text (a
		// database of the panel's server listens on its loopback only, and one outside the private
		// network has no address there): say so instead of starting a misconfigured app.
		return nil, fmt.Errorf("as referências %s não alcançam o servidor %s: o banco precisa estar no mesmo servidor da aplicação ou num servidor da rede privada", strings.Join(unknown, ", "), a.Node)
	}
	return kv, nil
}

func (d *Deployer) buildEnv(a store.App, useCache bool) ([]string, error) {
	kv, err := d.envPairs(a)
	if err != nil {
		return nil, err
	}
	env := []string{
		"PATH=" + execPath(),
		"HOME=" + d.Paths.AppDir(a.Name),
		"LANG=C.UTF-8",
		"GIT_TERMINAL_PROMPT=0",
		"GIT_ALLOW_PROTOCOL=" + cmp.Or(d.gitProtocols, "https:ssh"),
		"GIT_SSH_COMMAND=ssh -o BatchMode=yes -o StrictHostKeyChecking=accept-new",
	}
	if a.Port > 0 {
		env = append(env, fmt.Sprintf("PORT=%d", a.Port))
	}
	env = append(env, "HOST="+d.listenHost(a))
	if useCache {
		env = append(env, d.cacheEnv(a)...)
	}
	for _, p := range kv {
		env = append(env, p[0]+"="+p[1])
	}
	return env, nil
}

// run is a deploy in progress: cancel stops it, done closes when its goroutine has finished.
type run struct {
	cancel context.CancelFunc
	done   chan struct{}
}

func (d *Deployer) beginRun(name string, cancel context.CancelFunc) *run {
	r := &run{cancel: cancel, done: make(chan struct{})}
	d.runMu.Lock()
	d.runs[name] = r
	d.runMu.Unlock()
	return r
}

func (d *Deployer) endRun(name string, r *run) {
	d.runMu.Lock()
	if d.runs[name] == r {
		delete(d.runs, name)
	}
	d.runMu.Unlock()
	close(r.done)
}

// cancelRun stops the deploy of name, if one is running, and waits for it to let go of the files
// (the build runs in its own process group, which is killed). It reports whether one was running.
func (d *Deployer) cancelRun(name string) bool {
	d.runMu.Lock()
	r := d.runs[name]
	d.runMu.Unlock()
	if r == nil {
		return false
	}
	r.cancel()
	select {
	case <-r.done:
	case <-time.After(20 * time.Second):
	}
	return true
}

// Start launches a deploy in the background; false if one is already running.
func (d *Deployer) Start(name, reason string) bool { return d.start(name, reason, startOpts{}) }

// StartClean is Start, but first throws away the downloaded code, the installed dependencies and the
// app's private caches, so everything is rebuilt from scratch. The shared package cache stays
// (Cache.Clear empties it); a push received meanwhile triggers a normal deploy.
func (d *Deployer) StartClean(name, reason string) bool {
	return d.start(name, reason, startOpts{clean: true})
}

// startOpts are the variations of a deploy run.
type startOpts struct {
	clean      bool // throw away the checkout and private caches first
	rollbackTo int  // release number to activate again instead of building (docker apps; 0 = a normal deploy)
	reason     string
	move       *moveOp // this deploy moves the app to another server (move.go)
}

// Busy reports whether any deploy is running: the shared cache must not be pruned meanwhile.
func (d *Deployer) Busy() bool {
	d.runMu.Lock()
	defer d.runMu.Unlock()
	return len(d.runs) > 0
}

func (d *Deployer) start(name, reason string, opts startOpts) bool {
	a, ok := d.Store.BeginDeploy(name)
	if !ok {
		return false
	}
	opts.reason = reason
	timeout := deployTimeout
	if _, isTemplate := templates.ForRepo(a.Repo); isTemplate {
		timeout = templateDeployTimeout // n8n alone is more than 2 GB of npm packages
	}
	// Registered before the goroutine starts, so Remove can always cancel a deploy it finds running.
	// The time limit only starts once the deploy gets to run (it may wait for its monorepo siblings).
	ctx, cancel := context.WithCancel(context.Background())
	run := d.beginRun(name, cancel)
	go func() {
		// A move always reports its outcome, even when the run ends before the deploy starts (the
		// log could not be opened, the app was deleted while waiting): a drain waits on it.
		var moveErr error = errMoveNotStarted
		if opts.move != nil && opts.move.done != nil {
			defer func() { opts.move.done(moveErr) }()
		}
		// A push that arrived during this deploy triggers one more run afterwards.
		defer func() {
			if d.takePending(name) {
				d.Start(name, "push recebido durante o deploy anterior")
			}
		}()
		defer d.endRun(name, run)
		defer cancel()
		lf, err := os.OpenFile(d.Paths.LogFile(name), os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o640)
		if err != nil {
			d.Store.FinishDeploy(name, false)
			return
		}
		defer lf.Close()
		fmt.Fprintf(lf, "== deploy de %s iniciado em %s (%s) ==\n", name, time.Now().Format(time.RFC3339), reason)
		d.Store.AddEvent("deploy", name, "Deploy iniciado ("+reason+")")
		if release, ok := d.waitSiblings(ctx, a, lf); ok {
			defer release()
		} else {
			fmt.Fprintln(lf, "\n== CANCELADO enquanto esperava na fila ==")
			return
		}
		// The app may have been edited, or deleted, while this deploy waited its turn.
		fresh, found := d.Store.Get(name)
		if !found {
			fmt.Fprintln(lf, "\n== CANCELADO: a aplicação foi excluída ==")
			return
		}
		a = fresh
		ctx, stop := context.WithTimeout(ctx, timeout)
		defer stop()
		var mv moveState
		moving := opts.move != nil
		if moving {
			var err error
			if mv, err = d.beginMove(ctx, a, opts.move.to, lf); err != nil {
				moveErr = err
				fmt.Fprintf(lf, "\n== FALHOU: %v ==\n", err)
				d.Store.FinishDeploy(name, false)
				return
			}
			opts.move.from = mv.old.Node
			a = mv.cur
		}
		if err := d.deploy(ctx, a, lf, opts); err != nil {
			moveErr = err
			if moving {
				d.abortMove(mv, lf)
			}
			if errors.Is(ctx.Err(), context.Canceled) { // the app is being deleted: nothing left to record
				fmt.Fprintln(lf, "\n== CANCELADO: a aplicação foi excluída ==")
				return
			}
			fmt.Fprintf(lf, "\n== FALHOU: %v ==\n", err)
			d.Store.FinishDeploy(name, false)
			d.Store.AddEventT(store.TopicDeployFail, "error", "deploy", name, "Deploy falhou")
			return
		}
		if moving {
			d.finishMove(mv, lf)
		}
		moveErr = nil
		fmt.Fprintf(lf, "\n== deploy concluído ==\n")
		d.Store.FinishDeploy(name, true)
		d.Store.AddEventT(store.TopicDeployOK, "info", "deploy", name, "Deploy concluído")
	}()
	return true
}

// waitSiblings makes the apps of one monorepo deploy one at a time: a push that touches several of
// them would otherwise run that many clones and installs of the same repository at once. Apps
// without a RootDir are not held up. It returns the function that lets the next one in, or false
// when the deploy was cancelled while waiting.
func (d *Deployer) waitSiblings(ctx context.Context, a store.App, log io.Writer) (release func(), ok bool) {
	if a.RootDir == "" {
		return func() {}, true
	}
	key := strings.ToLower(strings.TrimSuffix(strings.TrimSuffix(a.Repo, "/"), ".git")) // x.git and x are one repository
	d.repoMu.Lock()
	if d.repoSem == nil {
		d.repoSem = map[string]chan struct{}{}
	}
	sem := d.repoSem[key]
	if sem == nil {
		sem = make(chan struct{}, 1)
		d.repoSem[key] = sem
	}
	d.repoMu.Unlock()
	select {
	case sem <- struct{}{}:
	default:
		fmt.Fprintln(log, "aguardando outro deploy do mesmo repositório terminar (aplicações de um monorepo publicam uma de cada vez)…")
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			return nil, false
		}
	}
	return func() { <-sem }, true
}

func (d *Deployer) deploy(ctx context.Context, a store.App, log io.Writer, opts startOpts) error {
	a.Replicas = max(a.Replicas, 1)
	if opts.rollbackTo > 0 { // never touches the network, the checkout or the build
		return d.rollback(ctx, a, opts.rollbackTo, log)
	}
	if a.Remote() && a.IsDocker() {
		return d.deployRemoteDocker(ctx, a, log, opts)
	}
	if a.Remote() {
		return d.deployRemote(ctx, a, log, opts)
	}
	useCache := false
	// Containers get their caches from BuildKit mounts in the image build, not from the host.
	if d.Cache != nil && !a.IsDocker() {
		if err := d.Cache.Ensure(d.Settings().AppUser); err != nil {
			fmt.Fprintf(log, "AVISO: não consegui preparar o cache compartilhado (%v); as ferramentas usarão o cache do próprio app\n", err)
		} else {
			useCache = true
		}
	}
	env, err := d.buildEnv(a, useCache)
	if err != nil {
		return err
	}
	appDir, src := d.Paths.AppDir(a.Name), d.Paths.SrcDir(a.Name)
	gitEnv := githubapp.AuthEnv(ctx, d.GitHub(), a.Repo, env, log)
	if err := os.MkdirAll(appDir, 0o755); err != nil {
		return err
	}
	if a.IsDocker() {
		// Only the checkout is the apps' account's: see sealAppDir.
		if err := d.sealAppDir(a.Name); err != nil {
			return err
		}
	} else if d.Settings().AppUser != "" {
		if err := chownTo(ctx, d.Settings().AppUser, appDir); err != nil {
			return err
		}
	}

	if opts.clean {
		d.cleanApp(a.Name, log)
	}
	shippedRef, shipCommit, shipMsg := d.tryShipMoveImage(ctx, a, opts, log)
	tpl, fromTemplate := templates.ForRepo(a.Repo)
	needRepo := (!a.IsDocker() || a.Docker.NeedsRepo()) && shippedRef == ""
	switch {
	case !needRepo: // an image (or an inline file): nothing to clone
	case strings.HasPrefix(a.Repo, templates.RefPrefix) && !fromTemplate:
		return fmt.Errorf("o template %q não existe mais nesta versão do painel", strings.TrimPrefix(a.Repo, templates.RefPrefix))
	case fromTemplate && tpl.FilesBased():
		if err := d.writeTemplateFiles(ctx, tpl, src, log); err != nil {
			return err
		}
	default:
		if err := d.fetchGit(ctx, a, appDir, src, gitEnv, log); err != nil {
			return err
		}
	}
	if needRepo {
		if err := d.checkProjectDir(a); err != nil {
			return err
		}
	}
	if fromTemplate {
		if err := d.ensureRequires(ctx, tpl.Requires, log); err != nil {
			return err
		}
	}
	proj := d.ProjectDir(a)
	if a.RootDir != "" {
		fmt.Fprintf(log, "monorepo: a aplicação vive em %s\n", a.RootDir)
	}

	var err2 error
	if a, err2 = d.autoConfigure(ctx, a, src, log); err2 != nil {
		return err2
	}
	if needRepo {
		d.checkRepo(a, src, log)
	}
	if env, err = d.buildEnv(a, useCache); err != nil {
		return err
	}

	rc := &runCtx{app: a, env: env, src: src, proj: proj, useCache: useCache, log: log, clean: opts.clean, shippedImage: shippedRef}
	rc.mounts = func() (mountSetup, error) { return d.prepareMounts(ctx, rc.app) }
	rc.publish = func(ctx context.Context) error { return d.publishStep(ctx, rc.app, log, opts) }

	be := d.backendFor(a)
	if a.IsDocker() {
		commit, msg := shipCommit, shipMsg
		if needRepo {
			commit, _ = d.capture(ctx, src, env, "git", "rev-parse", "HEAD")
			msg, _ = d.capture(ctx, src, env, "git", "log", "-1", "--format=%s")
		}
		if rc.release, err = d.Store.BeginRelease(a.Name, opts.reason, commit, msg, snapshotOf(a)); err != nil {
			return fmt.Errorf("registrar a versão: %w", err)
		}
	}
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

// failRelease records a failed docker deploy on its release row (a release that was activated
// stays active) and passes the error through. It does nothing for systemd apps or on success.
func (d *Deployer) failRelease(rc *runCtx, art artifact, err error) error {
	if err == nil || !rc.app.IsDocker() || rc.release.ID == 0 {
		return err
	}
	if cur, ok := d.Store.GetRelease(rc.app.Name, rc.release.Seq); ok && cur.Status != store.ReleaseActive {
		_ = d.Store.FinishRelease(rc.release.ID, store.ReleaseFailed, art.Image, art.ImageID, err.Error())
	}
	return err
}

// publishApp is the nginx step of a deploy: the vhost (or its removal, without a domain) and then
// the port checks.
func (d *Deployer) publishApp(ctx context.Context, a store.App, log io.Writer) error {
	var err error
	if a.Domain == "" {
		if a.Replicas > 1 || a.RateLimit > 0 {
			fmt.Fprintln(log, "AVISO: sem domínio não há Nginx na frente: o balanceamento entre instâncias, o limite de requisições e a compressão só valem com um domínio.")
		}
		err = d.nginx().Remove(ctx, log, a.Name)
		d.removeRemoteEdge(ctx, log, a)
	} else {
		err = d.publishSite(ctx, log, a)
	}
	if err == nil {
		d.verifyPorts(ctx, a, log) // after the site is published: it only adds warnings, never fails the deploy
	}
	return err
}

// fetchGit clones the repository, or updates the checkout when it already points at it.
func (d *Deployer) fetchGit(ctx context.Context, a store.App, appDir, src string, gitEnv []string, log io.Writer) error {
	// Reuse the existing checkout only if it points at the same repository.
	if _, err := os.Stat(filepath.Join(src, ".git")); err == nil {
		if url, _ := d.capture(ctx, src, gitEnv, "git", "config", "--get", "remote.origin.url"); url != a.Repo {
			fmt.Fprintln(log, "repositório mudou; clonando novamente")
			if err := os.RemoveAll(src); err != nil {
				return err
			}
		}
	} else if err := os.RemoveAll(src); err != nil {
		return err
	}

	if _, err := os.Stat(src); os.IsNotExist(err) {
		if a.IsDocker() {
			// apps/<app> is the panel's for a container app: git gets an empty folder of its own.
			if err := d.makeCheckoutDir(src); err != nil {
				return err
			}
		}
		return d.run(ctx, log, appDir, gitEnv, "git", "clone", "--depth", "1", "--branch", a.Branch, "--", a.Repo, src)
	}
	if err := d.run(ctx, log, src, gitEnv, "git", "fetch", "--depth", "1", "origin", a.Branch); err != nil {
		return err
	}
	return d.run(ctx, log, src, gitEnv, "git", "reset", "--hard", "FETCH_HEAD")
}

// privateCaches are the folders the build tools used under the app's HOME before the shared cache
// existed (and still use when it cannot be written).
var privateCaches = []string{".npm", ".cache", ".cargo", "go", ".yarn", ".bun", ".composer", ".pnpm-store", filepath.Join(".local", "share", "pnpm")}

// cleanApp throws away the downloaded code (with node_modules, .venv, target/... inside it), the
// fingerprint of the installed dependencies and the app's private caches, in the background.
func (d *Deployer) cleanApp(name string, log io.Writer) {
	fmt.Fprintln(log, "limpando o código baixado, as dependências e o cache do app (build do zero)")
	dirs := []string{d.Paths.SrcDir(name)}
	for _, p := range privateCaches {
		dirs = append(dirs, filepath.Join(d.Paths.AppDir(name), p))
	}
	d.discard(name, dirs...)
	_ = os.Remove(d.depsFile(name))
}

// writeTemplateFiles lays the template's own files over the project folder. They are rewritten on
// every deploy; what the build installed next to them (node_modules, a downloaded binary) stays.
func (d *Deployer) writeTemplateFiles(_ context.Context, t templates.Template, src string, log io.Writer) error {
	fmt.Fprintf(log, "template %s: gravando %d arquivo(s)\n", t.Name, len(t.Files))
	// The project folder belongs to the apps' account, and the app that runs there (third-party
	// software) can plant a link under any of these names: a plain write followed by a chown would
	// overwrite the link's target and hand it to that account. Everything goes through an os.Root of
	// the app's folder (nothing leaves it), each file is created anew and the owner is set without
	// following links.
	if err := os.MkdirAll(filepath.Dir(src), 0o755); err != nil {
		return err
	}
	root, err := os.OpenRoot(filepath.Dir(src))
	if err != nil {
		return err
	}
	defer root.Close()
	uid, gid, chown, err := d.appIDs()
	if err != nil {
		return err
	}
	own := func(rel string) error {
		if !chown {
			return nil
		}
		return root.Lchown(rel, uid, gid)
	}
	base := filepath.Base(src)
	if err := root.MkdirAll(base, 0o755); err != nil {
		return fmt.Errorf("pasta do template: %w", err)
	}
	if err := own(base); err != nil {
		return err
	}
	for name, content := range t.Files {
		if !filepath.IsLocal(filepath.FromSlash(name)) {
			return fmt.Errorf("arquivo de template inválido: %q", name)
		}
		rel := filepath.Join(base, filepath.FromSlash(name))
		if err := root.MkdirAll(filepath.Dir(rel), 0o755); err != nil {
			return fmt.Errorf("arquivo de template %s: %w", name, err)
		}
		if err := root.Remove(rel); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("arquivo de template %s: %w", name, err)
		}
		f, err := root.OpenFile(rel, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if err != nil {
			return fmt.Errorf("arquivo de template %s: %w", name, err)
		}
		_, werr := io.WriteString(f, content)
		if cerr := f.Close(); werr == nil {
			werr = cerr
		}
		if werr != nil {
			return fmt.Errorf("arquivo de template %s: %w", name, werr)
		}
		if err := own(rel); err != nil {
			return err
		}
	}
	return nil
}

// ensureRequires checks that the programs a template needs exist, installing Node.js with nvm
// when that is what is missing (the same help detected projects get).
func (d *Deployer) ensureRequires(ctx context.Context, requires []string, log io.Writer) error {
	missing := func() (m []string) {
		for _, r := range requires {
			if _, err := exec.LookPath(r); err != nil {
				m = append(m, r)
			}
		}
		return m
	}
	m := missing()
	if len(m) > 0 && d.Node != nil && needsNode(m) {
		fmt.Fprintln(log, "Node.js ausente no servidor: instalando com o nvm…")
		if err := d.Node.Ensure(ctx, log); err != nil {
			fmt.Fprintf(log, "AVISO: %v\n", err)
		}
		m = missing()
	}
	if len(m) > 0 {
		return fmt.Errorf("faltam programas no servidor: %s", strings.Join(m, ", "))
	}
	return nil
}

// writeInstance writes the environment file and the unit of instance k. Every instance mounts the
// same storage: the volume is shared, not one copy per instance.
func (d *Deployer) writeInstance(a store.App, k int, m mountSetup) error {
	srv := d.serverFor(a)
	if err := srv.WriteFile(d.Paths.EnvFileN(a.Name, k), []byte(d.envFileContent(a, a.Port+k, m)), 0o600); err != nil {
		return err
	}
	unit := systemd.Unit{App: a.Name, WorkDir: d.ProjectDir(a), EnvFile: d.Paths.EnvFileN(a.Name, k), StartCmd: a.StartCmd, User: d.Settings().AppUser,
		MemoryMB: a.MemoryMB, CPUPercent: a.CPUPercent, NoFile: 65536,
		BindPaths: m.Bind, BindReadOnlyPaths: m.ReadOnly}
	if k > 0 {
		unit.Desc = fmt.Sprintf("BR Panel app %s (instância %d)", a.Name, k)
	}
	return srv.WriteFile(d.unitFile(a.Name, k), []byte(unit.Render()), 0o644)
}

// siteFor is the nginx vhost of an app of this server with its current instances.
func siteFor(a store.App) nginx.Site { return siteAt(a, "127.0.0.1") }

// siteAt is the vhost of an app whose instances listen on host (an app on another server: its
// address in the private network).
func siteAt(a store.App, host string) nginx.Site {
	site := nginx.Site{Key: a.Name, Domain: a.Domain, Upstream: net.JoinHostPort(host, strconv.Itoa(a.InstancePort(0))), RateLimit: a.RateLimit, Gzip: true}
	for k := 0; k < max(a.Replicas, 1); k++ {
		site.Upstreams = append(site.Upstreams, net.JoinHostPort(host, strconv.Itoa(a.InstancePort(k))))
	}
	applyWeb(&site, a.Web)
	return site
}

// drainDelay is how long a removed instance keeps running after nginx stopped sending it new
// requests, so the requests already in flight can finish.
const drainDelay = 5 * time.Second

// instanceReadyTimeout is how long a rolling restart waits for an instance to accept connections.
const instanceReadyTimeout = 30 * time.Second

// restartInstances restarts the instances one at a time and, with more than one, waits for each to
// accept connections before touching the next. Nginx therefore always has a live instance, and
// the site stays up through a deploy. An instance that never listens (a worker without a port)
// only produces a warning.
func (d *Deployer) restartInstances(ctx context.Context, a store.App, log io.Writer) error {
	srv := d.serverFor(a)
	units := systemd.ReplicaUnits(a.Name, a.Replicas)
	for k, u := range units {
		if err := srv.Systemctl(ctx, log, "restart", u); err != nil {
			return fmt.Errorf("systemctl restart: %w", err)
		}
		if len(units) > 1 && !srv.Listening(ctx, d.instanceHost(a), a.InstancePort(k), instanceReadyTimeout) {
			fmt.Fprintf(log, "AVISO: a instância %d não respondeu na porta %d em %s; seguindo para a próxima.\n", k, a.InstancePort(k), instanceReadyTimeout)
		}
	}
	return nil
}

// removeSurplusInstances stops and deletes the units and env files of instances beyond a.Replicas
// (left over after lowering the count).
func (d *Deployer) removeSurplusInstances(ctx context.Context, log io.Writer, a store.App) {
	srv := d.serverFor(a)
	for k := max(a.Replicas, 1); k < validate.MaxReplicas; k++ {
		unitPath := d.unitFile(a.Name, k)
		if !srv.Exists(unitPath) {
			continue
		}
		fmt.Fprintf(log, "removendo a instância %d (o número de instâncias diminuiu)\n", k)
		_ = srv.Systemctl(ctx, log, "disable", "--now", systemd.ReplicaUnitName(a.Name, k))
		_ = srv.Remove(unitPath)
		_ = srv.Remove(d.Paths.EnvFileN(a.Name, k))
	}
}

// ensureDNS points the domain at this server through EnsureDNS (or Cloudflare), before certbot
// runs (the HTTP-01 challenge needs the record). Failures only warn: DNS may be managed elsewhere.
func (d *Deployer) ensureDNS(ctx context.Context, log io.Writer, domain string) {
	if validate.IsAutoDomain(domain) {
		return // sslip.io answers for itself; it is not a zone of the account
	}
	if d.EnsureDNS != nil {
		ip, err := d.panelPublicIP()
		if err != nil {
			fmt.Fprintf(log, "AVISO: %v (%v). Aponte %s para este servidor manualmente.\n", errNoPanelIP, err, domain)
			return
		}
		res, err := d.EnsureDNS(ctx, domain, ip)
		if err != nil {
			fmt.Fprintf(log, "AVISO: não foi possível ajustar o DNS (%v). Aponte %s para %s manualmente.\n", err, domain, ip)
			return
		}
		if res != "" {
			fmt.Fprintf(log, "DNS: %s -> %s (%s)\n", domain, ip, res)
		}
		return
	}
	cf := cloudflare.New(d.Settings().CloudflareEmail, d.Settings().CloudflareToken)
	if cf == nil {
		return
	}
	ip, res, err := cf.EnsureServerA(ctx, domain)
	if err == nil {
		fmt.Fprintf(log, "DNS na Cloudflare: %s -> %s (%s)\n", domain, ip, res)
		return
	}
	fmt.Fprintf(log, "AVISO: não foi possível ajustar o DNS na Cloudflare (%v). Aponte %s para este servidor manualmente.\n", err, domain)
}

// PointDNS points domain at this panel server through the saved DNS integration (Cloudflare),
// as a deploy does for an app's domain; without an integration it does nothing.
func (d *Deployer) PointDNS(ctx context.Context, log io.Writer, domain string) {
	d.ensureDNS(ctx, log, domain)
}

// envFileContent renders the environment of one instance; port is that instance's own PORT.
func (d *Deployer) envFileContent(a store.App, port int, m mountSetup) string {
	var b strings.Builder
	if port > 0 {
		b.WriteString(systemd.EnvFileLine("PORT", fmt.Sprint(port)))
	}
	b.WriteString(systemd.EnvFileLine("HOST", d.listenHost(a)))
	// systemd would use the account's /home/<user>, which does not exist for a system user, and
	// corepack/npm/pip fail with EACCES creating their cache there (same reason as buildEnv).
	b.WriteString(systemd.EnvFileLine("HOME", d.Paths.AppDir(a.Name)))
	kv, _ := d.envPairs(a) // validated on save
	for _, p := range kv {
		b.WriteString(systemd.EnvFileLine(p[0], p[1]))
	}
	// After the app's own variables: a VOLUME_ name the admin typed by hand must not hide the
	// real path.
	for _, p := range m.Env {
		b.WriteString(systemd.EnvFileLine(p[0], p[1]))
	}
	return b.String()
}

// chownTo hands path to the app user. It runs as the panel (root) on purpose: Deployer.run
// drops privileges to the app user, and an unprivileged chown always fails with "Operation
// not permitted". The command's own message is kept in the error.
func chownTo(ctx context.Context, user, path string) error {
	out, err := exec.CommandContext(ctx, "chown", user+":", path).CombinedOutput()
	if err != nil {
		return fmt.Errorf("chown %s para %s: %w: %s", path, user, err, strings.TrimSpace(string(out)))
	}
	return nil
}

func writeFile(path, content string, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(content), mode)
}

// Remove stops the service and deletes the app, its files, unit and vhost. The volumes and the
// stored files go too; the screen asks for confirmation before calling this.
func (d *Deployer) Remove(name string) error {
	// A move between servers is not cancelled: undoing it (abortMove) can take minutes on a slow
	// server and would put the old instances and the vhost back after the app is gone.
	if d.Moving(name) {
		return errors.New("a aplicação está mudando de servidor; espere a mudança terminar e exclua de novo")
	}
	lbDomain, inLB := d.Store.LBGroupOfApp(name)
	if inLB {
		if g, ok := d.Store.GetLBGroup(lbDomain); ok && g.Leader == name && len(g.Members) > 1 {
			return fmt.Errorf("a aplicação %s é líder do balanceamento de %s; promova outro clone ou remova os demais membros do balanceamento antes de excluir", name, lbDomain)
		}
	}
	// Deleting never waits for a deploy: drop the queued re-run, stop the one in progress (and its
	// build processes) and only then take the files away from under it.
	d.takePending(name)
	d.cancelRun(name)
	a, _ := d.Store.Get(name)
	a.Name = name
	unlock, err := d.lockApp(context.Background(), name)
	if err != nil {
		return err
	}
	err = d.backendFor(a).remove(context.Background(), a, io.Discard)
	unlock()
	if err != nil {
		return err
	}
	for _, p := range []string{d.Paths.LogFile(name), d.Paths.VolumeLogFile(name)} {
		if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	_ = d.nginx().Remove(context.Background(), io.Discard, name)
	if a.Remote() {
		d.removeRemoteEdge(context.Background(), io.Discard, a)
		// The checkout lives on the app's server; the units are already gone, so a failure here
		// only leaves files behind (said in the activity feed).
		if err := d.serverFor(a).RemoveAll(d.Paths.AppDir(name)); err != nil {
			d.Store.AddEvent("app", name, fmt.Sprintf("Não consegui apagar a pasta da aplicação no servidor %s: %v", a.Node, err))
		}
	}
	d.discard(name, d.Paths.AppDir(name), d.Paths.VolumesDir(name), d.Paths.FilesDir(name), d.Paths.VolumeBackupDir(name))
	if err := d.Store.Delete(name); err != nil {
		return err
	}
	if inLB {
		d.dropLBState(name)
		cctx, cancel := detached(30 * time.Second)
		defer cancel()
		_ = d.syncLBDNS(cctx, io.Discard, lbDomain)
	}
	return nil
}

// discard takes directories out of the way at once and deletes them in the background: a renaming
// is instant, while erasing something like n8n's 2.5 GB of node_modules takes a minute. The name is
// free again immediately. Anything left over is swept when the panel starts (it empties tmp).
func (d *Deployer) discard(name string, dirs ...string) {
	trash := filepath.Join(d.DataDir, "tmp", fmt.Sprintf("trash-%s-%d", name, time.Now().UnixNano()))
	moved := false
	for i, dir := range dirs {
		if _, err := os.Stat(dir); err != nil {
			continue
		}
		if err := os.MkdirAll(trash, 0o700); err == nil && os.Rename(dir, filepath.Join(trash, strconv.Itoa(i))) == nil {
			moved = true
			continue
		}
		_ = os.RemoveAll(dir) // could not rename (other filesystem?): erase it here, as before
	}
	if moved {
		go func() { _ = os.RemoveAll(trash) }()
	}
}

// TailFile returns up to max trailing bytes of a file ("" if missing).
func TailFile(path string, max int64) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	if st, err := f.Stat(); err == nil && st.Size() > max {
		_, _ = f.Seek(-max, io.SeekEnd)
	}
	b, _ := io.ReadAll(f)
	return string(b)
}

// execPath is the PATH given to builds and git: the standard directories plus whatever the panel
// itself was started with, so that "program found by the readiness check" means "program runnable".
func execPath() string {
	seen := map[string]bool{}
	var parts []string
	for _, p := range append(strings.Split("/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin", ":"), filepath.SplitList(os.Getenv("PATH"))...) {
		if p != "" && filepath.IsAbs(p) && !seen[p] {
			seen[p] = true
			parts = append(parts, p)
		}
	}
	return strings.Join(parts, ":")
}
