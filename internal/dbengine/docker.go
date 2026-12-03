package dbengine

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/viniciusdev772/br_panel/internal/docker"
	"github.com/viniciusdev772/br_panel/internal/store"
)

// A database "in a container" runs from its engine's official image under Docker's own restart
// policy (no systemd unit). The container sits on its own network brpanel-db-<name> (alias
// <name>) and also publishes the engine port on <BindAddr>:<Port>, so native apps, backups and
// the CLI reach it exactly as they reach a systemd database. The data, backup, conf and run
// folders are the same <data>/databases/<name>/ tree the systemd databases use.

// DockerContainerName is the container of a Docker database.
func DockerContainerName(db string) string { return "brpaneldb-" + db }

// DockerVolName is a named volume of a Docker database on another server (what: "data" or "conf").
// The agent only deletes volumes whose name starts with brpanel.
func DockerVolName(db, what string) string { return "brpaneldb-" + db + "-" + what }

const (
	dockerProvisionWait = 180 * time.Second
	dockerStopTimeout   = 60
)

// owner is the uid:gid that owns the data inside an image.
type owner struct{ UID, GID int }

// dockerKind describes how one engine runs from its image.
type dockerKind struct {
	defaultVersion string
	image          func(version string) string
	cport          int    // the port the engine listens on inside the container
	runAs          string // account of the image that owns the data (looked up in the image)
	dataPath       string // where <db>/data is mounted
	// host is the host engine whose client logic (psql, redis-cli…) is reused inside the
	// container, and bins its "binaries": in a container the tools are simply on PATH.
	host engine
	bins any
	env  func(inst Instance) []string
	cmd  func(inst Instance) []string
	// remoteCmd replaces cmd on another server, where there is no folder to hold a config file
	// (Redis takes its settings on the command line there).
	remoteCmd func(inst Instance) []string
	// conf mounts <db>/conf read-only at /conf.
	conf bool
	// confRW mounts <db>/conf read-write at this path (MongoDB keeps /data/configdb there, which
	// would otherwise become an anonymous volume that outlives the database).
	confRW string
	// ownsAccount: the image's entrypoint creates the account and the database from its
	// environment, so there is nothing for postStart to do (MongoDB's localhost exception is
	// closed once the root user exists).
	ownsAccount bool
	health      func(inst Instance) *docker.Healthcheck
	configure   func(inst Instance, o owner) error
}

// dockerKinds lists the engines that can run in a container. MySQL runs as the official MariaDB
// image (wire-compatible, and the same flavour the panel installs on Debian/Ubuntu).
var dockerKinds = map[Kind]dockerKind{
	MySQL: {
		defaultVersion: "11.8",
		image:          func(v string) string { return "mariadb:" + v },
		cport:          3306,
		runAs:          "mysql",
		dataPath:       "/var/lib/mysql",
		host:           mysqlEngine{},
		// The image has mariadb and mariadb-dump on PATH (the mysql* names are gone from 11.x).
		bins:        mysqlBins{client: "mariadb", dump: "mariadb-dump", maria: true},
		ownsAccount: true,
		env: func(i Instance) []string {
			return []string{"MARIADB_ROOT_PASSWORD=" + i.Password, "MARIADB_ROOT_HOST=%", "MARIADB_DATABASE=" + i.DBName}
		},
		cmd: func(Instance) []string { return []string{"mariadbd", "--character-set-server=utf8mb4"} },
		health: func(Instance) *docker.Healthcheck {
			return &docker.Healthcheck{Test: []string{"CMD", "healthcheck.sh", "--connect", "--innodb_initialized"},
				Interval: 5 * time.Second, Timeout: 5 * time.Second, StartPeriod: 30 * time.Second, Retries: 12}
		},
	},
	MongoDB: {
		defaultVersion: "8",
		image:          func(v string) string { return "mongo:" + v },
		cport:          27017,
		runAs:          "mongodb",
		dataPath:       "/data/db",
		host:           mongoEngine{},
		bins:           mongoBins{server: "mongod", shell: "mongosh", dump: "mongodump", restore: "mongorestore"},
		confRW:         "/data/configdb",
		ownsAccount:    true,
		env: func(i Instance) []string {
			return []string{"MONGO_INITDB_ROOT_USERNAME=" + i.Username, "MONGO_INITDB_ROOT_PASSWORD=" + i.Password}
		},
		cmd: func(Instance) []string { return []string{"mongod", "--wiredTigerCacheSizeGB", "0.5"} },
		health: func(Instance) *docker.Healthcheck {
			// While the entrypoint initialises the data, a temporary mongod listens on the loopback
			// only; the container's own address answers only once the final server is up.
			return &docker.Healthcheck{Test: []string{"CMD-SHELL",
				`mongosh --quiet --host "$(getent hosts "$HOSTNAME" | cut -d' ' -f1)" --eval 'db.adminCommand("ping").ok' | grep -q 1`},
				Interval: 5 * time.Second, Timeout: 15 * time.Second, StartPeriod: 20 * time.Second, Retries: 12}
		},
	},
	Postgres: {
		defaultVersion: "18",
		image:          func(v string) string { return "postgres:" + v },
		cport:          5432,
		runAs:          "postgres",
		// The data dir is a subfolder (PGDATA) of the mount: the official image refuses a mount
		// point as PGDATA, and from version 18 on it moved its default.
		dataPath: "/var/lib/postgresql/data",
		host:     pgEngine{},
		bins:     pgBins{},
		env: func(i Instance) []string {
			return []string{"POSTGRES_USER=" + i.Username, "POSTGRES_PASSWORD=" + i.Password, "POSTGRES_DB=" + i.DBName, "PGDATA=/var/lib/postgresql/data/pgdata"}
		},
		cmd: func(i Instance) []string {
			if libs := preloadLibs(i); libs != "" { // pg_stat_statements loads at start
				return []string{"postgres", "-c", "shared_preload_libraries=" + libs}
			}
			return nil // the image's own command
		},
		health: func(Instance) *docker.Healthcheck {
			return &docker.Healthcheck{Test: []string{"CMD-SHELL", `pg_isready -h 127.0.0.1 -p 5432 -U "$POSTGRES_USER" -d "$POSTGRES_DB"`},
				Interval: 5 * time.Second, Timeout: 5 * time.Second, StartPeriod: 10 * time.Second, Retries: 12}
		},
	},
	Redis: {
		defaultVersion: VariantValkey,
		image: func(v string) string {
			switch v {
			case VariantValkey: // wire-compatible, BSD-licensed; same REDIS_URL and redis:// scheme
				return "valkey/valkey:" + valkeyTag
			case VariantRedis:
				return "redis:7-alpine"
			}
			if strings.Contains(v, "-") {
				return "redis:" + v
			}
			return "redis:" + v + "-alpine"
		},
		cport:    redisContainerPort,
		runAs:    "redis",
		dataPath: "/data",
		host:     redisEngine{},
		bins:     redisBins{server: "redis-server", cli: "redis-cli"},
		conf:     true,
		cmd:      func(Instance) []string { return []string{"redis-server", "/conf/redis.conf"} },
		remoteCmd: func(i Instance) []string {
			// Same settings as writeRedisDockerConf. The entrypoint steps down to the redis account
			// only when the command starts with redis-server, so no shell wrapper here.
			return []string{"redis-server", "--bind", "* -::*", "--port", fmt.Sprint(redisContainerPort), "--requirepass", i.Password,
				"--dir", "/data", "--appendonly", "no", "--save", "900 1 300 10 60 10000", "--protected-mode", "yes", "--logfile", ""}
		},
		health: func(Instance) *docker.Healthcheck {
			// With requirepass a PING answers NOAUTH, which is still a live server.
			return &docker.Healthcheck{Test: []string{"CMD-SHELL", `redis-cli -h 127.0.0.1 ping | grep -Eq "PONG|NOAUTH"`},
				Interval: 5 * time.Second, Timeout: 3 * time.Second, StartPeriod: 5 * time.Second, Retries: 12}
		},
		configure: writeRedisDockerConf,
	},
}

const redisContainerPort = 6379

// DockerKinds lists the engines available as containers.
func DockerKinds() []Kind {
	var out []Kind
	for _, s := range specs {
		if _, ok := dockerKinds[s.Kind]; ok {
			out = append(out, s.Kind)
		}
	}
	return out
}

// DockerCPort is the engine port inside the container (what another container uses).
func DockerCPort(k Kind) int { return dockerKinds[k].cport }

var versionTagRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,40}$`)

// DockerImage returns the image a new database of kind k runs ("" version = the default).
func DockerImage(k Kind, version string) (string, error) {
	dk, ok := dockerKinds[k]
	if !ok {
		return "", fmt.Errorf("%s ainda não está disponível em contêiner", k)
	}
	if version == "" {
		version = dk.defaultVersion
	}
	if !versionTagRe.MatchString(version) {
		return "", fmt.Errorf("versão inválida: %q (use algo como 17 ou 7.4)", version)
	}
	return dk.image(version), nil
}

// writeRedisDockerConf writes redis.conf (password in the file, not in argv) owned by the image's
// redis account. Inside the container redis binds every interface: only its own network and the
// loopback publish reach it.
func writeRedisDockerConf(inst Instance, o owner) error {
	conf := fmt.Sprintf(`bind * -::*
port %d
requirepass %s
dir /data
appendonly no
save 900 1 300 10 60 10000
protected-mode yes
daemonize no
supervised no
logfile ""
`, redisContainerPort, inst.Password)
	p := filepath.Join(inst.Dir, "conf", "redis.conf")
	if err := os.WriteFile(p, []byte(conf), 0o600); err != nil {
		return err
	}
	return chownIDs(p, o)
}

// chownIDs gives path to uid:gid (no-op unless root).
func chownIDs(path string, o owner) error {
	if os.Geteuid() != 0 {
		return nil
	}
	return os.Chown(path, o.UID, o.GID)
}

// parseOwner reads a numeric "uid[:gid]" (the image's Config.User); names need a lookup.
func parseOwner(user string) (owner, bool) {
	u, g, hasG := strings.Cut(user, ":")
	uid, err := strconv.Atoi(u)
	if err != nil || uid < 0 {
		return owner{}, false
	}
	gid := uid
	if hasG {
		if gid, err = strconv.Atoi(g); err != nil || gid < 0 {
			return owner{}, false
		}
	}
	return owner{uid, gid}, true
}

// resolveOwner finds the uid:gid of account in image. The image's Config.User wins when it is
// numeric; most database images leave it empty (the entrypoint drops privileges itself), so a
// throw-away container asks the image's own /etc/passwd. It is never a constant per engine:
// postgres is uid 999 on Debian and 70 on Alpine.
func resolveOwner(ctx context.Context, dk *docker.Client, image, account string, labels map[string]string, log io.Writer) (owner, error) {
	if info, err := dk.InspectImage(ctx, image); err == nil {
		if o, ok := parseOwner(info.Config.User); ok {
			return o, nil
		}
	}
	b := make([]byte, 5)
	_, _ = rand.Read(b)
	name := "brpaneldb-uid-" + hex.EncodeToString(b)
	lab := map[string]string{"brpanel.managed": "1", "brpanel.kind": "probe"}
	for k, v := range labels {
		lab[k] = v
	}
	c, err := dk.CreateContainer(ctx, docker.ContainerSpec{
		Name: name, Image: image, Entrypoint: []string{"sh", "-c"},
		Cmd:     []string{fmt.Sprintf("echo $(id -u %s):$(id -g %s)", account, account)},
		Network: "none", Labels: lab, CapDrop: []string{"ALL"}, SecurityOpt: []string{"no-new-privileges:true"},
	})
	if err != nil {
		return owner{}, fmt.Errorf("não foi possível consultar o usuário da imagem: %w", err)
	}
	defer func() {
		rctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		_ = dk.RemoveContainer(rctx, c.ID, true, false)
	}()
	if err := dk.StartContainer(ctx, c.ID); err != nil {
		return owner{}, err
	}
	wctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if _, err := dk.WaitContainer(wctx, c.ID, "not-running"); err != nil {
		return owner{}, err
	}
	lines, err := dk.Logs(ctx, c.ID, docker.LogOpts{Tail: 5})
	if err != nil {
		return owner{}, err
	}
	for _, l := range lines {
		if o, ok := parseOwner(strings.TrimSpace(l.Text)); ok {
			fmt.Fprintf(log, "usuário %s da imagem: uid %d, gid %d\n", account, o.UID, o.GID)
			return o, nil
		}
	}
	return owner{}, fmt.Errorf("a imagem %s não tem o usuário %q", image, account)
}

// containerSpec is the container of a Docker database, created hardened: every capability is
// dropped except what the official entrypoints need to chown the data and step down to their
// account, no-new-privileges, an init process, a pids limit and rotated logs.
func (m *Manager) containerSpec(inst Instance, k dockerKind) docker.ContainerSpec {
	grace := dockerStopTimeout
	pids := int64(m.Settings().DockerPidsLimitN())
	labels := map[string]string{"brpanel.managed": "1", "brpanel.kind": "db", "brpanel.db": inst.Name}
	for key, v := range m.ExtraLabels {
		labels[key] = v
	}
	var mounts []docker.Mount
	var publish []docker.PortBinding
	if inst.Remote() {
		// The agent of another server refuses bind mounts: the data lives in named volumes, the
		// engine's config in its command line, and nothing is shared with the panel's folders.
		mounts = []docker.Mount{{Type: "volume", Source: DockerVolName(inst.Name, "data"), Target: k.dataPath}}
		if k.confRW != "" {
			mounts = append(mounts, docker.Mount{Type: "volume", Source: DockerVolName(inst.Name, "conf"), Target: k.confRW})
		}
		// Loopback for the apps of that server, the private-network address for the others.
		for _, ip := range inst.BindAddrs() {
			publish = append(publish, docker.PortBinding{HostIP: ip, Public: ip == "0.0.0.0", HostPort: inst.Port, ContainerPort: k.cport})
		}
	} else {
		mounts = []docker.Mount{
			{Type: "bind", Source: inst.DataDir(), Target: k.dataPath},
			// The same absolute path inside: a backup the engine writes there is the host's file.
			{Type: "bind", Source: inst.BackupDir(), Target: inst.BackupDir()},
			{Type: "bind", Source: inst.RunDir(), Target: inst.RunDir()},
		}
		if k.conf {
			mounts = append(mounts, docker.Mount{Type: "bind", Source: filepath.Join(inst.Dir, "conf"), Target: "/conf", ReadOnly: true})
		}
		if k.confRW != "" {
			mounts = append(mounts, docker.Mount{Type: "bind", Source: filepath.Join(inst.Dir, "conf"), Target: k.confRW})
		}
		publish = []docker.PortBinding{{HostIP: inst.BindAddr(), Public: inst.Public, HostPort: inst.Port, ContainerPort: k.cport}}
	}
	spec := docker.ContainerSpec{
		Name: DockerContainerName(inst.Name), Image: inst.Image, Labels: labels,
		Publish: publish,
		Restart: "unless-stopped", StopTimeout: &grace, PidsLimit: &pids, Init: true,
		CapDrop:     []string{"ALL"},
		CapAdd:      []string{"CHOWN", "DAC_OVERRIDE", "FOWNER", "SETGID", "SETUID", "KILL", "NET_BIND_SERVICE"},
		SecurityOpt: []string{"no-new-privileges:true"},
		Mounts:      mounts, LogType: "local", LogOpts: map[string]string{"max-size": "10m", "max-file": "3"},
		Network: DBNetName(inst.Name), Aliases: []string{inst.Name},
	}
	if inst.MemoryMB > 0 {
		spec.Memory = int64(inst.MemoryMB) << 20
	}
	if inst.CPUPercent > 0 {
		spec.NanoCPUs = nanoCPUs(inst.CPUPercent)
	}
	if k.env != nil {
		spec.Env = k.env(inst)
	}
	switch {
	case inst.Remote() && k.remoteCmd != nil:
		spec.Cmd = k.remoteCmd(inst)
	case k.cmd != nil:
		spec.Cmd = k.cmd(inst)
	}
	if k.health != nil {
		spec.Healthcheck = k.health(inst)
	}
	return spec
}

// kindOf returns the container description of a database's kind.
func kindOf(inst Instance) (dockerKind, error) {
	k, ok := dockerKinds[Kind(inst.Kind)]
	if !ok {
		return dockerKind{}, fmt.Errorf("%s ainda não está disponível em contêiner", inst.Kind)
	}
	return valkeyVariant(k, inst), nil
}

// storeRuntimeDocker is a database that runs in a container.
func isDockerDB(d store.Database) bool { return d.Runtime == store.RuntimeDocker }
