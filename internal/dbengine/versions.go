package dbengine

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/viniciusdev772/br_panel/internal/docker"
	"github.com/viniciusdev772/br_panel/internal/node"
	"github.com/viniciusdev772/br_panel/internal/store"
)

// Engine versions. A database records the version it was created with (store.Database.Version) and
// keeps it: moving a database to a newer major is a dump/restore job left for later, so the choice
// is final. What each field means per engine:
//
//   - PostgreSQL: the major ("18"). Native databases run /usr/lib/postgresql/<major>/bin from the
//     PGDG packages (several majors live side by side); containers run postgres:<major>.
//   - Redis family: "valkey" or "redis". Valkey (BSD-3, compatible with Redis clients, same
//     REDIS_URL) is the default whenever it is available.
//   - MariaDB/MySQL and MongoDB: an image tag in containers; natively there is a single version (the
//     distribution's, or the vendor repository's newest), so the field stays empty.
//
// A database created before this existed has "" and keeps the version the system already had.

// Redis family variants.
const (
	VariantValkey = "valkey"
	VariantRedis  = "redis"
)

// VersionOption is one entry of the version picker.
type VersionOption struct {
	Value    string `json:"value"`
	Label    string `json:"label"`
	Default  bool   `json:"default,omitempty"`
	EOL      string `json:"eol,omitempty"`       // end-of-life date (YYYY-MM-DD) when known
	EOLState string `json:"eol_state,omitempty"` // "ended" or "soon"
}

// VersionOptions lists the versions a new database of kind k can be created with, newest first and
// the recommended one marked. runtime is "systemd" or "docker".
func VersionOptions(k Kind, runtime string, now time.Time) []VersionOption {
	var out []VersionOption
	add := func(value, label string, def bool) {
		eol := EOLFor(k, value, now)
		out = append(out, VersionOption{Value: value, Label: label, Default: def, EOL: eol.Date, EOLState: eol.State})
	}
	switch k {
	case Postgres:
		for i, v := range node.PGMajors {
			add(v, "PostgreSQL "+v, i == 0)
		}
	case Redis:
		add(VariantValkey, "Redis (Valkey)", true)
		add(VariantRedis, "Redis", false)
	case MySQL:
		if runtime == store.RuntimeDocker {
			add("11.8", "MariaDB 11.8", true)
			add("11.4", "MariaDB 11.4", false)
			add("10.11", "MariaDB 10.11", false)
			add("10.6", "MariaDB 10.6", false)
		}
	case MongoDB:
		if runtime == store.RuntimeDocker {
			add("8", "MongoDB 8", true)
			add("7", "MongoDB 7", false)
			add("6", "MongoDB 6", false)
		}
	}
	return out
}

// DefaultVersion is the recommended version ("" when the engine has no choice).
func DefaultVersion(k Kind, runtime string) string {
	for _, o := range VersionOptions(k, runtime, time.Time{}) {
		if o.Default {
			return o.Value
		}
	}
	return ""
}

// NormalizeVersion validates the version typed for a new database and fills the default. Native
// databases accept only the listed versions; containers also accept any plain image tag (16.4),
// which never reaches a shell: DockerImage checks it again.
func NormalizeVersion(k Kind, runtime, v string) (string, error) {
	v = strings.TrimSpace(v)
	opts := VersionOptions(k, runtime, time.Time{})
	if runtime != store.RuntimeDocker {
		if len(opts) == 0 {
			if v != "" {
				return "", errors.New("a versão só vale para bancos em contêiner Docker (neste motor, a versão instalada no servidor é usada)")
			}
			return "", nil
		}
		if v == "" {
			if k == Redis { // valkey or redis depends on what the server offers
				return "", nil
			}
			return DefaultVersion(k, runtime), nil
		}
		for _, o := range opts {
			if o.Value == v {
				return v, nil
			}
		}
		return "", fmt.Errorf("versão inválida: %q (use %s)", v, joinValues(opts))
	}
	if v == "" {
		return DefaultVersion(k, runtime), nil
	}
	if !versionTagRe.MatchString(v) {
		return "", fmt.Errorf("versão inválida: %q (use algo como 17 ou 7.4)", v)
	}
	return v, nil
}

func joinValues(opts []VersionOption) string {
	var v []string
	for _, o := range opts {
		v = append(v, o.Value)
	}
	return strings.Join(v, ", ")
}

// packagesFor lists the packages that provide a database of kind k and version (native runtime).
func packagesFor(k Kind, version string) []string {
	switch {
	case k == Postgres && version != "":
		return []string{"postgresql-" + version}
	case k == Redis && version == VariantValkey:
		return []string{"valkey-server"}
	}
	sp, _ := SpecOf(k)
	return sp.Packages
}

// ---- locating the programs of a version ----

// versioned is implemented by engines whose programs depend on the version of a database.
type versioned interface {
	locateVersion(f finder, version string) (any, error)
}

// locateFor finds the programs of database d on the server f looks at.
func locateFor(e engine, f finder, d store.Database) (any, error) {
	if v, ok := e.(versioned); ok && d.Version != "" {
		return v.locateVersion(f, d.Version)
	}
	return e.locateOn(f)
}

var majorRe = regexp.MustCompile(`^[0-9]{1,2}$`)

// locateVersion finds one PostgreSQL major: /usr/lib/postgresql/<major>/bin only, so a newer
// install next to it can never start an older data directory.
func (pgEngine) locateVersion(f finder, version string) (any, error) {
	if !majorRe.MatchString(version) {
		return pgBins{}, fmt.Errorf("versão do PostgreSQL inválida: %q", version)
	}
	b := pgBins{dir: pgLibDir + "/" + version + "/bin"}
	return b, missingList(map[string]string{
		"postgres": f.which(nil, b.tool("postgres")), "initdb": f.which(nil, b.tool("initdb")),
		"psql": f.which(nil, b.tool("psql")), "pg_dump": f.which(nil, b.tool("pg_dump")), "pg_restore": f.which(nil, b.tool("pg_restore")),
	})
}

// locateVersion picks the Valkey or the Redis programs.
func (redisEngine) locateVersion(f finder, version string) (any, error) {
	switch version {
	case VariantValkey:
		b := redisBins{server: f.which([]string{"/usr/local/bin"}, "valkey-server"), cli: f.which([]string{"/usr/local/bin"}, "valkey-cli")}
		return b, missingList(map[string]string{"valkey-server": b.server, "valkey-cli": b.cli})
	case VariantRedis:
		b := redisBins{server: f.which([]string{"/usr/local/bin"}, "redis-server"), cli: f.which([]string{"/usr/local/bin"}, "redis-cli")}
		return b, missingList(map[string]string{"redis-server": b.server, "redis-cli": b.cli})
	}
	return redisBins{}, fmt.Errorf("versão do Redis inválida: %q", version)
}

// VersionInstalled tells whether the programs of kind k at version are on this server.
func (m *Manager) VersionInstalled(k Kind, version string) bool {
	e, err := engineOf(k)
	if err != nil {
		return false
	}
	_, err = locateFor(e, localFinder{}, store.Database{Version: version})
	return err == nil
}

// resolveVersion fills the version of a PostgreSQL database that predates the field from its data
// directory (PG_VERSION) and remembers it, so a newer major installed later never takes over.
func (m *Manager) resolveVersion(d store.Database) store.Database {
	if d.Version != "" || Kind(d.Kind) != Postgres || isDockerDB(d) {
		return d
	}
	inst := m.Instance(d)
	raw, err := m.runnerFor(inst).readFile(filepath.Join(inst.DataDir(), "PG_VERSION"))
	if err != nil {
		return d
	}
	major := strings.TrimSpace(string(raw))
	if !majorRe.MatchString(major) {
		return d
	}
	d.Version = major
	_ = m.Store.SetDatabaseVersion(d.Name, major)
	return d
}

// ---- the Redis family ----

// ValkeyAvailable tells whether Valkey is installed on the server (nodeName "" is this one) or the
// server's package sources offer it.
func (m *Manager) ValkeyAvailable(ctx context.Context, nodeName string) bool {
	if nodeName == "" || nodeName == node.LocalName {
		return m.valkeyLocal.get(ctx)
	}
	srv := m.Servers
	if srv == nil || srv(nodeName) == nil {
		return false
	}
	r := runner{runUser: m.Settings().DBUser, rn: srv(nodeName), rdir: m.DBRoot()}
	return valkeyOn(ctx, r)
}

// valkeyCache remembers the answer of valkeyOnLocal for a while: the apt probe takes about a second
// and the "create a database" screen asks on every load. What the package sources offer changes
// rarely; a wrong answer at worst offers Redis instead of Valkey, or fails creation with a message.
type valkeyCache struct {
	mu sync.Mutex
	at time.Time
	ok bool
}

const valkeyCacheFor = 10 * time.Minute

func (c *valkeyCache) get(ctx context.Context) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.at.IsZero() || time.Since(c.at) > valkeyCacheFor {
		c.ok, c.at = valkeyOnLocal(ctx), time.Now()
	}
	return c.ok
}

// valkeyOnLocal looks on this server; the apt probe is a variable only for the tests.
var valkeyOnLocal = func(ctx context.Context) bool {
	if which(nil, "valkey-server") != "" {
		return true
	}
	return aptOffers(ctx, "valkey-server")
}

// valkeyOn is the same probe through a server's agent (a fixed script, no input in it).
func valkeyOn(ctx context.Context, r runner) bool {
	cctx, cancel := context.WithTimeout(ctx, lookTimeout)
	defer cancel()
	_, err := r.sh(cctx, nil, `command -v valkey-server >/dev/null 2>&1 || apt-cache show --no-all-versions valkey-server >/dev/null 2>&1`)
	return err == nil
}

// resolveRedisVariant decides "valkey or redis" for a database created without a choice.
func (m *Manager) resolveRedisVariant(ctx context.Context, nodeName string) string {
	if m.ValkeyAvailable(ctx, nodeName) {
		return VariantValkey
	}
	return VariantRedis
}

// ---- creation plan ----

// planCreate validates the version and extensions of a new database and returns what the record
// stores. nodeName is "" for this server.
func (m *Manager) planCreate(k Kind, runtime, nodeName string, o CreateOpts) (version, extensions string, err error) {
	if runtime == "" {
		runtime = "systemd"
	}
	exts, err := ParseExtensions(o.Extensions)
	if err != nil {
		return "", "", err
	}
	if len(exts) > 0 && k != Postgres {
		return "", "", errors.New("extensões só existem no PostgreSQL")
	}
	if version, err = NormalizeVersion(k, runtime, o.Version); err != nil {
		return "", "", err
	}
	if k == Redis && runtime != store.RuntimeDocker {
		ctx, cancel := context.WithTimeout(context.Background(), 2*lookTimeout)
		defer cancel()
		switch {
		case version == "" && nodeName == "": // this server: decided now; another one decides while provisioning
			version = m.resolveRedisVariant(ctx, "")
		case version == VariantValkey && nodeName == "" && !m.ValkeyAvailable(ctx, ""):
			return "", "", errors.New("o Valkey não está nos pacotes deste servidor; escolha \"Redis\"")
		}
	}
	return version, strings.Join(exts, ","), nil
}

// provisionVersion settles the Redis family of a database created on another server (it needs the
// server's package sources) before the programs are looked up. A choice the user made stays: it
// only fails when the server cannot deliver it.
func (m *Manager) provisionVersion(ctx context.Context, inst Instance) (Instance, error) {
	if Kind(inst.Kind) != Redis || isDockerDB(inst.Database) || !inst.Remote() {
		return inst, nil
	}
	switch inst.Version {
	case "":
		inst.Version = m.resolveRedisVariant(ctx, inst.Node)
	case VariantValkey:
		if !m.ValkeyAvailable(ctx, inst.Node) {
			return inst, fmt.Errorf("o Valkey não está nos pacotes do servidor %s; crie o banco como Redis", inst.Node)
		}
		return inst, nil
	default:
		return inst, nil
	}
	if err := m.Store.SetDatabaseVersion(inst.Name, inst.Version); err != nil {
		return inst, err
	}
	return inst, nil
}

// ---- what the screens show ----

// EngineVersion is the version to show and to check against the end-of-life table: the image tag of
// a container, the recorded version of a native database, or what is installed on this server.
func (m *Manager) EngineVersion(d store.Database) string {
	switch {
	case isDockerDB(d):
		return imageVersion(d.Image)
	case Kind(d.Kind) == Postgres:
		if d = m.resolveVersion(d); d.Version != "" {
			return d.Version
		}
	}
	if d.Node != "" {
		return ""
	}
	return m.Version(Kind(d.Kind))
}

// imageVersion takes the tag of an image reference without a variant suffix ("postgres:17" ->
// "17", "redis:7-alpine" -> "7", "valkey/valkey:8-alpine" -> "8").
func imageVersion(image string) string {
	i := strings.LastIndex(image, ":")
	if i < 0 || strings.Contains(image[i:], "/") {
		return ""
	}
	tag := image[i+1:]
	if strings.HasPrefix(image, "pgvector/") { // pgvector/pgvector:pg17
		tag = strings.TrimPrefix(tag, "pg")
	}
	if j := strings.IndexByte(tag, '-'); j > 0 {
		tag = tag[:j]
	}
	return tag
}

// Engine is what the API shows about the engine behind a database: variant label, version and end
// of life.
type Engine struct {
	Label   string `json:"label"`   // "PostgreSQL 18", "Redis (Valkey)"
	Version string `json:"version"` // as installed/recorded
	EOLInfo
}

// DescribeEngine returns the engine view of a database at now.
func (m *Manager) DescribeEngine(d store.Database, now time.Time) Engine {
	sp, _ := SpecOf(Kind(d.Kind))
	v := m.EngineVersion(d)
	e := Engine{Label: sp.Label, Version: v}
	if Kind(d.Kind) == Redis {
		if d.Version == VariantValkey || strings.HasPrefix(d.Image, "valkey/") {
			e.Label = "Redis (Valkey)"
		}
	}
	e.EOLInfo = EOLFor(Kind(d.Kind), v, now)
	return e
}

// valkeyTag is the Valkey image line the panel runs (the 8 series, Alpine like the Redis image).
const valkeyTag = "8-alpine"

// valkeyVariant adapts the Redis container description to the Valkey image: same configuration
// file, port and protocol, different program names and account.
func valkeyVariant(k dockerKind, inst Instance) dockerKind {
	if Kind(inst.Kind) != Redis || !strings.HasPrefix(inst.Image, "valkey/") {
		return k
	}
	k.runAs = "valkey"
	k.bins = redisBins{server: "valkey-server", cli: "valkey-cli"}
	k.cmd = func(Instance) []string { return []string{"valkey-server", "/conf/redis.conf"} }
	if rc := k.remoteCmd; rc != nil {
		k.remoteCmd = func(i Instance) []string { return append([]string{"valkey-server"}, rc(i)[1:]...) }
	}
	k.health = func(Instance) *docker.Healthcheck {
		return &docker.Healthcheck{Test: []string{"CMD-SHELL", `valkey-cli -h 127.0.0.1 ping | grep -Eq "PONG|NOAUTH"`},
			Interval: 5 * time.Second, Timeout: 3 * time.Second, StartPeriod: 5 * time.Second, Retries: 12}
	}
	return k
}

// aptOffers reports whether the package sources of this server offer a package.
func aptOffers(ctx context.Context, name string) bool {
	return exec.CommandContext(ctx, "apt-cache", "show", "--no-all-versions", name).Run() == nil
}
