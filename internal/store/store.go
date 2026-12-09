// Package store is the panel's SQLite database: apps, settings and monitoring samples.
package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	_ "modernc.org/sqlite" // pure-Go SQLite driver, registers "sqlite"

	"github.com/viniciusdev772/br_panel/internal/secretbox"
	"github.com/viniciusdev772/br_panel/internal/settings"
)

const (
	StatusIdle      = "idle"
	StatusDeploying = "deploying"
	StatusDeployed  = "deployed"
	StatusFailed    = "failed"

	// Edge values: where Nginx and the TLS certificate for an app live (docs/adr/0011).
	// Empty means the panel server, same as EdgePanel.
	EdgePanel = "panel"
	EdgeNode  = "node"
)

var ErrExists = errors.New("já existe")

type App struct {
	Name       string
	Repo       string
	Branch     string
	BuildCmd   string
	StartCmd   string
	Port       int // first port; instance k listens on Port+k
	Domain     string
	AutoDeploy bool
	Env        string
	Replicas   int // running instances of the app (the desired capacity), 1..validate.MaxReplicas
	MemoryMB   int // memory limit per instance, 0 = none
	CPUPercent int // CPU limit per instance (100 = one CPU), 0 = none
	RateLimit  int // requests per second per client IP at nginx, 0 = off

	RootDir    string    // folder of the app inside the repository (monorepo), slash separated; "" = the whole repository
	WatchPaths string    // extra repository paths whose changes redeploy the app (one pattern per line); see monorepo.Affected
	Web        Web       // extra domains, basic auth, maintenance page, upload and timeout limits
	AutoScale  AutoScale // keeps Replicas between AutoScale.Min and .Max by itself
	ScaledAt   time.Time // when the instance count last changed (deploys do not count); drives the cooldowns
	Kind       string    // detected project type, e.g. "Node.js (npm)"; informational
	Status     string
	LastDeploy time.Time

	// Runtime is RuntimeSystemd ("") or RuntimeDocker; written by Create only, never by UpdateConfig.
	Runtime string
	Docker  DockerSpec // docker apps only; see DockerSpec
	// PortOff, ActiveN and ActiveRelease describe the live containers of a docker app (offset of
	// the live port block from Port, instances in it, and the id of the active release). Only
	// ActivateRelease writes them, like status and scale_at.
	PortOff       int
	ActiveN       int
	ActiveRelease int64

	// Node is the server the app runs on (docs/adr/0010): "" is the panel's own, anything else the
	// name of a server linked through its agent.
	Node string

	// Edge is where the reverse proxy and TLS certificate live (docs/adr/0011): "" or EdgePanel
	// uses the panel server; EdgeNode runs Nginx and certbot on the app's own remote server.
	Edge string

	// ClonedFrom is the source app name when this app was created as a ready-image clone on
	// another server (docs/adr/0011); "" for normal apps. Only Create writes it.
	ClonedFrom string

	// Project is the project the app belongs to ("" = none). Create stores it; afterwards only
	// SetAppProject changes it, never UpdateConfig.
	Project string
}

// Remote reports whether the app runs on another server than the panel's.
func (a App) Remote() bool { return a.Node != "" }

// EdgeOnNode reports whether the app's Nginx and TLS certificate live on its own remote server.
func (a App) EdgeOnNode() bool { return a.Edge == EdgeNode && a.Remote() }

// ValidateEdge checks App.Edge against the app's server and domain. Allowed values are "",
// "panel" and "node"; "node" requires a remote server and a domain.
func ValidateEdge(edge, nodeName, domain string) error {
	switch edge {
	case "", EdgePanel:
		return nil
	case EdgeNode:
		if nodeName == "" {
			return errors.New("borda no servidor exige que a aplicação rode em outro servidor")
		}
		if domain == "" {
			return errors.New("borda no servidor exige um domínio configurado")
		}
		return nil
	default:
		return errors.New("borda inválida: use panel ou node")
	}
}

// AutoScale is the target tracking configuration of an app, modeled on AWS Application Auto
// Scaling (the engine behind ECS service auto scaling): a minimum and a maximum capacity and a
// target for the average utilization of the running instances.
type AutoScale struct {
	Enabled     bool `json:"enabled"`
	Min         int  `json:"min"`
	Max         int  `json:"max"`
	TargetCPU   int  `json:"cpu"`    // average CPU utilization to hold, % of each instance's CPU capacity
	TargetMem   int  `json:"mem"`    // same for memory, % of MemoryMB; 0 = ignore memory
	OutCooldown int  `json:"out_cd"` // seconds to wait after a change before scaling out again; 0 = default
	InCooldown  int  `json:"in_cd"`  // seconds to wait after a change before scaling in; 0 = default
}

// Default cooldowns, in seconds. AWS uses 300 for both on ECS; instances here are processes that
// start in seconds, so scaling out waits less, while scaling in stays conservative.
const (
	DefaultOutCooldown = 60
	DefaultInCooldown  = 300
)

// OutCD is the scale-out cooldown with the default applied.
func (s AutoScale) OutCD() time.Duration {
	if s.OutCooldown <= 0 {
		return DefaultOutCooldown * time.Second
	}
	return time.Duration(s.OutCooldown) * time.Second
}

// InCD is the scale-in cooldown with the default applied.
func (s AutoScale) InCD() time.Duration {
	if s.InCooldown <= 0 {
		return DefaultInCooldown * time.Second
	}
	return time.Duration(s.InCooldown) * time.Second
}

func (a App) autoscaleJSON() string {
	if a.AutoScale == (AutoScale{}) {
		return ""
	}
	b, _ := json.Marshal(a.AutoScale)
	return string(b)
}

// PortField is the port as shown in the form: empty when automatic.
func (a App) PortField() string {
	if a.Port == 0 {
		return ""
	}
	return strconv.Itoa(a.Port)
}

func (a App) Deploying() bool { return a.Status == StatusDeploying }

// migrations are applied in order; PRAGMA user_version records how many ran.
var migrations = []string{`
CREATE TABLE settings (
	key   TEXT PRIMARY KEY,
	value TEXT NOT NULL
);
CREATE TABLE apps (
	name        TEXT PRIMARY KEY,
	repo        TEXT NOT NULL,
	branch      TEXT NOT NULL,
	build_cmd   TEXT NOT NULL DEFAULT '',
	start_cmd   TEXT NOT NULL,
	port        INTEGER NOT NULL DEFAULT 0,
	domain      TEXT NOT NULL DEFAULT '',
	auto_deploy INTEGER NOT NULL DEFAULT 0,
	env         TEXT NOT NULL DEFAULT '',
	status      TEXT NOT NULL DEFAULT 'idle',
	last_deploy INTEGER NOT NULL DEFAULT 0,
	created_at  INTEGER NOT NULL
);
CREATE UNIQUE INDEX apps_domain ON apps(domain) WHERE domain != '';
`, `
CREATE TABLE metrics (
	app TEXT NOT NULL,
	ts  INTEGER NOT NULL,
	cpu REAL NOT NULL,
	mem INTEGER NOT NULL,
	PRIMARY KEY (app, ts)
) WITHOUT ROWID;
`, `
CREATE TABLE databases (
	name            TEXT PRIMARY KEY,
	kind            TEXT NOT NULL,
	port            INTEGER NOT NULL,
	username        TEXT NOT NULL,
	password        TEXT NOT NULL,
	dbname          TEXT NOT NULL DEFAULT '',
	public          INTEGER NOT NULL DEFAULT 0,
	status          TEXT NOT NULL DEFAULT 'provisioning',
	backup_schedule TEXT NOT NULL DEFAULT 'off',
	created_at      INTEGER NOT NULL
);
CREATE TABLE events (
	id       INTEGER PRIMARY KEY AUTOINCREMENT,
	ts       INTEGER NOT NULL,
	kind     TEXT NOT NULL,
	resource TEXT NOT NULL,
	message  TEXT NOT NULL
);
CREATE INDEX events_ts ON events(ts DESC);
ALTER TABLE apps ADD COLUMN kind TEXT NOT NULL DEFAULT '';
`, `
CREATE TABLE sessions (
	id_hash TEXT PRIMARY KEY,
	csrf    TEXT NOT NULL,
	exp     INTEGER NOT NULL
);
`, `
ALTER TABLE apps ADD COLUMN replicas INTEGER NOT NULL DEFAULT 1;
ALTER TABLE apps ADD COLUMN memory_mb INTEGER NOT NULL DEFAULT 0;
ALTER TABLE apps ADD COLUMN cpu_percent INTEGER NOT NULL DEFAULT 0;
ALTER TABLE apps ADD COLUMN rate_limit INTEGER NOT NULL DEFAULT 0;
`, `
ALTER TABLE apps ADD COLUMN autoscale TEXT NOT NULL DEFAULT '';
ALTER TABLE apps ADD COLUMN scale_at INTEGER NOT NULL DEFAULT 0;
`, `
CREATE TABLE mounts (
	id      INTEGER PRIMARY KEY AUTOINCREMENT,
	app     TEXT NOT NULL,
	name    TEXT NOT NULL,
	kind    TEXT NOT NULL,
	source  TEXT NOT NULL DEFAULT '',
	target  TEXT NOT NULL,
	content TEXT NOT NULL DEFAULT '',
	UNIQUE (app, name),
	UNIQUE (app, target)
);
ALTER TABLE apps ADD COLUMN volume_backup TEXT NOT NULL DEFAULT 'off';
`, `
ALTER TABLE apps ADD COLUMN web TEXT NOT NULL DEFAULT '';
`, `
CREATE TABLE api_tokens (
	id        INTEGER PRIMARY KEY AUTOINCREMENT,
	name      TEXT NOT NULL UNIQUE,
	hash      TEXT NOT NULL UNIQUE,
	created   INTEGER NOT NULL,
	last_used INTEGER NOT NULL DEFAULT 0
);
`, `
ALTER TABLE apps ADD COLUMN root_dir TEXT NOT NULL DEFAULT '';
ALTER TABLE apps ADD COLUMN watch_paths TEXT NOT NULL DEFAULT '';
`, `
ALTER TABLE apps ADD COLUMN runtime TEXT NOT NULL DEFAULT '';
ALTER TABLE apps ADD COLUMN docker TEXT NOT NULL DEFAULT '';
ALTER TABLE apps ADD COLUMN port_off INTEGER NOT NULL DEFAULT 0;
ALTER TABLE apps ADD COLUMN active_n INTEGER NOT NULL DEFAULT 0;
ALTER TABLE apps ADD COLUMN active_release INTEGER NOT NULL DEFAULT 0;
ALTER TABLE databases ADD COLUMN runtime TEXT NOT NULL DEFAULT '';
ALTER TABLE databases ADD COLUMN image TEXT NOT NULL DEFAULT '';
ALTER TABLE events ADD COLUMN topic TEXT NOT NULL DEFAULT '';
ALTER TABLE events ADD COLUMN level TEXT NOT NULL DEFAULT '';
CREATE TABLE releases (
	id         INTEGER PRIMARY KEY AUTOINCREMENT,
	app        TEXT NOT NULL,
	seq        INTEGER NOT NULL,
	created    INTEGER NOT NULL,
	finished   INTEGER NOT NULL DEFAULT 0,
	reason     TEXT NOT NULL DEFAULT '',
	commit_sha TEXT NOT NULL DEFAULT '',
	commit_msg TEXT NOT NULL DEFAULT '',
	image      TEXT NOT NULL DEFAULT '',
	image_id   TEXT NOT NULL DEFAULT '',
	status     TEXT NOT NULL DEFAULT 'building',
	port_off   INTEGER NOT NULL DEFAULT 0,
	stride     INTEGER NOT NULL DEFAULT 0,
	instances  INTEGER NOT NULL DEFAULT 0,
	owner      TEXT NOT NULL DEFAULT '',
	snapshot   TEXT NOT NULL DEFAULT '',
	error      TEXT NOT NULL DEFAULT '',
	UNIQUE (app, seq)
);
CREATE INDEX releases_app ON releases (app, seq DESC);
CREATE TABLE registries (
	id       INTEGER PRIMARY KEY AUTOINCREMENT,
	name     TEXT NOT NULL UNIQUE,
	server   TEXT NOT NULL,
	username TEXT NOT NULL,
	password TEXT NOT NULL,
	created  INTEGER NOT NULL
);
`, `
ALTER TABLE apps ADD COLUMN deploy_token TEXT NOT NULL DEFAULT '';
CREATE TABLE notify_channels (
	id      INTEGER PRIMARY KEY AUTOINCREMENT,
	name    TEXT NOT NULL UNIQUE,
	kind    TEXT NOT NULL,
	config  TEXT NOT NULL,
	topics  TEXT NOT NULL DEFAULT '',
	apps    TEXT NOT NULL DEFAULT '',
	enabled INTEGER NOT NULL DEFAULT 1,
	created INTEGER NOT NULL
);
`, `
CREATE TABLE jobs (
	id       INTEGER PRIMARY KEY AUTOINCREMENT,
	app      TEXT NOT NULL,
	name     TEXT NOT NULL,
	schedule TEXT NOT NULL,
	command  TEXT NOT NULL,
	service  TEXT NOT NULL DEFAULT '',
	enabled  INTEGER NOT NULL DEFAULT 1,
	timeout  INTEGER NOT NULL DEFAULT 600,
	last_run INTEGER NOT NULL DEFAULT 0,
	last_ok  INTEGER NOT NULL DEFAULT 0,
	UNIQUE (app, name)
);
CREATE TABLE job_runs (
	id      INTEGER PRIMARY KEY AUTOINCREMENT,
	job     INTEGER NOT NULL,
	started INTEGER NOT NULL,
	ended   INTEGER NOT NULL DEFAULT 0,
	exit    INTEGER NOT NULL DEFAULT -1,
	output  TEXT NOT NULL DEFAULT ''
);
CREATE INDEX job_runs_job ON job_runs (job, id DESC);
`, `
CREATE TABLE backup_targets (
	id         INTEGER PRIMARY KEY AUTOINCREMENT,
	name       TEXT NOT NULL UNIQUE,
	endpoint   TEXT NOT NULL,
	region     TEXT NOT NULL DEFAULT 'us-east-1',
	bucket     TEXT NOT NULL,
	prefix     TEXT NOT NULL DEFAULT '',
	access_key TEXT NOT NULL,
	secret_key TEXT NOT NULL,
	path_style INTEGER NOT NULL DEFAULT 1,
	keep       INTEGER NOT NULL DEFAULT 14,
	created    INTEGER NOT NULL
);
ALTER TABLE apps ADD COLUMN backup_target TEXT NOT NULL DEFAULT '';
ALTER TABLE databases ADD COLUMN backup_target TEXT NOT NULL DEFAULT '';
`, `
CREATE TABLE nodes (
	name       TEXT PRIMARY KEY,
	cert_fp    TEXT NOT NULL,
	public_ip  TEXT NOT NULL DEFAULT '',
	hostname   TEXT NOT NULL DEFAULT '',
	os         TEXT NOT NULL DEFAULT '',
	arch       TEXT NOT NULL DEFAULT '',
	version    TEXT NOT NULL DEFAULT '',
	created_at INTEGER NOT NULL,
	last_seen  INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE node_invites (
	hash       TEXT PRIMARY KEY,
	node       TEXT NOT NULL,
	expires_at INTEGER NOT NULL
);
`, `
ALTER TABLE apps ADD COLUMN node TEXT NOT NULL DEFAULT '';
ALTER TABLE databases ADD COLUMN node TEXT NOT NULL DEFAULT '';
ALTER TABLE nodes ADD COLUMN wg_ip TEXT NOT NULL DEFAULT '';
ALTER TABLE nodes ADD COLUMN wg_pubkey TEXT NOT NULL DEFAULT '';
`, `
ALTER TABLE nodes ADD COLUMN prev_cert_fp TEXT NOT NULL DEFAULT '';
`, `
CREATE TABLE db_users (
	db         TEXT NOT NULL,
	name       TEXT NOT NULL,
	access     TEXT NOT NULL,
	dbname     TEXT NOT NULL,
	password   TEXT NOT NULL,
	created_at INTEGER NOT NULL,
	PRIMARY KEY (db, name)
);
CREATE TABLE db_access (
	db           TEXT PRIMARY KEY,
	allowed_ips  TEXT NOT NULL DEFAULT '',
	any_ip       INTEGER NOT NULL DEFAULT 0,
	tls          INTEGER NOT NULL DEFAULT 0,
	tls_required INTEGER NOT NULL DEFAULT 0
);
`, `
CREATE TABLE db_pool (
	name    TEXT PRIMARY KEY,
	port    INTEGER NOT NULL,
	size    INTEGER NOT NULL DEFAULT 20,
	status  TEXT NOT NULL DEFAULT 'provisioning',
	error   TEXT NOT NULL DEFAULT '',
	created INTEGER NOT NULL
);
CREATE TABLE db_pitr (
	name           TEXT PRIMARY KEY,
	destination    TEXT NOT NULL,
	retention_full INTEGER NOT NULL DEFAULT 2,
	cipher         TEXT NOT NULL,
	status         TEXT NOT NULL DEFAULT 'provisioning',
	error          TEXT NOT NULL DEFAULT '',
	last_full      INTEGER NOT NULL DEFAULT 0,
	last_diff      INTEGER NOT NULL DEFAULT 0,
	created        INTEGER NOT NULL
);
`, `
ALTER TABLE databases ADD COLUMN version TEXT NOT NULL DEFAULT '';
ALTER TABLE databases ADD COLUMN extensions TEXT NOT NULL DEFAULT '';
ALTER TABLE databases ADD COLUMN memory_mb INTEGER NOT NULL DEFAULT 0;
ALTER TABLE databases ADD COLUMN cpu_percent INTEGER NOT NULL DEFAULT 0;
`, `
CREATE TABLE series (
	id     INTEGER PRIMARY KEY,
	target TEXT NOT NULL,
	name   TEXT NOT NULL,
	label  TEXT NOT NULL DEFAULT '',
	UNIQUE (target, name, label)
);
CREATE TABLE points (
	series INTEGER NOT NULL,
	tier   INTEGER NOT NULL,
	ts     INTEGER NOT NULL,
	avg    INTEGER NOT NULL, -- value x 100: integers are 2-6 bytes on disk, a REAL is always 8
	max    INTEGER NOT NULL,
	PRIMARY KEY (series, tier, ts)
) WITHOUT ROWID;
`, `
CREATE TABLE alert_rules (
	id          INTEGER PRIMARY KEY AUTOINCREMENT,
	builtin_key TEXT NOT NULL DEFAULT '',
	name        TEXT NOT NULL,
	kind        TEXT NOT NULL,
	target_kind TEXT NOT NULL DEFAULT 'host',
	target      TEXT NOT NULL DEFAULT '',
	metric      TEXT NOT NULL DEFAULT '',
	label       TEXT NOT NULL DEFAULT '',
	op          TEXT NOT NULL DEFAULT '>',
	threshold   REAL NOT NULL DEFAULT 0,
	for_seconds INTEGER NOT NULL DEFAULT 0,
	severity    TEXT NOT NULL DEFAULT 'warn',
	channels    TEXT NOT NULL DEFAULT '',
	enabled     INTEGER NOT NULL DEFAULT 1
);
CREATE TABLE alerts (
	id            INTEGER PRIMARY KEY AUTOINCREMENT,
	rule_id       INTEGER NOT NULL,
	rule_name     TEXT NOT NULL,
	severity      TEXT NOT NULL,
	target        TEXT NOT NULL,
	metric        TEXT NOT NULL DEFAULT '',
	label         TEXT NOT NULL DEFAULT '',
	value         REAL NOT NULL DEFAULT 0,
	threshold     REAL NOT NULL DEFAULT 0,
	started       INTEGER NOT NULL,
	resolved      INTEGER NOT NULL DEFAULT 0,
	last_notified INTEGER NOT NULL DEFAULT 0,
	message       TEXT NOT NULL DEFAULT ''
);
CREATE INDEX alerts_open ON alerts (resolved, started);
CREATE TABLE alert_meta (
	key   TEXT PRIMARY KEY,
	value TEXT NOT NULL
);
`, `
CREATE TABLE projects (
	name        TEXT PRIMARY KEY,
	title       TEXT NOT NULL DEFAULT '',
	description TEXT NOT NULL DEFAULT '',
	created_at  INTEGER NOT NULL
);
ALTER TABLE apps ADD COLUMN project TEXT NOT NULL DEFAULT '';
ALTER TABLE databases ADD COLUMN project TEXT NOT NULL DEFAULT '';
`, `
ALTER TABLE apps ADD COLUMN edge TEXT NOT NULL DEFAULT '';
`, `
ALTER TABLE apps ADD COLUMN cloned_from TEXT NOT NULL DEFAULT '';
`, `
CREATE TABLE lb_groups (
	domain     TEXT PRIMARY KEY,
	created_at INTEGER NOT NULL
);
CREATE TABLE lb_members (
	domain   TEXT NOT NULL,
	app      TEXT NOT NULL UNIQUE,
	position INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (domain, app)
);
CREATE INDEX lb_members_domain ON lb_members (domain, position);
`}

// Store is the panel's SQLite database: settings and apps.
type Store struct {
	db  *sql.DB
	box atomic.Pointer[secretbox.Box] // seals registry passwords and release env; nil until UseKey

	seriesIDs   sync.Map   // "target\x00name\x00label" -> series id (points.go)
	compactMu   sync.Mutex // CompactPoints (points.go)
	compactedTo [TierCount]int64

	subMu  sync.RWMutex
	subs   []chan Event // one queue per Subscribe, see AddEventT
	closed bool
}

// Open opens (creating, 0600) the database at path and applies migrations.
func Open(path string) (*Store, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	// Create the file first so it is never world-readable; -wal/-shm inherit its mode.
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	f.Close()

	uriPath := path
	if filepath.VolumeName(path) != "" { // Windows: file:///C:/dir/x.db
		uriPath = "/" + filepath.ToSlash(path)
	}
	u := url.URL{Scheme: "file", Path: uriPath, RawQuery: url.Values{"_pragma": {
		"busy_timeout(5000)", "journal_mode(WAL)", "foreign_keys(1)", "synchronous(NORMAL)",
	}}.Encode()}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, err
	}
	// One connection: SQLite has a single writer anyway and this avoids lock contention.
	db.SetMaxOpenConns(1)
	s := &Store{db: db}
	if err := s.migrate(); err != nil {
		db.Close()
		return nil, err
	}
	// A deploy interrupted by a restart can never finish.
	if _, err = db.Exec(`UPDATE apps SET status = ? WHERE status = ?`, StatusFailed, StatusDeploying); err != nil {
		return s, err
	}
	// Same for a release being built: the restart killed the build.
	s.SweepBuilding(time.Now())
	return s, nil
}

// Close stops the event subscribers and closes the database.
func (s *Store) Close() error {
	s.subMu.Lock()
	if !s.closed {
		s.closed = true
		for _, c := range s.subs {
			close(c)
		}
	}
	s.subMu.Unlock()
	return s.db.Close()
}

func (s *Store) migrate() error {
	var v int
	if err := s.db.QueryRow(`PRAGMA user_version`).Scan(&v); err != nil {
		return err
	}
	for i := v; i < len(migrations); i++ {
		tx, err := s.db.Begin()
		if err != nil {
			return err
		}
		if _, err := tx.Exec(migrations[i]); err != nil {
			tx.Rollback()
			return err
		}
		// PRAGMA does not accept bound parameters.
		if _, err := tx.Exec(`PRAGMA user_version = ` + strconv.Itoa(i+1)); err != nil {
			tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}

const appCols = `name, repo, branch, build_cmd, start_cmd, port, domain, auto_deploy, env, kind, status, last_deploy, replicas, memory_mb, cpu_percent, rate_limit, autoscale, scale_at, web, root_dir, watch_paths, runtime, docker, port_off, active_n, active_release, node, project, edge, cloned_from`

type rowScanner interface{ Scan(...any) error }

func scanApp(r rowScanner) (App, error) {
	var a App
	var auto, last, scaled int64
	var as, web, dk string
	err := r.Scan(&a.Name, &a.Repo, &a.Branch, &a.BuildCmd, &a.StartCmd, &a.Port, &a.Domain, &auto, &a.Env, &a.Kind, &a.Status, &last, &a.Replicas, &a.MemoryMB, &a.CPUPercent, &a.RateLimit, &as, &scaled, &web, &a.RootDir, &a.WatchPaths,
		&a.Runtime, &dk, &a.PortOff, &a.ActiveN, &a.ActiveRelease, &a.Node, &a.Project, &a.Edge, &a.ClonedFrom)
	a.AutoDeploy = auto != 0
	if dk != "" {
		_ = json.Unmarshal([]byte(dk), &a.Docker) // a damaged value just means an empty spec
	}
	if as != "" {
		_ = json.Unmarshal([]byte(as), &a.AutoScale) // a damaged value just means autoscaling off
	}
	if web != "" {
		_ = json.Unmarshal([]byte(web), &a.Web) // a damaged value just means no extra options
	}
	if scaled > 0 {
		a.ScaledAt = time.Unix(scaled, 0)
	}
	if a.Replicas < 1 {
		a.Replicas = 1
	}
	if last > 0 {
		a.LastDeploy = time.Unix(last, 0)
	}
	return a, err
}

func (s *Store) List() []App {
	rows, err := s.db.Query(`SELECT ` + appCols + ` FROM apps ORDER BY name`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var apps []App
	for rows.Next() {
		if a, err := scanApp(rows); err == nil {
			apps = append(apps, a)
		}
	}
	return apps
}

func (s *Store) Get(name string) (App, bool) {
	a, err := scanApp(s.db.QueryRow(`SELECT `+appCols+` FROM apps WHERE name = ?`, name))
	return a, err == nil
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

// validateAppEdge validates Edge for Create/UpdateConfig: a clone on another server may inherit
// EdgeNode before it receives a domain upon promotion.
func validateAppEdge(edge, nodeName, domain, clonedFrom string) error {
	if edge == EdgeNode && clonedFrom != "" && nodeName != "" && domain == "" {
		return nil
	}
	return ValidateEdge(edge, nodeName, domain)
}

// Create inserts a new app; ErrExists if the name or domain is already taken.
func (s *Store) Create(a App) error {
	if err := validateAppEdge(a.Edge, a.Node, a.Domain, a.ClonedFrom); err != nil {
		return err
	}
	var taken int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM databases WHERE name = ?`, a.Name).Scan(&taken); err == nil && taken > 0 {
		return ErrExists // apps and databases share one namespace (variable references use the name)
	}
	if err := projectExists(s.db, a.Project); err != nil {
		return err
	}
	_, err := s.db.Exec(`INSERT INTO apps (name, repo, branch, build_cmd, start_cmd, port, domain, auto_deploy, env, replicas, memory_mb, cpu_percent, rate_limit, autoscale, root_dir, watch_paths, runtime, docker, status, created_at, node, project, edge, cloned_from)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		a.Name, a.Repo, a.Branch, a.BuildCmd, a.StartCmd, a.Port, a.Domain, b2i(a.AutoDeploy), a.Env, max(a.Replicas, 1), a.MemoryMB, a.CPUPercent, a.RateLimit, a.autoscaleJSON(), a.RootDir, a.WatchPaths, a.Runtime, a.dockerJSON(), StatusIdle, time.Now().Unix(), a.Node, a.Project, a.Edge, a.ClonedFrom)
	if isConstraint(err) {
		return ErrExists
	}
	return err
}

// TransferDomain atomically moves the main domain and extra domains from srcName to dstName
// inside one transaction (required because apps.domain has a UNIQUE index). If srcName used
// EdgeNode, its edge is reset to "" because it no longer owns a domain.
func (s *Store) TransferDomain(srcName, dstName string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	src, err := scanApp(tx.QueryRow(`SELECT `+appCols+` FROM apps WHERE name = ?`, srcName))
	if err != nil {
		return ErrNotFound
	}
	dst, err := scanApp(tx.QueryRow(`SELECT `+appCols+` FROM apps WHERE name = ?`, dstName))
	if err != nil {
		return ErrNotFound
	}
	if src.Domain == "" {
		return errors.New("a aplicação de origem não tem domínio configurado")
	}

	movedDomain := src.Domain
	movedExtras := src.Web.Domains

	srcWeb := src.Web
	srcWeb.Domains = nil
	srcEdge := src.Edge
	if srcEdge == EdgeNode {
		srcEdge = ""
	}
	dstWeb := dst.Web
	dstWeb.Domains = movedExtras

	if _, err := tx.Exec(`UPDATE apps SET domain = '', web = ?, edge = ? WHERE name = ?`, srcWeb.json(), srcEdge, srcName); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE apps SET domain = ?, web = ? WHERE name = ?`, movedDomain, dstWeb.json(), dstName); err != nil {
		if isConstraint(err) {
			return ErrExists
		}
		return err
	}
	return tx.Commit()
}

// SetNode moves an app to another server in the database only. UpdateConfig never touches the
// server: an edit that forgets the field must not move an app. A published app changes server
// through deploy.Move, which deploys on the destination before it calls this. Moving an app back
// to the panel server clears Edge because EdgeNode only applies to remote servers.
func (s *Store) SetNode(name, node string) error {
	var (
		res sql.Result
		err error
	)
	if node == "" {
		res, err = s.db.Exec(`UPDATE apps SET node = '', edge = '' WHERE name = ?`, name)
	} else {
		res, err = s.db.Exec(`UPDATE apps SET node = ? WHERE name = ?`, node, name)
	}
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// UpdateConfig changes an app's settings without touching its deploy status, its runtime, its
// server (SetNode), its project (SetAppProject) or the state of its live containers (port_off,
// active_n, active_release).
func (s *Store) UpdateConfig(a App) error {
	curNode, curCloned := a.Node, a.ClonedFrom
	if err := s.db.QueryRow(`SELECT node, cloned_from FROM apps WHERE name = ?`, a.Name).Scan(&curNode, &curCloned); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if err := validateAppEdge(a.Edge, curNode, a.Domain, curCloned); err != nil {
		return err
	}
	_, err := s.db.Exec(`UPDATE apps SET repo=?, branch=?, build_cmd=?, start_cmd=?, port=?, domain=?, auto_deploy=?, env=?, replicas=?, memory_mb=?, cpu_percent=?, rate_limit=?, autoscale=?, root_dir=?, watch_paths=?, docker=?, edge=? WHERE name=?`,
		a.Repo, a.Branch, a.BuildCmd, a.StartCmd, a.Port, a.Domain, b2i(a.AutoDeploy), a.Env, max(a.Replicas, 1), a.MemoryMB, a.CPUPercent, a.RateLimit, a.autoscaleJSON(), a.RootDir, a.WatchPaths, a.dockerJSON(), a.Edge, a.Name)
	if isConstraint(err) {
		return ErrExists
	}
	return err
}

// SetScaled records a change of the instance count made by the autoscaler (or an attempt at one,
// which also starts the cooldown). UpdateConfig never touches the timestamp.
func (s *Store) SetScaled(name string, replicas int, at time.Time) error {
	_, err := s.db.Exec(`UPDATE apps SET replicas = ?, scale_at = ? WHERE name = ?`, max(replicas, 1), at.Unix(), name)
	return err
}

func (s *Store) Delete(name string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := s.deleteTargetPoints(tx, "app:"+name); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM metrics WHERE app = ?`, name); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM mounts WHERE app = ?`, name); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM releases WHERE app = ?`, name); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM job_runs WHERE job IN (SELECT id FROM jobs WHERE app = ?)`, name); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM jobs WHERE app = ?`, name); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM lb_members WHERE app = ?`, name); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM lb_groups WHERE domain NOT IN (SELECT DISTINCT domain FROM lb_members)`); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM apps WHERE name = ?`, name); err != nil {
		return err
	}
	return tx.Commit()
}

// BeginDeploy atomically marks the app as deploying; false if missing or already deploying.
func (s *Store) BeginDeploy(name string) (App, bool) {
	res, err := s.db.Exec(`UPDATE apps SET status = ? WHERE name = ? AND status != ?`, StatusDeploying, name, StatusDeploying)
	if err != nil {
		return App{}, false
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return App{}, false
	}
	return s.Get(name)
}

func (s *Store) FinishDeploy(name string, ok bool) {
	st := StatusFailed
	if ok {
		st = StatusDeployed
	}
	_, _ = s.db.Exec(`UPDATE apps SET status = ?, last_deploy = ? WHERE name = ?`, st, time.Now().Unix(), name)
}

// DomainOwner returns the app using domain, as its main domain or as one of its extra domains.
func (s *Store) DomainOwner(domain string) (string, bool) {
	for _, a := range s.List() {
		if a.Domain == domain || a.Web.HasDomain(domain) {
			return a.Name, true
		}
	}
	return "", false
}

func (s *Store) CountApps() int {
	var n int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM apps`).Scan(&n)
	return n
}

func isConstraint(err error) bool {
	return err != nil && strings.Contains(err.Error(), "constraint failed")
}

// ImportLegacy loads apps from the pre-SQLite apps.json (once), then renames it.
func (s *Store) ImportLegacy(path string) error {
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) || s.CountApps() > 0 {
		return nil
	}
	if err != nil {
		return err
	}
	var list []struct {
		Name       string `json:"name"`
		Repo       string `json:"repo"`
		Branch     string `json:"branch"`
		BuildCmd   string `json:"build_cmd"`
		StartCmd   string `json:"start_cmd"`
		Port       int    `json:"port"`
		Domain     string `json:"domain"`
		AutoDeploy bool   `json:"auto_deploy"`
		Env        string `json:"env"`
	}
	if err := json.Unmarshal(b, &list); err != nil {
		return err
	}
	for _, l := range list {
		a := App{Name: l.Name, Repo: l.Repo, Branch: l.Branch, BuildCmd: l.BuildCmd, StartCmd: l.StartCmd,
			Port: l.Port, Domain: l.Domain, AutoDeploy: l.AutoDeploy, Env: l.Env}
		if err := s.Create(a); err != nil {
			return err
		}
	}
	return os.Rename(path, path+".migrated")
}

// Point is one monitoring sample: CPU in percent of one core, memory in bytes.
type Point struct {
	TS  int64   `json:"ts"`
	CPU float64 `json:"cpu"`
	Mem int64   `json:"mem"`
}

func (s *Store) InsertMetrics(app string, pts []Point) error {
	if len(pts) == 0 {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, p := range pts {
		if _, err := tx.Exec(`INSERT OR REPLACE INTO metrics (app, ts, cpu, mem) VALUES (?, ?, ?, ?)`, app, p.TS, p.CPU, p.Mem); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Metrics returns samples since `since`, averaged (CPU) / maxed (memory) into buckets of `bucket` seconds.
func (s *Store) Metrics(app string, since time.Time, bucket int64) []Point {
	if bucket < 1 {
		bucket = 1
	}
	rows, err := s.db.Query(`SELECT (ts / ?) * ?, AVG(cpu), MAX(mem) FROM metrics
		WHERE app = ? AND ts >= ? GROUP BY ts / ? ORDER BY 1`, bucket, bucket, app, since.Unix(), bucket)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var pts []Point
	for rows.Next() {
		var p Point
		if rows.Scan(&p.TS, &p.CPU, &p.Mem) == nil {
			pts = append(pts, p)
		}
	}
	return pts
}

// LatestMetrics returns each app's newest sample taken at or after `since`.
func (s *Store) LatestMetrics(since time.Time) map[string]Point {
	out := map[string]Point{}
	rows, err := s.db.Query(`SELECT m.app, m.ts, m.cpu, m.mem FROM metrics m
		JOIN (SELECT app, MAX(ts) AS ts FROM metrics WHERE ts >= ? GROUP BY app) l ON l.app = m.app AND l.ts = m.ts`, since.Unix())
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var app string
		var p Point
		if rows.Scan(&app, &p.TS, &p.CPU, &p.Mem) == nil {
			out[app] = p
		}
	}
	return out
}

func (s *Store) PruneMetrics(before time.Time) {
	_, _ = s.db.Exec(`DELETE FROM metrics WHERE ts < ?`, before.Unix())
}

// ---- settings ----

func (s *Store) LoadSettings() (settings.Settings, error) {
	set := settings.Default()
	rows, err := s.db.Query(`SELECT key, value FROM settings`)
	if err != nil {
		return set, err
	}
	defer rows.Close()
	f := set.Fields()
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return set, err
		}
		if p, ok := f[k]; ok {
			*p = v
		}
	}
	return set, rows.Err()
}

// SaveSettings writes all settings atomically.
func (s *Store) SaveSettings(set settings.Settings) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for k, p := range set.Fields() {
		if _, err := tx.Exec(`INSERT INTO settings (key, value) VALUES (?, ?)
			ON CONFLICT(key) DO UPDATE SET value = excluded.value`, k, *p); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// SetKind records the detected project type of an app.
func (s *Store) SetKind(name, kind string) {
	_, _ = s.db.Exec(`UPDATE apps SET kind = ? WHERE name = ?`, kind, name)
}

// ---- databases (managed database instances) ----

// Database statuses.
const (
	DBProvisioning = "provisioning"
	DBReady        = "ready"
	DBFailed       = "failed"
)

// Database is a managed database instance (PostgreSQL, MySQL/MariaDB, MongoDB or Redis).
type Database struct {
	Name           string
	Kind           string
	Port           int
	Username       string
	Password       string
	DBName         string
	Public         bool // listens on all interfaces instead of loopback only
	Status         string
	BackupSchedule string // off | daily | weekly
	CreatedAt      time.Time
	Runtime        string // RuntimeSystemd ("") or RuntimeDocker
	Image          string // docker databases: the image the container runs
	// Node is the server the database runs on; "" is the panel's own (the only one supported yet).
	Node string
	// Users are the extra accounts (dbaccess.go); filled by ListDatabases and GetDatabase.
	Users []DBUser
	// PoolPort is the port of the PgBouncer in front of it, 0 when there is none. Not a column of
	// databases: the store fills it from db_pool (dbextras.go).
	PoolPort int
	// Version is the engine version picked at creation (PostgreSQL major, "valkey"/"redis" for the
	// Redis family, an image tag for other containers); "" is the one the system already had.
	Version string
	// Extensions is the comma-separated list of PostgreSQL extensions turned on (dbengine.Extensions).
	Extensions string
	// MemoryMB and CPUPercent limit the database (0 = no limit), like the same fields of an app.
	MemoryMB, CPUPercent int
	// Project is the project the database belongs to ("" = none). CreateDatabase stores it;
	// afterwards only SetDatabaseProject changes it.
	Project string
}

const dbCols = `name, kind, port, username, password, dbname, public, status, backup_schedule, created_at, runtime, image, node, version, extensions, memory_mb, cpu_percent, project`

func scanDB(r rowScanner) (Database, error) {
	var d Database
	var pub, created int64
	err := r.Scan(&d.Name, &d.Kind, &d.Port, &d.Username, &d.Password, &d.DBName, &pub, &d.Status, &d.BackupSchedule, &created, &d.Runtime, &d.Image, &d.Node, &d.Version, &d.Extensions, &d.MemoryMB, &d.CPUPercent, &d.Project)
	d.Public = pub != 0
	d.CreatedAt = time.Unix(created, 0)
	return d, err
}

// CreateDatabase inserts a database; ErrExists when the name is taken (by a database or an app).
func (s *Store) CreateDatabase(d Database) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var n int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM apps WHERE name = ?`, d.Name).Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return ErrExists
	}
	if err := projectExists(tx, d.Project); err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT INTO databases (`+dbCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		d.Name, d.Kind, d.Port, d.Username, d.Password, d.DBName, b2i(d.Public), DBProvisioning, "off", time.Now().Unix(), d.Runtime, d.Image, d.Node, d.Version, d.Extensions, d.MemoryMB, d.CPUPercent, d.Project)
	if isConstraint(err) {
		return ErrExists
	}
	if err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) ListDatabases() []Database {
	rows, err := s.db.Query(`SELECT ` + dbCols + ` FROM databases ORDER BY name`)
	if err != nil {
		return nil
	}
	var out []Database
	for rows.Next() {
		if d, err := scanDB(rows); err == nil {
			out = append(out, d)
		}
	}
	rows.Close() // one connection: the accounts and pools are read after the rows are done
	users := s.allDBUsers()
	for i := range out {
		out[i].Users = users[out[i].Name]
	}
	s.fillPools(out)
	return out
}

func (s *Store) GetDatabase(name string) (Database, bool) {
	d, err := scanDB(s.db.QueryRow(`SELECT `+dbCols+` FROM databases WHERE name = ?`, name))
	if err == nil {
		d.Users = s.DBUsers(name)
		ds := []Database{d}
		s.fillPools(ds)
		d = ds[0]
	}
	return d, err == nil
}

func (s *Store) SetDatabaseStatus(name, status string) {
	_, _ = s.db.Exec(`UPDATE databases SET status = ? WHERE name = ?`, status, name)
}

func (s *Store) SetDatabasePassword(name, password string) error {
	_, err := s.db.Exec(`UPDATE databases SET password = ? WHERE name = ?`, password, name)
	return err
}

func (s *Store) SetDatabasePublic(name string, public bool) error {
	_, err := s.db.Exec(`UPDATE databases SET public = ? WHERE name = ?`, b2i(public), name)
	return err
}

func (s *Store) SetDatabaseSchedule(name, schedule string) error {
	_, err := s.db.Exec(`UPDATE databases SET backup_schedule = ? WHERE name = ?`, schedule, name)
	return err
}

// DeleteDatabase removes the database record and its monitoring samples.
func (s *Store) DeleteDatabase(name string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := s.deleteTargetPoints(tx, "db:"+name); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM metrics WHERE app = ?`, "db:"+name); err != nil {
		return err
	}
	for _, t := range []string{"db_users", "db_access"} {
		if _, err := tx.Exec(`DELETE FROM `+t+` WHERE db = ?`, name); err != nil {
			return err
		}
	}
	for _, t := range []string{"db_pool", "db_pitr"} {
		if _, err := tx.Exec(`DELETE FROM `+t+` WHERE name = ?`, name); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`DELETE FROM databases WHERE name = ?`, name); err != nil {
		return err
	}
	return tx.Commit()
}

// UsedPorts returns every port of the panel's own server reserved by an app (all its instance
// slots, plus a live block that lies outside them) or a database.
func (s *Store) UsedPorts() map[int]bool { return s.UsedPortsOn("") }

// UsedPortsOn is UsedPorts for the server called node ("" = the panel's): ports are per machine,
// so an app on another server never blocks a port here, and the other way round.
func (s *Store) UsedPortsOn(node string) map[int]bool {
	used := map[int]bool{}
	for _, a := range s.List() {
		if a.Node != node {
			continue
		}
		for _, r := range a.ReservedRanges() {
			for p := r[0]; p <= r[1]; p++ {
				used[p] = true
			}
		}
		for _, pub := range a.Docker.Publish {
			used[pub.Host] = true
		}
	}
	rows, err := s.db.Query(`SELECT port FROM databases WHERE node = ?`, node)
	if err != nil {
		return used
	}
	defer rows.Close()
	for rows.Next() {
		var p int
		if rows.Scan(&p) == nil {
			used[p] = true
		}
	}
	rows.Close() // one connection
	for _, p := range s.poolPortsOn(node) {
		used[p] = true
	}
	return used
}

// ---- activity feed ----

// Event is one entry of the activity feed.
type Event struct {
	TS       time.Time `json:"ts"`
	Kind     string    `json:"kind"` // deploy, database, backup, app
	Resource string    `json:"resource"`
	Message  string    `json:"message"`
	Topic    string    `json:"topic,omitempty"` // what a notification channel subscribes to (deploy_ok, backup_fail, ...); "" = feed only
	Level    string    `json:"level,omitempty"` // info | warn | error
}

// Event topics, the vocabulary notification channels subscribe to.
const (
	TopicDeployOK   = "deploy_ok"
	TopicDeployFail = "deploy_fail"
	TopicRollback   = "rollback"
	TopicBackupFail = "backup_fail"
	TopicBackupOK   = "backup_ok"
	TopicUnhealthy  = "unhealthy"
	TopicOOM        = "oom"
	TopicCrash      = "crash"
	TopicJobFail    = "job_fail"
	TopicDiskLow    = "disk_low"
)

// subQueue is how many events a subscriber may have waiting before new ones are dropped for it.
const subQueue = 256

// AddEvent appends to the activity feed (keeping the latest 500). It is AddEventT without a topic.
func (s *Store) AddEvent(kind, resource, message string) {
	s.AddEventT("", "", kind, resource, message)
}

// AddEventT is AddEvent with a topic and a level. After the insert every subscriber gets the
// event on its own queue: a slow subscriber never blocks the caller, it only misses events once
// its queue is full.
func (s *Store) AddEventT(topic, level, kind, resource, message string) {
	now := time.Now()
	_, _ = s.db.Exec(`INSERT INTO events (ts, kind, resource, message, topic, level) VALUES (?, ?, ?, ?, ?, ?)`, now.Unix(), kind, resource, message, topic, level)
	_, _ = s.db.Exec(`DELETE FROM events WHERE id <= (SELECT MAX(id) FROM events) - 500`)
	ev := Event{TS: now, Kind: kind, Resource: resource, Message: message, Topic: topic, Level: level}
	s.subMu.RLock()
	defer s.subMu.RUnlock()
	if s.closed {
		return
	}
	for _, c := range s.subs {
		select {
		case c <- ev:
		default:
		}
	}
}

// Subscribe registers fn to be called, in order and on its own goroutine, for every event added
// from now on. A panic in fn is recovered and does not stop later events. The goroutine ends when
// the store is closed.
func (s *Store) Subscribe(fn func(Event)) {
	c := make(chan Event, subQueue)
	s.subMu.Lock()
	if s.closed {
		s.subMu.Unlock()
		return
	}
	s.subs = append(s.subs, c)
	s.subMu.Unlock()
	go func() {
		for ev := range c {
			func() {
				defer func() { _ = recover() }() // a subscriber must not take the panel down
				fn(ev)
			}()
		}
	}()
}

// Events returns the newest events first.
func (s *Store) Events(limit int) []Event {
	rows, err := s.db.Query(`SELECT ts, kind, resource, message, topic, level FROM events ORDER BY id DESC LIMIT ?`, limit)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []Event
	for rows.Next() {
		var e Event
		var ts int64
		if rows.Scan(&ts, &e.Kind, &e.Resource, &e.Message, &e.Topic, &e.Level) == nil {
			e.TS = time.Unix(ts, 0)
			out = append(out, e)
		}
	}
	return out
}

// WatchLines is WatchPaths split into its patterns, in order.
func (a App) WatchLines() []string {
	var out []string
	for _, l := range strings.Split(a.WatchPaths, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, l)
		}
	}
	return out
}
