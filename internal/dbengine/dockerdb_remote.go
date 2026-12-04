package dbengine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/viniciusdev772/br_panel/internal/docker"
	"github.com/viniciusdev772/br_panel/internal/node"
	"github.com/viniciusdev772/br_panel/internal/store"
	"github.com/viniciusdev772/br_panel/internal/validate"
)

// Databases in a container on another server (docs/adr/0010, 0008). The container runs in that
// server's daemon, reached through its agent (the Docker proxy of internal/agent). What differs
// from a container on the panel's own server:
//
//   - no bind mounts (the agent refuses them): the data is a named volume brpaneldb-<db>-data and
//     nothing is shared with the panel's folders;
//   - Redis takes its settings on its command line instead of a redis.conf;
//   - the port is published on loopback (apps of that server) and on the server's address in the
//     private network (everyone else), or on 0.0.0.0 with "acesso externo";
//   - backups and restores stream through docker exec: the dump program writes to stdout (or reads
//     stdin) and the panel keeps the file, as for every other database;
//   - the files the clients read (a mongosh script) are written into /tmp of the container.

// dockerFor is the Docker daemon the database's container lives in: this server's or, through the
// agent, the one of the database's server. An unreachable server is an error, never "no container".
func (m *Manager) dockerFor(d store.Database) (*docker.Client, error) {
	if d.Node == "" {
		return m.dockerClient()
	}
	if m.DockerAt != nil {
		if dk := m.DockerAt(d.Node); dk != nil {
			return dk, nil
		}
	}
	if m.Servers != nil {
		if dd, ok := m.Servers(d.Node).(node.DockerDialer); ok {
			return docker.NewWithDialer(d.Node, dd.DialAgent), nil
		}
	}
	return nil, fmt.Errorf("sem contato com o servidor %s: o Docker dele só responde com o servidor ligado ao painel", d.Node)
}

// createRemoteDocker registers a database in a container on another server and provisions it.
func (m *Manager) createRemoteDocker(name string, k Kind, o CreateOpts) (store.Database, error) {
	version, exts, err := m.planCreate(k, store.RuntimeDocker, o.Node, o)
	if err != nil {
		return store.Database{}, err
	}
	image := o.Image
	if image == "" {
		if image, err = dockerImageFor(k, version, exts); err != nil {
			return store.Database{}, err
		}
	}
	if err := validate.ImageRef(image, ""); err != nil {
		return store.Database{}, err
	}
	d := store.Database{Name: name, Kind: string(k), Username: defaultUser(k), Password: GeneratePassword(),
		DBName: defaultDB(k), Runtime: store.RuntimeDocker, Image: image, Node: o.Node, Version: version, Extensions: exts, Project: o.Project}
	dk, err := m.dockerFor(d)
	if err != nil {
		return store.Database{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := dk.Ping(ctx); err != nil {
		return store.Database{}, fmt.Errorf("o Docker do servidor %s não responde (instale-o lá, ligue o servidor e confira o agente): %w", o.Node, err)
	}
	sp, _ := SpecOf(k)
	port := m.freePortOn(o.Node, sp.BasePort)
	if port == 0 {
		return store.Database{}, errors.New("não há porta livre para o banco nesse servidor")
	}
	d.Port = port
	if err := os.MkdirAll(m.backupRoot(name), 0o700); err != nil { // the backups live here
		return d, err
	}
	if err := m.Store.CreateDatabase(d); err != nil {
		if errors.Is(err, store.ErrExists) {
			return d, errors.New("já existe uma aplicação ou banco com esse nome")
		}
		return d, err
	}
	m.record("database", name, fmt.Sprintf("Criando %s em contêiner (%s) no servidor %s", sp.Label, image, o.Node))
	go m.provision(m.Instance(d))
	return d, nil
}

// freePortOn is the first port from base that no app or database of the server uses.
func (m *Manager) freePortOn(nodeName string, base int) int {
	used := m.Store.UsedPortsOn(nodeName)
	for p := base; p < base+500; p++ {
		if !used[p] {
			return p
		}
	}
	return 0
}

// backupRoot is the panel's folder of a database's backups (also for a database elsewhere).
func (m *Manager) backupRoot(name string) string { return filepath.Join(m.DBRoot(), name, "backups") }

// remoteDockerProvision brings a database up in the daemon of another server: image, network,
// container with its named volume, then waits until it answers.
func (m *Manager) remoteDockerProvision(ctx context.Context, dk *docker.Client, inst Instance, k dockerKind, log io.Writer) error {
	if inst.BindIP == "" {
		return fmt.Errorf("o servidor %s não está na rede privada", inst.Node)
	}
	fmt.Fprintf(log, "servidor: %s (o contêiner roda lá, publicado em %s e na porta local)\n", inst.Node, inst.BindIP)
	if Kind(inst.Kind) == MongoDB {
		if err := m.remoteCPUCheck(ctx, inst); err != nil {
			return err
		}
	}
	if ok, _ := dk.ImageExists(ctx, inst.Image); !ok {
		fmt.Fprintf(log, "baixando a imagem %s…\n", inst.Image)
		if err := dk.PullImage(ctx, inst.Image, nil, log); err != nil {
			return err
		}
	}
	if err := m.dockerRecreate(ctx, dk, inst, k, log); err != nil {
		return err
	}
	fmt.Fprintf(log, "aguardando o banco ficar saudável…\n")
	if err := waitDockerReady(ctx, dk, DockerContainerName(inst.Name), dockerProvisionWait); err != nil {
		return err
	}
	if k.ownsAccount {
		return nil
	}
	ops := dockerOps{dk: dk, k: k, kind: Kind(inst.Kind), remote: true}
	r, vi := ops.view(inst)
	return retry(ctx, 60*time.Second, func() error { return k.host.postStart(ctx, r, vi, k.bins, log) })
}

// remoteCPUCheck refuses MongoDB on a server without AVX before an image is pulled for nothing.
func (m *Manager) remoteCPUCheck(ctx context.Context, inst Instance) error {
	srv := m.serverFor(inst.Database)
	if err := srv.EnsureUser(inst.RunUser); err != nil {
		return fmt.Errorf("usuário dos bancos no servidor %s: %w", inst.Node, err)
	}
	if err := srv.MkdirAll(m.DBRoot(), ""); err != nil {
		return err
	}
	if err := srv.MkdirAll(inst.Dir, inst.RunUser); err != nil {
		return err
	}
	return m.runnerFor(inst).checkAVX(ctx)
}

// remoteDockerRemove drops the volumes of a database that was removed from a daemon.
func remoteDockerRemove(ctx context.Context, dk *docker.Client, name string) error {
	for _, what := range []string{"data", "conf"} {
		if err := dk.RemoveVolume(ctx, DockerVolName(name, what), true); err != nil && !docker.IsNotFound(err) {
			return fmt.Errorf("remover o volume do banco: %w", err)
		}
	}
	return nil
}

// ---- operations through exec, streaming ----

// remoteBackup dumps the database to dst (a file of the panel) through the container's stdout.
func (o dockerOps) remoteBackup(ctx context.Context, r runner, vi Instance, dst string, log io.Writer) error {
	switch o.kind {
	case Postgres:
		return toFile(ctx, r.ct, pgEngine{}.env(vi), dst, false, log, "pg_dump",
			"-h", "127.0.0.1", "-p", strconv.Itoa(vi.Port), "-U", vi.Username, "-Fc", vi.DBName)
	case Redis:
		// redis-cli writes the snapshot to a file; its own messages go to stderr so that the dump
		// on stdout stays clean.
		const script = `f=$(mktemp) || exit 1; redis-cli -h 127.0.0.1 -p "$1" --no-auth-warning --rdb "$f" >&2 && cat "$f"; s=$?; rm -f "$f"; exit "$s"`
		return toFile(ctx, r.ct, redisEngine{}.env(vi), dst, false, log, "sh", "-c", script, "sh", strconv.Itoa(vi.Port))
	}
	return fmt.Errorf("%s ainda não faz backup em contêiner de outro servidor", o.kind)
}

// remoteRestore puts the dump at src back, reading it from stdin.
func (o dockerOps) remoteRestore(ctx context.Context, r runner, vi Instance, src string, log io.Writer) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	switch o.kind {
	case Postgres:
		// --clean/--if-exists replaces existing objects, as in the host engine.
		return execCapture(ctx, r.ct, pgEngine{}.env(vi), in, log, log, "pg_restore",
			"-h", "127.0.0.1", "-p", strconv.Itoa(vi.Port), "-U", vi.Username, "-d", vi.DBName,
			"--clean", "--if-exists", "--no-owner", "--exit-on-error")
	case Redis:
		return redisRemoteRestore(ctx, r.ct, vi, in, log)
	}
	return fmt.Errorf("%s ainda não restaura em contêiner de outro servidor", o.kind)
}

// redisRemoteRestore swaps the dataset without stopping the container from outside: the snapshot is
// written into the data folder, snapshots are turned off so the old memory is never saved over it,
// and the server shuts down without saving; the container's restart policy brings it back, loading
// the new file. The file keeps the owner of /data (the image's redis account).
func redisRemoteRestore(ctx context.Context, ct *containerRunner, vi Instance, in io.Reader, log io.Writer) error {
	fmt.Fprintf(log, "substituindo os dados do Redis\n")
	const script = `set -e; umask 077
cat > /data/restore.rdb
chown "$(stat -c '%u:%g' /data)" /data/restore.rdb
redis-cli -h 127.0.0.1 -p "$1" --no-auth-warning CONFIG SET save "" >/dev/null
rm -rf /data/appendonlydir /data/appendonly.aof
mv -f /data/restore.rdb /data/dump.rdb
redis-cli -h 127.0.0.1 -p "$1" --no-auth-warning SHUTDOWN NOSAVE || true`
	env := redisEngine{}.env(vi)
	if err := execCapture(ctx, ct, env, in, log, log, "sh", "-c", script, "sh", strconv.Itoa(vi.Port)); err != nil {
		return err
	}
	fmt.Fprintf(log, "aguardando o Redis reiniciar…\n")
	return retry(ctx, 2*time.Minute, func() error {
		out, err := ct.out(ctx, env, nil, "redis-cli", "-h", "127.0.0.1", "-p", strconv.Itoa(vi.Port), "--no-auth-warning", "PING")
		if err != nil {
			return err
		}
		if !strings.HasPrefix(out, "PONG") {
			return errors.New(out)
		}
		return nil
	})
}
