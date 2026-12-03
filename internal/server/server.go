// Package server is the panel's HTTP layer: first-run setup, authentication, app management,
// monitoring endpoints and the GitHub webhook.
package server

import (
	"context"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/viniciusdev772/br_panel/internal/auth"
	"github.com/viniciusdev772/br_panel/internal/autoscale"
	"github.com/viniciusdev772/br_panel/internal/buildcache"
	"github.com/viniciusdev772/br_panel/internal/cli"
	"github.com/viniciusdev772/br_panel/internal/cloudflare"
	"github.com/viniciusdev772/br_panel/internal/cluster"
	"github.com/viniciusdev772/br_panel/internal/dbengine"
	"github.com/viniciusdev772/br_panel/internal/deploy"
	"github.com/viniciusdev772/br_panel/internal/detect"
	"github.com/viniciusdev772/br_panel/internal/githubapp"
	"github.com/viniciusdev772/br_panel/internal/monitor"
	"github.com/viniciusdev772/br_panel/internal/node"
	"github.com/viniciusdev772/br_panel/internal/nodeenv"
	"github.com/viniciusdev772/br_panel/internal/secretbox"
	"github.com/viniciusdev772/br_panel/internal/settings"
	"github.com/viniciusdev772/br_panel/internal/store"
	"github.com/viniciusdev772/br_panel/internal/sysinfo"
	"github.com/viniciusdev772/br_panel/internal/systemd"
	"github.com/viniciusdev772/br_panel/internal/templates"
	"github.com/viniciusdev772/br_panel/internal/volume"
	"github.com/viniciusdev772/br_panel/web"
)

// Config holds the only bootstrap options, given as flags: where to listen and
// where to keep data. Everything else lives in the SQLite database (see settings.Settings).
type Config struct {
	Addr    string
	DataDir string
}

// Server wires the HTTP handlers to the store, the deployer and the live settings.
type Server struct {
	cfg    Config
	dep    *deploy.Deployer
	dbm    *dbengine.Manager
	dk     dockerOps // Docker page: install job and host actions
	node   *nodeenv.Installer
	store  *store.Store
	auth   *auth.Auth
	tmpl   map[string]*template.Template
	assets assets // embedded static files, hashed and pre-compressed at start
	app    *appUI // the new interface under /app (docs/adr/0009)

	setMu sync.RWMutex
	set   settings.Settings
	gh    *githubapp.Client // nil unless a GitHub App is configured

	ghMu       sync.Mutex // guards the pending GitHub App creation state
	ghState    string     // single-use "state" of the manifest flow in progress
	ghStateExp time.Time
	ghAPI      string // GitHub API base; empty outside tests

	pubMu      sync.Mutex // guards the panel publication status shown on /github
	pubRunning bool
	pubErr     string // why the last publication ended without a certificate

	configured atomic.Bool
	setupToken string // one-time token required by /setup, empty once configured
	dummyHash  string // verified against when the user does not exist (timing parity)

	hookFails *auth.Auth // lockout counter of the deploy URLs, apart from the login one
	notifyQ   chan store.Event
	live      liveHub // one overview loop shared by the new interface's event streams

	hubMu    sync.Mutex             // guards hub and hubOn
	hub      *cluster.Hub           // the other servers; nil until the first invitation (docs/adr/0010)
	hubOn    bool                   // the agents' listener is open
	remote   remoteCache            // last state of the apps on other servers (overview)
	runCtx   context.Context        // lives as long as Run: background work started by a request uses it
	detectIP func() (string, error) // the interface IPv4 when public; tests replace it

	// vários servidores: this machine's side of the private WireGuard network (node.Local; nil in
	// tests, which never touch the host's network) and the lock of its configuration.
	wgSelf node.Node
	wgMu   sync.Mutex
	drain  drainState // servers being emptied (move.go)
}

// New builds a Server on top of an open store, loading the saved settings.
func New(cfg Config, st *store.Store) (*Server, error) {
	set, err := st.LoadSettings()
	if err != nil {
		return nil, err
	}
	// The key seals registry passwords and the environment saved with releases. It is opened here,
	// not in cmd/brpanel, so that every Server (tests included) has one.
	box, err := secretbox.Open(cfg.DataDir)
	if err != nil {
		return nil, fmt.Errorf("chave de criptografia: %w", err)
	}
	st.UseKey(box)
	s := &Server{cfg: cfg, store: st, auth: auth.New(), hookFails: auth.New(), notifyQ: make(chan store.Event, notifyQueue), detectIP: cloudflare.ServerIP}
	s.auth.Persist(st) // sessions survive a restart (every panel update restarts it)
	s.dep = deploy.New(st, cfg.DataDir, s.settings, s.githubApp)
	s.dep.Servers, s.wgSelf = s.serverNode, node.Local{} // vários servidores (docs/adr/0010)
	s.dep.DockerAt = s.remoteDocker(cfg.DataDir)         // Docker de outro servidor, pelo agente
	s.node = nodeenv.New(filepath.Join(cfg.DataDir, "nvm"), func() string { return s.settings().AppUser }, func() string { return s.settings().NodeVersion })
	s.dep.Node = s.node
	s.dbm = dbengine.New(st, cfg.DataDir, s.settings)
	s.dbm.Docker = s.dep.Docker
	s.dbm.Servers = s.serverNode // bancos em outro servidor (docs/adr/0010)
	s.dbm.SaveHostSubnet = s.saveHostSubnet
	s.dep.DBs = s.dbm
	s.initDockerOps()
	s.dep.Upload, s.dep.Download = s.uploadBackup, s.downloadBackup // S3 destinations of the backups
	s.dbm.Upload, s.dbm.Download = s.uploadBackup, s.downloadBackup
	s.dummyHash, _ = settings.HashPassword(auth.RandomToken(16))
	if err := s.applySettings(set); err != nil {
		return nil, err
	}
	if err := s.loadTemplates(); err != nil {
		return nil, err
	}
	_ = os.RemoveAll(filepath.Join(cfg.DataDir, "tmp"))       // leftovers of interrupted detections
	_ = os.MkdirAll(filepath.Join(cfg.DataDir, "tmp"), 0o711) // traversable by the app user, see cmd/brpanel
	return s, nil
}

// Run starts the background workers and serves HTTP until ctx is cancelled.
func (s *Server) Run(ctx context.Context) error {
	go monitor.Run(ctx, s.store, s.dep.Docker, s.remoteNodeOf)
	go autoscale.Run(ctx, s.store, s.dep)
	go s.dbm.RunScheduler(ctx)
	go s.dep.RunVolumeScheduler(ctx)
	go s.dep.Reconcile(ctx)
	go s.dep.RunJobScheduler(ctx)
	go s.dep.RunDockerJanitor(ctx)
	go s.dep.RunDockerWatcher(ctx)
	s.runCtx = ctx
	go s.serveCLI(ctx)
	s.resumeHub(ctx)
	s.startNotifier(ctx)
	if s.configured.Load() {
		if s.settings().PanelDomain != "" {
			go s.publishPanel()
		}
	} else {
		s.announceSetup()
	}

	hs := &http.Server{
		Addr:              s.cfg.Addr,
		Handler:           s.routes(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}
	errc := make(chan error, 1)
	go func() {
		log.Printf("BR Panel em http://%s (dados em %s)", s.cfg.Addr, s.cfg.DataDir)
		errc <- hs.ListenAndServe()
	}()
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := hs.Shutdown(shutdown); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// settings returns a snapshot of the current settings.
func (s *Server) settings() settings.Settings {
	s.setMu.RLock()
	defer s.setMu.RUnlock()
	return s.set
}

// saveHostSubnet persists the supernet of the host-database networks through the settings
// snapshot (so the next edit of /settings does not erase it).
func (s *Server) saveHostSubnet(cidr string) error {
	set := s.settings()
	set.DockerHostSubnet = cidr
	return s.applySettings(set)
}

func (s *Server) githubApp() *githubapp.Client {
	s.setMu.RLock()
	defer s.setMu.RUnlock()
	return s.gh
}

// applySettings persists set and makes it the live configuration.
func (s *Server) applySettings(set settings.Settings) error {
	var gh *githubapp.Client
	if set.GitHubAppID != "" && set.GitHubKey != "" {
		var err error
		if gh, err = githubapp.Parse(set.GitHubAppID, []byte(set.GitHubKey)); err != nil {
			return err
		}
	}
	if err := s.store.SaveSettings(set); err != nil {
		return err
	}
	s.setMu.Lock()
	s.set, s.gh = set, gh
	s.setMu.Unlock()
	s.configured.Store(set.AdminHash != "")
	return nil
}

func (s *Server) loadTemplates() error {
	s.tmpl = map[string]*template.Template{}
	static, err := fs.Sub(web.FS, "static")
	if err == nil {
		s.assets, err = loadAssets(static)
	}
	if err != nil {
		return err
	}
	appFS, err := fs.Sub(web.App, "app")
	if err == nil {
		s.app, err = loadAppUI(appFS)
	}
	if err != nil {
		return fmt.Errorf("interface nova: %w", err)
	}
	funcs := template.FuncMap{
		"asset": s.assets.url, // versioned address of a static file (cached for a year, see static.go)
		"dict": func(kv ...any) map[string]any {
			m := map[string]any{}
			for i := 0; i+1 < len(kv); i += 2 {
				m[kv[i].(string)] = kv[i+1]
			}
			return m
		},
		"bytes":          humanBytes,
		"iso":            func(t time.Time) string { return t.UTC().Format(time.RFC3339) },
		"join":           strings.Join,
		"split":          strings.Split,
		"hasCap":         func(list []string, c string) bool { return slices.Contains(list, c) },
		"publishLines":   publishLines,
		"tplVersionHint": tplVersionHint,
		"tplHasVersion":  tplHasVersion,
		"tplCategories":  templates.Categories,
		"autoBase":       s.autoBase,
		"publicIP":       s.publicIP,
	}
	for _, page := range []string{"login", "apps", "app_form", "app", "github", "github_create", "github_done", "settings", "database", "database_new", "cli", "templates", "template", "ai", "docker", "integrations"} {
		t, err := template.New("").Funcs(funcs).ParseFS(web.FS, "templates/layout.html", "templates/"+page+".html")
		if err != nil {
			return err
		}
		s.tmpl[page] = t
	}
	return nil
}

func (s *Server) routes() http.Handler {
	mux := http.NewServeMux()
	mux.Handle("GET /static/", s.assets.handler())
	mux.HandleFunc("GET /login", s.handleLoginForm)
	mux.HandleFunc("POST /login", s.handleLogin)
	mux.HandleFunc("POST /logout", s.protected(s.handleLogout))
	mux.HandleFunc("GET /setup", s.handleSetupForm)
	mux.HandleFunc("POST /setup", s.handleSetup)
	mux.HandleFunc("GET /settings", s.protected(s.handleSettingsForm))
	mux.HandleFunc("POST /settings", s.protected(s.handleSettings))
	mux.HandleFunc("GET /docker", s.protected(s.handleDocker))
	mux.HandleFunc("GET /api/docker", s.protected(s.handleAPIDocker))
	mux.HandleFunc("POST /docker/install", s.protected(s.handleDockerInstall))
	mux.HandleFunc("GET /docker/install/log", s.protected(s.handleDockerInstallLog))
	mux.HandleFunc("POST /docker/settings", s.protected(s.handleDockerSettings))
	mux.HandleFunc("POST /docker/daemon", s.protected(s.handleDockerDaemon))
	mux.HandleFunc("POST /docker/registries", s.protected(s.handleDockerRegistryAdd))
	mux.HandleFunc("POST /docker/registries/{id}/delete", s.protected(s.handleDockerRegistryDelete))
	mux.HandleFunc("GET /api/docker/containers", s.protected(s.handleAPIContainers))
	mux.HandleFunc("GET /api/docker/images", s.protected(s.handleAPIImages))
	mux.HandleFunc("GET /api/docker/volumes", s.protected(s.handleAPIVolumes))
	mux.HandleFunc("GET /api/docker/networks", s.protected(s.handleAPINetworks))
	mux.HandleFunc("GET /api/docker/df", s.protected(s.handleAPIDockerDF))
	mux.HandleFunc("GET /api/docker/exposure", s.protected(s.handleAPIDockerExposure))
	mux.HandleFunc("POST /docker/prune", s.protected(s.handleDockerPrune))
	mux.HandleFunc("POST /docker/{kind}/{id}/{action}", s.protected(s.handleDockerObject))
	mux.HandleFunc("GET /ai", s.protected(s.handleAIPage))
	mux.HandleFunc("POST /ai/chat", s.protected(s.handleAIChat))
	mux.HandleFunc("GET /api/cache", s.protected(s.handleAPICache))
	mux.HandleFunc("POST /cache/prune", s.protected(s.handleCachePrune))
	mux.HandleFunc("POST /cache/clear", s.protected(s.handleCacheClear))
	mux.HandleFunc("POST /webhooks/github", s.handleGitHubWebhook)
	mux.HandleFunc("POST /hooks/deploy/{token}", s.handleDeployHook) // the secret in the path is the credential
	mux.HandleFunc("POST /hooks/deploy", s.handleDeployHook)         // same, with Authorization: Bearer
	mux.HandleFunc("GET /integrations", s.protected(s.handleIntegrations))
	mux.HandleFunc("GET /api/notify", s.protected(s.handleAPINotify))
	mux.HandleFunc("POST /notify", s.protected(s.handleNotifyAdd))
	mux.HandleFunc("POST /notify/{id}/{action}", s.protected(s.handleNotifyAction))
	mux.HandleFunc("GET /api/backup-targets", s.protected(s.handleAPIBackupTargets))
	mux.HandleFunc("GET /api/backup-targets/files", s.protected(s.handleAPIRemoteBackups))
	mux.HandleFunc("POST /backup-targets", s.protected(s.handleTargetAdd))
	mux.HandleFunc("POST /backup-targets/{id}/{action}", s.protected(s.handleTargetAction))
	mux.HandleFunc("POST /apps/{name}/backup-target", s.protected(s.handleAppBackupTarget))
	mux.HandleFunc("POST /apps/{name}/backup-fetch", s.protected(s.handleAppBackupFetch))
	mux.HandleFunc("POST /databases/{name}/backup-target", s.protected(s.handleDBBackupTarget))
	mux.HandleFunc("POST /databases/{name}/backup-fetch", s.protected(s.handleDBBackupFetch))
	mux.HandleFunc("POST /apps/{name}/hook", s.protected(s.handleHookManage))
	mux.HandleFunc("GET /api/apps/{name}/jobs", s.protected(s.handleAPIJobs))
	mux.HandleFunc("POST /apps/{name}/jobs", s.protected(s.handleJobAdd))
	mux.HandleFunc("POST /apps/{name}/jobs/{id}/{action}", s.protected(s.handleJobAction))
	mux.HandleFunc("GET /apps/{name}/jobs/{id}/runs", s.protected(s.handleJobRuns))
	mux.HandleFunc("GET /github", s.protected(s.handleGitHub))
	mux.HandleFunc("POST /github/domain", s.protected(s.handleGitHubDomain))
	mux.HandleFunc("POST /github/publish", s.protected(s.handleGitHubPublish))
	mux.HandleFunc("GET /github/app/new", s.protected(s.handleGitHubAppNew))
	mux.HandleFunc("GET /github/app/callback", s.handleGitHubCallback) // reached from github.com: validated by its single-use state
	mux.HandleFunc("GET /{$}", s.protected(s.handleApps))
	mux.HandleFunc("GET /apps/new", s.protected(s.handleNewForm))
	mux.HandleFunc("POST /apps", s.protected(s.handleCreate))
	mux.HandleFunc("GET /apps/{name}", s.protected(s.handleApp))
	mux.HandleFunc("GET /apps/{name}/edit", s.protected(s.handleEditForm))
	mux.HandleFunc("POST /apps/{name}/edit", s.protected(s.handleEdit))
	mux.HandleFunc("GET /apps/{name}/log", s.protected(s.handleLog))
	mux.HandleFunc("GET /apps/{name}/logs", s.protected(s.handleLogs))
	mux.HandleFunc("GET /apps/{name}/metrics", s.protected(s.handleMetrics))
	mux.HandleFunc("GET /apps/{name}/volume-backups/{file}", s.protected(s.handleVolumeDownload))
	mux.HandleFunc("POST /apps/{name}/site/{action}", s.protected(s.handleSite))
	mux.HandleFunc("GET /api/overview", s.protected(s.handleOverview))
	mux.HandleFunc("GET /api/apps", s.protected(s.handleAPIApps))
	mux.HandleFunc("GET /api/apps/{name}", s.protected(s.handleAPIApp))
	mux.HandleFunc("GET /api/databases", s.protected(s.handleAPIDatabases))
	mux.HandleFunc("GET /api/tokens", s.protected(s.handleAPITokens))
	mux.HandleFunc("GET /api/templates", s.protected(s.handleAPITemplates))
	mux.HandleFunc("GET /templates", s.protected(s.handleTemplates))
	mux.HandleFunc("GET /templates/{id}", s.protected(s.handleTemplateForm))
	mux.HandleFunc("POST /templates/{id}", s.protected(s.handleTemplateInstall))
	mux.HandleFunc("POST /cli/tokens", s.protected(s.handleTokenCreate))
	mux.HandleFunc("POST /cli/tokens/{id}/revoke", s.protected(s.handleTokenRevoke))
	mux.HandleFunc("GET /cli", s.protected(s.handleCLIPage))
	mux.HandleFunc("GET /cli/guide.txt", s.protected(s.handleCLIGuide))
	mux.HandleFunc("GET /api/github/repos", s.protected(s.handleGitHubRepos))
	mux.HandleFunc("POST /tools/node/install", s.protected(s.handleNodeInstall))
	mux.HandleFunc("GET /tools/node/status", s.protected(s.handleNodeStatus))
	mux.HandleFunc("POST /apps/detect", s.protected(s.handleDetect))
	mux.HandleFunc("POST /apps/{name}/env", s.protected(s.handleEnvSave))
	mux.HandleFunc("GET /api/apps/{name}/releases", s.protected(s.handleAPIReleases))
	mux.HandleFunc("POST /apps/{name}/rollback", s.protected(s.handleRollback))
	mux.HandleFunc("POST /apps/{name}/release-delete", s.protected(s.handleReleaseDelete))
	mux.HandleFunc("POST /apps/{name}/exec", s.protected(s.handleExec))
	mux.HandleFunc("GET /databases/new", s.protected(s.handleDBNew))
	mux.HandleFunc("POST /databases", s.protected(s.handleDBCreate))
	mux.HandleFunc("POST /databases/install", s.protected(s.handleDBInstall))
	mux.HandleFunc("GET /databases/install/status", s.protected(s.handleInstallStatus))
	mux.HandleFunc("GET /databases/{name}", s.protected(s.handleDBPage))
	mux.HandleFunc("GET /databases/{name}/log", s.protected(s.handleDBLog))
	mux.HandleFunc("GET /databases/{name}/metrics", s.protected(s.handleDBMetrics))
	mux.HandleFunc("GET /databases/{name}/data", s.protected(s.handleDBData))
	mux.HandleFunc("GET /databases/{name}/backups/{file}", s.protected(s.handleDBBackupDownload))
	mux.HandleFunc("POST /databases/{name}/{action}", s.protected(s.handleDBAction))
	mux.HandleFunc("POST /apps/{name}/{action}", s.protected(s.handleAction))
	// interface nova: assistente "Novo projeto" (só leitura; cria pela mesma POST /apps)
	mux.HandleFunc("GET /api/v1/new-project", s.protected(s.handleNewProjectInfo))
	// interface nova: página do projeto (só leitura; os valores das variáveis só em /secrets)
	mux.HandleFunc("GET /api/v1/apps/{name}", s.protected(s.handleAPIAppDetail))
	mux.HandleFunc("GET /api/v1/apps/{name}/secrets", s.protected(s.handleAPIAppSecrets))
	mux.Handle("GET /app/", s.app.handler()) // public static files: every screen asks /api/v1/session first
	mux.HandleFunc("GET /api/v1/session", s.handleSession)
	mux.HandleFunc("GET /api/v1/events", s.protected(s.handleEvents))
	mux.HandleFunc("GET /api/v1/servers", s.protected(s.handleAPIServers))
	// Modelos prontos (new interface): the catalog with everything the install screen asks.
	mux.HandleFunc("GET /api/v1/templates", s.protected(s.handleAPITemplateCatalog))
	// Bancos de dados (interface nova): leitura sem segredos; a senha só sai em /secrets.
	mux.HandleFunc("GET /api/v1/database-kinds", s.protected(s.handleAPIDatabaseKinds))
	mux.HandleFunc("GET /api/v1/databases/{name}", s.protected(s.handleAPIDatabase))
	mux.HandleFunc("GET /api/v1/databases/{name}/secrets", s.protected(s.handleAPIDatabaseSecrets))
	mux.HandleFunc("POST /servers/invite", s.protected(s.handleServerInvite))
	mux.HandleFunc("POST /servers/ssh/check", s.protected(s.handleSSHCheck))
	mux.HandleFunc("POST /servers/ssh/install", s.protected(s.handleSSHInstall))
	mux.HandleFunc("POST /servers/{name}/delete", s.protected(s.handleServerDelete))
	mux.HandleFunc("POST /servers/{name}/update", s.protected(s.handleServerUpdate))
	mux.HandleFunc("POST /servers/{name}/drain", s.protected(s.handleServerDrain))
	mux.HandleFunc("POST /apps/{name}/move", s.protected(s.handleAppMove))
	// Settings screens of the new interface (read only; changes go through the existing POST routes).
	mux.HandleFunc("GET /api/v1/settings", s.protected(s.handleAPISettings))
	// Restante da interface nova (Docker, GitHub, CLI): leituras sem segredos; as ações são as rotas POST existentes.
	mux.HandleFunc("GET /api/v1/docker/settings", s.protected(s.handleAPIDockerSettings))
	mux.HandleFunc("GET /api/v1/docker/daemon", s.protected(s.handleAPIDockerDaemon))
	mux.HandleFunc("GET /api/v1/github", s.protected(s.handleAPIGitHub))
	mux.HandleFunc("GET /api/v1/cli-catalog", s.protected(s.handleAPICLICatalog))
	return securityHeaders(jsonAPI(s.gate(s.cliAuth(mux))))
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		// Everything the pages load (Material Web, fonts, icons, CSS) is embedded and served from this origin.
		h.Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self'; font-src 'self'; "+
			"img-src 'self' data:; frame-ancestors 'none'; form-action 'self'; base-uri 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("Cache-Control", "no-store")
		limit := int64(1 << 20)
		if r.URL.Path == "/webhooks/github" {
			limit = webhookMaxBody
		}
		r.Body = http.MaxBytesReader(w, r.Body, limit)
		next.ServeHTTP(w, r)
	})
}

type page struct {
	Title         string
	Nav           string // active top-bar tab: arch | settings | github
	Authed        bool
	Docker        cli.DockerInfo // /docker page
	DockerTab     string
	DockerPreview dockerPreview
	CSRF          string
	Flash         string
	Error         string
	Apps          []store.App
	App           store.App
	States        map[string]string
	State         string
	Info          systemd.ServiceInfo
	Host          sysinfo.HostStats
	Latest        map[string]store.Point
	Editing       bool
	SSL           bool
	Access        []accessLink // "Como acessar" card of the app page
	Guide         string       // what to do with an app installed from a template
	Creds         []credView   // logins of an app installed from a template
	TplFields     []fieldView  // template install form: the questions of the template
	GH            ghStatus

	Bdg badge

	CacheItems []buildcache.Item // build cache card on the settings page
	CacheTotal int64

	Cards  []card
	Edges  []edge
	Events []store.Event

	Kinds          []dbengine.KindStatus
	KindSel        dbengine.KindStatus
	DefaultName    string
	InstallRunning bool
	InstallErr     string
	DB             store.Database
	DBSpec         dbengine.Spec
	DBVersion      string
	DBRuntimeSel   string // new-database form: "systemd" or "docker"
	DockerReady    bool   // the Docker daemon answers
	DockerKind     bool   // the selected engine can run in a container
	DockerVersion  string // version typed for a container database
	DockerDefault  string // default image tag of the selected engine
	Fwd            dbengine.ForwardInfo
	Conns          []dbengine.Connection
	Console        string
	Backups        []dbengine.BackupInfo
	Busy           string
	UsedBy         []string
	VarGroups      []varGroup

	PortNote    string          // the last deploy's port warning, if any (app page)
	EnvMissing  []detect.EnvVar // variables the code reads and the app does not set (app page)
	EnvOptional []detect.EnvVar
	Mono        deploy.RepoScan // what the last deploy saw in the repository

	Mounts         []store.Mount
	VolumeBackups  []volume.Info
	VolumeSchedule string
	VolumeBusy     string
	ActiveSeq      int             // docker apps: the release number in service
	Releases       []store.Release // docker apps: the versions, newest first

	Tpls []templates.Template
	Tpl  templates.Template

	CLIGroups []cli.Group
	CLIPrompt string
	CLICount  int

	Tokens       []store.Token
	NewToken     string // shown once, right after creation
	NewTokenName string
	HookOn       bool   // the app has a deploy URL (app page)
	HookBase     string // address CI calls, set only when the secret is shown

	Channels    []notifyView // integrations page
	Jobs        []jobView    // "Tarefas" tab of the app page
	Targets     []targetView // S3 backup destinations (integrations page; app and database backup sections)
	CurTarget   string       // destination of this app or database, "" = local only
	TargetKind  string       // app | db
	Remote      []remoteFile // backups found at the destination, only with ?remote=1
	RemoteShown bool
	RemoteErr   string
	NotifyKinds []string
	TopicOpts   []topicOpt
	AppNames    []string
	PanelHost   string

	SetupCode      string // setup only: code already known from the install link
	AppUserDefault string // setup only: system user submitted silently with the form
	Setup          bool
	Set            settings.Settings
	HasKey         bool
	HasSecret      bool
	HasCF          bool
	HasAI          bool // an API key for the assistant is saved
	AIReady        bool // the assistant has a model and can be used
	Checks         []settings.Check
	Form           map[string]string // submitted values to refill on errors
}

type ghStatus struct {
	WebhookEnabled bool
	AppEnabled     bool
	WebhookURL     string

	// One-click App creation (manifest flow).
	HasCloudflare bool
	PanelDomain   string
	PanelReady    bool // domain set and certificate issued
	OnPanelDomain bool // the browser is already on the panel domain
	NeedEmail     bool // no Let's Encrypt e-mail saved yet
	Publishing    bool // Nginx/SSL for the panel domain is being set up right now
	PublishErr    string
	InstallURL    string
	CreateURL     string
	Manifest      string
}

func (s *Server) render(w http.ResponseWriter, r *http.Request, name string, p page) {
	if viaCLI(r) { // the CLI wants the outcome, not the page
		writeJSON(w, map[string]string{"error": p.Error, "flash": p.Flash, "token": p.NewToken})
		return
	}
	if wantsJSON(r) { // the new interface: same outcome, its own shape
		renderJSON(w, p)
		return
	}
	p.CSRF, p.Authed = s.auth.Session(r)
	if p.Authed { // the floating help sheet is on every screen and needs to know if the assistant is set up
		p.AIReady = s.settings().AIModel != ""
	}
	if p.Nav == "" {
		switch name {
		case "settings":
			p.Nav = "settings"
		case "github":
			p.Nav = "github"
		case "login":
		default:
			p.Nav = "arch"
		}
	}
	if p.Flash == "" {
		p.Flash = r.URL.Query().Get("msg")
	}
	var buf strings.Builder
	if err := s.tmpl[name].ExecuteTemplate(&buf, "layout", p); err != nil {
		log.Printf("template %s: %v", name, err)
		http.Error(w, "erro interno", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write([]byte(buf.String()))
}

// protected requires a session and, for POST, a valid CSRF token.
func (s *Server) protected(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		csrf, ok := s.auth.Session(r)
		if !ok {
			http.Redirect(w, r, "/login", http.StatusSeeOther)
			return
		}
		if r.Method == http.MethodPost && !auth.ConstEqual(csrfFrom(r), csrf) {
			http.Error(w, "token CSRF inválido", http.StatusForbidden)
			return
		}
		h(w, r)
	}
}

func (s *Server) handleLoginForm(w http.ResponseWriter, r *http.Request) {
	s.render(w, r, "login", page{Title: "Entrar"})
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	ip := auth.ClientIP(r)
	if s.auth.Locked(ip) {
		w.WriteHeader(http.StatusTooManyRequests)
		s.render(w, r, "login", page{Title: "Entrar", Error: "Muitas tentativas. Aguarde um minuto."})
		return
	}
	set := s.settings()
	username := strings.TrimSpace(r.PostFormValue("username"))
	hash := set.AdminHash
	if !auth.ConstEqual(username, set.AdminUser) {
		hash = s.dummyHash // same work whether or not the user exists
	}
	pw := r.PostFormValue("password")
	if len(pw) > settings.MaxPassword || !settings.VerifyPassword(pw, hash) || hash == s.dummyHash {
		s.auth.Fail(ip)
		w.WriteHeader(http.StatusUnauthorized)
		s.render(w, r, "login", page{Title: "Entrar", Error: "Usuário ou senha incorretos."})
		return
	}
	s.auth.Start(w, r)
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

// gate sends everything to /setup until the first-run wizard has been completed,
// and hides the wizard afterwards.
func (s *Server) gate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		if s.configured.Load() {
			if p == "/setup" {
				http.Redirect(w, r, "/login", http.StatusSeeOther)
				return
			}
		} else if p != "/setup" && p != "/api/v1/session" && !strings.HasPrefix(p, "/static/") && !strings.HasPrefix(p, appPrefix) {
			if p == "/webhooks/github" || isHookPath(p) {
				http.NotFound(w, r)
				return
			}
			http.Redirect(w, r, "/setup", http.StatusSeeOther)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	s.auth.Logout(w, r)
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

func humanBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(n)/float64(div), "KMGTPE"[exp])
}
