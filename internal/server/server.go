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
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/viniciusdev772/br_panel/internal/alerts"
	"github.com/viniciusdev772/br_panel/internal/auth"
	"github.com/viniciusdev772/br_panel/internal/autoscale"
	"github.com/viniciusdev772/br_panel/internal/cloudflare"
	"github.com/viniciusdev772/br_panel/internal/cluster"
	"github.com/viniciusdev772/br_panel/internal/dbengine"
	"github.com/viniciusdev772/br_panel/internal/deploy"
	"github.com/viniciusdev772/br_panel/internal/githubapp"
	"github.com/viniciusdev772/br_panel/internal/mailcheck"
	"github.com/viniciusdev772/br_panel/internal/monitor"
	"github.com/viniciusdev772/br_panel/internal/node"
	"github.com/viniciusdev772/br_panel/internal/nodeenv"
	"github.com/viniciusdev772/br_panel/internal/secretbox"
	"github.com/viniciusdev772/br_panel/internal/settings"
	"github.com/viniciusdev772/br_panel/internal/store"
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
	screenKey  []byte // signs the links of the app screens (screen.go); new at every start

	// loginSem bounds how many password checks run at once: each one is an Argon2id pass (tens of
	// MiB), and the per-address lockout does nothing against many addresses asking together.
	// loginWait is how long a login waits for a turn before it is refused.
	loginSem  chan struct{}
	loginWait time.Duration

	hookFails *auth.Auth // lockout counter of the deploy URLs, apart from the login one
	notifyQ   chan store.Event
	alertEval *alerts.Evaluator // alert rules (api_alerts.go)
	// alertSource is where the evaluator reads metrics; startAlerts defaults it to the stored
	// points (alertsource.go) and tests may replace it.
	alertSource alerts.Source
	live        liveHub // one overview loop shared by the new interface's event streams

	hubMu sync.Mutex // guards hub and hubOn
	// dockerInstalling holds the servers where a Docker install runs (servers_docker.go).
	dockerInstalling sync.Map
	hub              *cluster.Hub           // the other servers; nil until the first invitation (docs/adr/0010)
	hubOn            bool                   // the agents' listener is open
	agentDL          *agentFetcher          // agent programs per processor (agentdl.go); built on first use
	remote           remoteCache            // last state of the apps on other servers (overview)
	runCtx           context.Context        // lives as long as Run: background work started by a request uses it
	detectIP         func() (string, error) // the interface IPv4 when public; tests replace it

	// Mail server screen (api_mail_check.go): the one-minute cache of the diagnosis and two test hooks.
	mailChecks   mailCheckCache
	mailTune     func(*mailcheck.Input)    // tests: fake resolver, dialer, HTTP
	mailCFClient func() *cloudflare.Client // tests: Cloudflare against a fake API

	// vários servidores: this machine's side of the private WireGuard network (node.Local; nil in
	// tests, which never touch the host's network) and the lock of its configuration.
	wgSelf node.Node
	wgMu   sync.Mutex
	netst  netState   // mesh fallbacks and firewall results (wgnetwork.go)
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
	s.loginSem, s.loginWait = make(chan struct{}, maxLoginChecks), 5*time.Second
	s.auth.Persist(st) // sessions survive a restart (every panel update restarts it)
	s.dep = deploy.New(st, cfg.DataDir, s.settings, s.githubApp)
	s.dep.Servers, s.wgSelf = s.serverNode, node.Local{} // vários servidores (docs/adr/0010)
	s.dep.DockerAt = s.remoteDocker(cfg.DataDir)         // Docker de outro servidor, pelo agente
	s.node = nodeenv.New(filepath.Join(cfg.DataDir, "nvm"), func() string { return s.settings().AppUser }, func() string { return s.settings().NodeVersion })
	s.dep.Node = s.node
	s.dbm = dbengine.New(st, cfg.DataDir, s.settings)
	s.dbm.Docker = s.dep.Docker
	s.dbm.Servers = s.serverNode    // bancos em outro servidor (docs/adr/0010)
	s.dbm.DockerAt = s.dep.DockerAt // contêineres de bancos em outro servidor, pelo agente
	s.dbm.SaveHostSubnet = s.saveHostSubnet
	s.dep.DBs = s.dbm
	s.initDockerOps()
	s.dep.Upload, s.dep.Download = s.uploadBackup, s.downloadBackup // S3 destinations of the backups
	s.dep.EnsureDNS = s.ensureDNSRecord                             // DNS A record for edge servers (docs/adr/0011)
	s.dep.SetDNS = s.setDNSRecords                                  // DNS A record set for load balancing (docs/adr/0011)
	s.dep.ListDNS = s.listDNSRecords                                // current DNS A records for /api/lb
	s.dbm.Upload, s.dbm.Download = s.uploadBackup, s.downloadBackup
	s.dummyHash, _ = settings.HashPassword(auth.RandomToken(16))
	s.screenKey = []byte(auth.RandomToken(32))
	if err := s.applySettings(set); err != nil {
		return nil, err
	}
	if err := s.loadUI(); err != nil {
		return nil, err
	}
	_ = os.RemoveAll(filepath.Join(cfg.DataDir, "tmp"))       // leftovers of interrupted detections
	_ = os.MkdirAll(filepath.Join(cfg.DataDir, "tmp"), 0o711) // traversable by the app user, see cmd/brpanel
	return s, nil
}

// Run starts the background workers and serves HTTP until ctx is cancelled.
func (s *Server) Run(ctx context.Context) error {
	go monitor.Run(ctx, s.store, s.dep.Docker, s.remoteNodeOf, s.serverNode)
	go autoscale.Run(ctx, s.store, s.dep)
	go s.dbm.RunScheduler(ctx)
	go s.dep.RunVolumeScheduler(ctx)
	go s.dep.RunTLSSync(ctx)
	go s.dep.Reconcile(ctx)
	go s.dep.RunJobScheduler(ctx)
	go s.dep.RunDockerJanitor(ctx)
	go s.dep.RunDockerWatcher(ctx)
	go s.dep.RunLBHealth(ctx)
	go s.runFirewall(ctx)
	go s.retryWireGuard(ctx)
	s.runCtx = ctx
	go s.serveCLI(ctx)
	s.resumeHub(ctx)
	s.startNotifier(ctx)
	s.startAlerts(ctx)
	if s.configured.Load() {
		if s.settings().PanelDomain != "" {
			go s.publishPanel()
		}
	} else {
		s.announceSetup()
	}

	hs := newHTTPServer(s.cfg.Addr, s.routes())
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

// newHTTPServer builds the panel's listener with every timeout set (slowloris, idle connections,
// oversized headers). The 30 s write limit is for ordinary answers; streams, downloads and the
// console lift it per request with http.NewResponseController (see extendWrite).
func newHTTPServer(addr string, h http.Handler) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           h,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}
}

// extendWrite gives one response d to be written (a large download over a slow link); it is a
// no-op where the writer cannot set deadlines.
func extendWrite(w http.ResponseWriter, d time.Duration) {
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(d))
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

// loadUI reads the embedded export of the interface (docs/adr/0009) and prepares its per-page CSP.
func (s *Server) loadUI() error {
	appFS, err := fs.Sub(web.App, "app")
	if err == nil {
		s.app, err = loadAppUI(appFS)
	}
	if err != nil {
		return fmt.Errorf("interface: %w", err)
	}
	return nil
}

func (s *Server) routes() http.Handler {
	mux := http.NewServeMux()
	// The interface itself: static pages and files from the export, public (every screen asks
	// /api/v1/session first). Any path no route below claims lands here, and /app/… (the address of
	// the first builds) goes to the same page without the prefix.
	mux.Handle("GET /", s.app.handler())
	mux.HandleFunc("GET /app/", legacyRedirect)
	mux.HandleFunc("GET /app", legacyRedirect)
	// Classic page addresses that bookmarks and old messages still carry.
	for from, to := range map[string]string{
		"/integrations": "/settings/integrations/", "/docker": "/settings/docker/", "/github": "/settings/github/",
		"/cli": "/settings/access/", "/apps/new": "/new/", "/ai": "/",
	} {
		mux.Handle("GET "+from, redirectTo(to))
	}
	mux.HandleFunc("GET /apps/{name}/edit", handleEditRedirect)
	mux.HandleFunc("POST /login", s.handleLogin)
	mux.HandleFunc("POST /logout", s.protected(s.handleLogout))
	mux.HandleFunc("POST /setup", s.handleSetup)
	mux.HandleFunc("POST /settings", s.protected(s.handleSettings))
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
	mux.HandleFunc("POST /ai/chat", s.protected(s.handleAIChat))
	mux.HandleFunc("GET /api/cache", s.protected(s.handleAPICache))
	mux.HandleFunc("POST /cache/prune", s.protected(s.handleCachePrune))
	mux.HandleFunc("POST /cache/clear", s.protected(s.handleCacheClear))
	mux.HandleFunc("POST /webhooks/github", s.handleGitHubWebhook)
	mux.HandleFunc("POST /hooks/deploy/{token}", s.handleDeployHook) // the secret in the path is the credential
	mux.HandleFunc("POST /hooks/deploy", s.handleDeployHook)         // same, with Authorization: Bearer
	// --- Alertas (api_alerts.go) ---
	mux.HandleFunc("GET /api/v1/alerts", s.protected(s.handleAPIAlerts))
	mux.HandleFunc("GET /api/v1/alerts/rules", s.protected(s.handleAPIAlertRules))
	mux.HandleFunc("POST /alerts/rules", s.protected(s.handleAlertRuleSave))
	mux.HandleFunc("POST /alerts/rules/defaults", s.protected(s.handleAlertDefaults))
	mux.HandleFunc("POST /alerts/rules/{id}/{action}", s.protected(s.handleAlertRuleAction))
	// --- fim de Alertas ---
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
	mux.HandleFunc("POST /github/domain", s.protected(s.handleGitHubDomain))
	mux.HandleFunc("POST /github/publish", s.protected(s.handleGitHubPublish))
	mux.HandleFunc("GET /github/app/new", s.protected(s.handleGitHubAppNew))
	mux.HandleFunc("GET /github/app/callback", s.handleGitHubCallback) // reached from github.com: validated by its single-use state
	mux.HandleFunc("POST /apps", s.protected(s.handleCreate))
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
	mux.HandleFunc("POST /templates/{id}", s.protected(s.handleTemplateInstall))
	mux.HandleFunc("POST /cli/tokens", s.protected(s.handleTokenCreate))
	mux.HandleFunc("POST /cli/tokens/{id}/revoke", s.protected(s.handleTokenRevoke))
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
	// Bancos: pooler (PgBouncer) e recuperação até uma data e hora (pgBackRest + S3), só PostgreSQL.
	mux.HandleFunc("POST /databases/{name}/pool", s.protected(s.handleDBPool))
	mux.HandleFunc("POST /databases/{name}/pitr", s.protected(s.handleDBPITR))
	mux.HandleFunc("POST /databases/{name}/pitr/restore", s.protected(s.handleDBPITRRestore))
	mux.HandleFunc("GET /api/v1/databases/{name}/pool", s.protected(s.handleAPIDBPool))
	mux.HandleFunc("GET /api/v1/databases/{name}/pool/secrets", s.protected(s.handleAPIDBPoolSecrets))
	mux.HandleFunc("GET /api/v1/databases/{name}/pitr", s.protected(s.handleAPIDBPITR))
	// Projects group apps and databases (projects.go).
	mux.HandleFunc("GET /api/v1/projects", s.protected(s.handleAPIProjects))
	mux.HandleFunc("GET /api/v1/projects/{name}", s.protected(s.handleAPIProject))
	mux.HandleFunc("POST /projects", s.protected(s.handleProjectCreate))
	mux.HandleFunc("POST /projects/{name}/edit", s.protected(s.handleProjectEdit))
	mux.HandleFunc("POST /projects/{name}/delete", s.protected(s.handleProjectDelete))
	mux.HandleFunc("POST /projects/{name}/add", s.protected(s.handleProjectAdd))
	mux.HandleFunc("POST /projects/{name}/remove", s.protected(s.handleProjectRemove))
	mux.HandleFunc("POST /databases", s.protected(s.handleDBCreate))
	mux.HandleFunc("POST /databases/install", s.protected(s.handleDBInstall))
	mux.HandleFunc("GET /databases/install/status", s.protected(s.handleInstallStatus))
	mux.HandleFunc("GET /databases/{name}/log", s.protected(s.handleDBLog))
	mux.HandleFunc("GET /databases/{name}/metrics", s.protected(s.handleDBMetrics))
	mux.HandleFunc("GET /databases/{name}/data", s.protected(s.handleDBData))
	mux.HandleFunc("GET /databases/{name}/backups/{file}", s.protected(s.handleDBBackupDownload))
	mux.HandleFunc("POST /databases/{name}/move", s.protected(s.handleDBMove)) // mudar o banco de servidor (dbmove.go)
	// Bancos: extensões do PostgreSQL e limites de CPU/RAM (versão, valkey e fim de vida: dbengine)
	mux.HandleFunc("POST /databases/{name}/extensions", s.protected(s.handleDBExtension))
	mux.HandleFunc("POST /databases/{name}/limits", s.protected(s.handleDBLimits))
	mux.HandleFunc("POST /databases/{name}/{action}", s.protected(s.handleDBAction))
	mux.HandleFunc("POST /apps/{name}/{action}", s.protected(s.handleAction))
	// Servidor de e-mail (modelo "stalwart", api_mail.go): leitura sem segredos; a senha de uma caixa
	// nova só sai uma vez, no token da resposta. Todas as POST são protected() (sessão + CSRF).
	mux.HandleFunc("GET /api/v1/apps/{name}/mail", s.protected(s.handleAPIMail))
	mux.HandleFunc("POST /apps/{name}/mail/provision", s.protected(s.handleMailProvision))
	mux.HandleFunc("POST /apps/{name}/mail/accounts", s.protected(s.handleMailAccountCreate))
	mux.HandleFunc("POST /apps/{name}/mail/accounts/{account}/delete", s.protected(s.handleMailAccountDelete))
	// Diagnóstico (cache de 1 minuto), arquivo de zona, registros na Cloudflare e domínios extras (MTA-STS, autoconfig).
	mux.HandleFunc("GET /api/v1/apps/{name}/mail/check", s.protected(s.handleMailCheck))
	mux.HandleFunc("GET /api/v1/apps/{name}/mail/zone", s.protected(s.handleMailZone))
	mux.HandleFunc("POST /apps/{name}/mail/dns", s.protected(s.handleMailDNS))
	mux.HandleFunc("POST /apps/{name}/mail/extras", s.protected(s.handleMailExtras))
	// interface nova: assistente "Novo serviço" (só leitura; cria pela mesma POST /apps)
	mux.HandleFunc("GET /api/v1/new-project", s.protected(s.handleNewProjectInfo))
	// interface nova: página do serviço (só leitura; os valores das variáveis só em /secrets)
	mux.HandleFunc("GET /api/v1/apps/{name}", s.protected(s.handleAPIAppDetail))
	// Screen of an emulator or remote desktop (screen.go): the link needs a session; the proxy
	// itself is reached by the signed token in its path, read-only (GET and the WebSocket upgrade).
	mux.HandleFunc("GET /api/v1/apps/{name}/screen", s.protected(s.handleAPIAppScreen))
	mux.HandleFunc("GET /tela/{name}/{token}", s.handleScreenRoot)
	mux.HandleFunc("GET /tela/{name}/{token}/{rest...}", s.handleScreen)
	mux.HandleFunc("GET /api/v1/apps/{name}/secrets", s.protected(s.handleAPIAppSecrets))
	mux.HandleFunc("GET /api/v1/session", s.handleSession)
	mux.HandleFunc("GET /api/v1/events", s.protected(s.handleEvents))
	mux.HandleFunc("GET /api/v1/servers", s.protected(s.handleAPIServers))
	// Monitoramento (api_metrics.go): histórico em camadas de servidor, apps, bancos e contêineres.
	// Leitura por sessão ou token brp_; GET /metrics (Prometheus) só aceita o token.
	mux.HandleFunc("GET /api/v1/metrics/targets", s.protected(s.handleAPIMetricsTargets))
	mux.HandleFunc("GET /api/v1/metrics/compare", s.protected(s.handleAPIMetricsCompare))
	mux.HandleFunc("GET /api/v1/metrics", s.protected(s.handleAPIMetrics))
	mux.HandleFunc("GET /metrics", s.handleMetricsProm)
	// Modelos prontos (new interface): the catalog with everything the install screen asks.
	mux.HandleFunc("GET /api/v1/templates", s.protected(s.handleAPITemplateCatalog))
	// Bancos de dados (interface nova): leitura sem segredos; a senha só sai em /secrets.
	mux.HandleFunc("GET /api/v1/database-kinds", s.protected(s.handleAPIDatabaseKinds))
	mux.HandleFunc("GET /api/v1/databases/{name}", s.protected(s.handleAPIDatabase))
	mux.HandleFunc("GET /api/v1/databases/{name}/secrets", s.protected(s.handleAPIDatabaseSecrets))
	// Bancos: clonar, usuários extras, acesso externo (lista de IPs + TLS) e estatísticas.
	mux.HandleFunc("POST /databases/{name}/clone", s.protected(s.handleDBClone))
	mux.HandleFunc("POST /databases/{name}/users", s.protected(s.handleDBUserAdd))
	mux.HandleFunc("POST /databases/{name}/users/{user}/delete", s.protected(s.handleDBUserDelete))
	mux.HandleFunc("POST /databases/{name}/users/{user}/password", s.protected(s.handleDBUserPassword))
	mux.HandleFunc("POST /databases/{name}/public", s.protected(s.handleDBPublic))
	mux.HandleFunc("GET /api/v1/databases/{name}/users", s.protected(s.handleAPIDBUsers))
	mux.HandleFunc("GET /api/v1/databases/{name}/users/{user}/secrets", s.protected(s.handleAPIDBUserSecrets))
	mux.HandleFunc("GET /api/v1/databases/{name}/access", s.protected(s.handleAPIDBAccess))
	mux.HandleFunc("GET /api/v1/databases/{name}/stats", s.protected(s.handleAPIDBStats))
	mux.HandleFunc("POST /servers/invite", s.protected(s.handleServerInvite))
	mux.HandleFunc("POST /servers/invites/{name}/revoke", s.protected(s.handleInviteRevoke))
	mux.HandleFunc("POST /servers/ssh/check", s.protected(s.handleSSHCheck))
	mux.HandleFunc("POST /servers/ssh/install", s.protected(s.handleSSHInstall))
	mux.HandleFunc("POST /servers/{name}/delete", s.protected(s.handleServerDelete))
	mux.HandleFunc("POST /servers/{name}/update", s.protected(s.handleServerUpdate))
	mux.HandleFunc("POST /servers/{name}/drain", s.protected(s.handleServerDrain))
	// Servidores: Docker em outro servidor (instalar pela tela e ver se existe).
	mux.HandleFunc("POST /servers/{name}/docker-install", s.protected(s.handleServerDockerInstall))
	mux.HandleFunc("GET /api/v1/servers/{name}/docker", s.protected(s.handleAPIServerDocker))
	mux.HandleFunc("POST /apps/{name}/move", s.protected(s.handleAppMove))
	mux.HandleFunc("POST /apps/{name}/clone", s.protected(s.handleAppClone))
	mux.HandleFunc("POST /apps/{name}/test", s.protected(s.handleAppTest))
	mux.HandleFunc("POST /apps/{name}/promote", s.protected(s.handleAppPromote))
	mux.HandleFunc("GET /api/lb", s.protected(s.handleAPILBList))
	mux.HandleFunc("GET /api/lb/{domain}", s.protected(s.handleAPILBShow))
	mux.HandleFunc("POST /lb/{domain}/add", s.protected(s.handleLBAdd))
	mux.HandleFunc("POST /lb/{domain}/remove", s.protected(s.handleLBRemove))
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
		if auth.IsHTTPS(r) {
			// Only over HTTPS (a browser ignores it otherwise) and only for this host: the session
			// cookie is Secure there, and a later plain-http visit would be open to a downgrade.
			h.Set("Strict-Transport-Security", "max-age=15552000")
		}
		limit := int64(1 << 20)
		if r.URL.Path == "/webhooks/github" {
			limit = webhookMaxBody
		}
		r.Body = http.MaxBytesReader(w, r.Body, limit)
		next.ServeHTTP(w, r)
	})
}

// page is the outcome a handler reports after a POST: the CLI and the interface both read it as JSON.
type page struct {
	Flash    string // what happened
	Error    string // why it did not
	NewToken string // a secret shown once (API token, deploy URL)
}

// render answers with the outcome in page: the CLI gets its own small shape, everyone else the
// interface's result (renderJSON). There are no server-rendered pages anymore.
func (s *Server) render(w http.ResponseWriter, r *http.Request, p page) {
	if viaCLI(r) {
		writeJSON(w, map[string]string{"error": p.Error, "flash": p.Flash, "token": p.NewToken})
		return
	}
	renderJSON(w, p)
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

// maxLoginChecks is how many password hashes may be computed at the same time (see loginSem).
const maxLoginChecks = 4

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	ip := auth.ClientIP(r)
	if s.auth.Locked(ip) {
		w.WriteHeader(http.StatusTooManyRequests)
		s.render(w, r, page{Error: "Muitas tentativas. Aguarde um minuto."})
		return
	}
	set := s.settings()
	username := strings.TrimSpace(r.PostFormValue("username"))
	hash := set.AdminHash
	if !auth.ConstEqual(username, set.AdminUser) {
		hash = s.dummyHash // same work whether or not the user exists
	}
	pw := r.PostFormValue("password")
	if len(pw) <= settings.MaxPassword { // a longer one is refused below without the costly check
		wait := time.NewTimer(s.loginWait)
		defer wait.Stop()
		select {
		case s.loginSem <- struct{}{}:
			defer func() { <-s.loginSem }()
		case <-wait.C:
			w.WriteHeader(http.StatusServiceUnavailable)
			s.render(w, r, page{Error: "Muitos acessos ao mesmo tempo. Tente de novo em instantes."})
			return
		case <-r.Context().Done():
			return
		}
		if s.auth.Locked(ip) { // locked while this request waited for its turn
			w.WriteHeader(http.StatusTooManyRequests)
			s.render(w, r, page{Error: "Muitas tentativas. Aguarde um minuto."})
			return
		}
	}
	if len(pw) > settings.MaxPassword || !settings.VerifyPassword(pw, hash) || hash == s.dummyHash {
		s.auth.Fail(ip)
		w.WriteHeader(http.StatusUnauthorized)
		s.render(w, r, page{Error: "Usuário ou senha incorretos."})
		return
	}
	s.auth.Start(w, r)
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

// gate sends everything to /setup until the first-run wizard has been completed, and hides the
// wizard afterwards. The interface's own files stay reachable before setup (it draws the setup
// screen) and its pages are public: what they show comes from the protected API.
func (s *Server) gate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		setup := p == "/setup" || p == "/setup/"
		if s.configured.Load() {
			if setup {
				http.Redirect(w, r, "/login/", http.StatusSeeOther)
				return
			}
		} else if !setup && p != "/api/v1/session" && !(r.Method == http.MethodGet && s.app.resolve(strings.TrimPrefix(p, "/")) != "") {
			if p == "/webhooks/github" || isHookPath(p) {
				http.NotFound(w, r)
				return
			}
			http.Redirect(w, r, "/setup/", http.StatusSeeOther)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	s.auth.Logout(w, r)
	http.Redirect(w, r, "/login/", http.StatusSeeOther)
}

// ensureDNSRecord creates or updates the A record of domain pointing at ip when Cloudflare DNS
// automation is configured; returns "", nil when no DNS integration is configured.
func (s *Server) ensureDNSRecord(ctx context.Context, domain, ip string) (string, error) {
	set := s.settings()
	cf := cloudflare.New(set.CloudflareEmail, set.CloudflareToken)
	if cf == nil {
		return "", nil
	}
	return cf.EnsureA(ctx, domain, ip)
}

// setDNSRecords reconciles the set of panel-owned A records for domain (TTL 120 s) when
// Cloudflare DNS automation is configured; returns "", nil, nil when no DNS integration is configured.
func (s *Server) setDNSRecords(ctx context.Context, domain string, ips, adopt []string) (string, []string, error) {
	set := s.settings()
	cf := cloudflare.New(set.CloudflareEmail, set.CloudflareToken)
	if cf == nil {
		return "", nil, nil
	}
	return cf.SetA(ctx, domain, ips, adopt, 120)
}

// listDNSRecords returns the A records currently published for domain when Cloudflare DNS
// automation is configured; returns nil, nil when no DNS integration is configured.
func (s *Server) listDNSRecords(ctx context.Context, domain string) ([]string, error) {
	set := s.settings()
	cf := cloudflare.New(set.CloudflareEmail, set.CloudflareToken)
	if cf == nil {
		return nil, nil
	}
	return cf.ListA(ctx, domain)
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
