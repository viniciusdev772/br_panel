package dbengine

import (
	"context"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/viniciusdev772/br_panel/internal/docker"
	"github.com/viniciusdev772/br_panel/internal/store"
)

// poolSpec is the container of a pooler: the same hardening as the database's (no capability,
// no-new-privileges, pids limit, rotated logs), on the database's own network where it is
// reachable as <db>-pool, and published next to the database's port.
func (m *Manager) poolSpec(inst Instance, port int) docker.ContainerSpec {
	grace := dockerStopTimeout
	pids := int64(m.Settings().DockerPidsLimitN())
	labels := map[string]string{"brpanel.managed": "1", "brpanel.kind": "dbpool", "brpanel.db": inst.Name}
	for k, v := range m.ExtraLabels {
		labels[k] = v
	}
	return docker.ContainerSpec{
		Name: PoolContainerName(inst.Name), Image: PoolImage, Labels: labels,
		// An explicit entrypoint: the image's own script would rewrite the configuration from its
		// environment.
		Entrypoint: []string{"pgbouncer"}, Cmd: []string{"/etc/pgbouncer/pgbouncer.ini"},
		Publish: []docker.PortBinding{{HostIP: inst.BindAddr(), Public: inst.Public, HostPort: port, ContainerPort: PoolContainerPort}},
		Restart: "unless-stopped", StopTimeout: &grace, PidsLimit: &pids, Init: true,
		CapDrop: []string{"ALL"}, SecurityOpt: []string{"no-new-privileges:true"},
		ReadOnly: true,
		Mounts:   []docker.Mount{{Type: "bind", Source: inst.PoolDir(), Target: "/etc/pgbouncer", ReadOnly: true}},
		LogType:  "local", LogOpts: map[string]string{"max-size": "10m", "max-file": "3"},
		Network: DBNetName(inst.Name), Aliases: []string{PoolAlias(inst.Name)},
	}
}

// dockerPoolProvision runs PgBouncer as a container next to the database's container.
func (m *Manager) dockerPoolProvision(ctx context.Context, inst Instance, port, size int, log io.Writer) error {
	dk, err := m.dockerClient()
	if err != nil {
		return err
	}
	k, err := kindOf(inst)
	if err != nil {
		return err
	}
	if _, err := dk.Ping(ctx); err != nil {
		return err
	}
	if ok, _ := dk.ImageExists(ctx, PoolImage); !ok {
		fmt.Fprintf(log, "baixando a imagem %s…\n", PoolImage)
		if err := dk.PullImage(ctx, PoolImage, nil, log); err != nil {
			return err
		}
	}
	o, err := resolveOwner(ctx, dk, PoolImage, "postgres", m.ExtraLabels, log)
	if err != nil {
		return err
	}
	ini, err := poolINI(poolParams{Listen: "*", ListenPort: PoolContainerPort, SrvHost: inst.Name, SrvPort: k.cport,
		DBName: inst.DBName, AuthFile: "/etc/pgbouncer/userlist.txt", Size: size})
	if err != nil {
		return err
	}
	if err := os.MkdirAll(inst.PoolDir(), 0o700); err != nil {
		return err
	}
	if err := chownIDs(inst.PoolDir(), o); err != nil {
		return err
	}
	for path, body := range map[string]string{inst.PoolUserlist(): poolUserlist(inst.Username, inst.Password), inst.PoolINI(): ini} {
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			return err
		}
		if err := chownIDs(path, o); err != nil {
			return err
		}
	}
	if _, err := dk.EnsureNetwork(ctx, docker.NetworkSpec{Name: DBNetName(inst.Name), Labels: m.netLabels()}); err != nil {
		return fmt.Errorf("rede do banco: %w", err)
	}
	if err := m.dockerPoolRemove(ctx, inst.Name); err != nil {
		return err
	}
	c, err := dk.CreateContainer(ctx, m.poolSpec(inst, port))
	if err != nil {
		return fmt.Errorf("criar o contêiner do pooler: %w", err)
	}
	if err := dk.StartContainer(ctx, c.ID); err != nil {
		return err
	}
	return waitDockerReady(ctx, dk, PoolContainerName(inst.Name), 60*time.Second)
}

// dockerPoolRemove stops and removes the pooler's container; a missing one is fine.
func (m *Manager) dockerPoolRemove(ctx context.Context, db string) error {
	dk, err := m.dockerClient()
	if err != nil {
		return err
	}
	name := PoolContainerName(db)
	if _, err := dk.InspectContainer(ctx, name); err != nil {
		if docker.IsNotFound(err) {
			return nil
		}
		return err
	}
	if err := dk.StopContainer(ctx, name, dockerStopTimeout); err != nil && !docker.IsNotFound(err) {
		return err
	}
	if err := dk.RemoveContainer(ctx, name, true, true); err != nil && !docker.IsNotFound(err) {
		return err
	}
	return nil
}

// poolContainerState is the pooler container's state in systemd's vocabulary.
func (m *Manager) poolContainerState(d store.Database) string {
	dk, err := m.dockerClient()
	if err != nil {
		return "unknown"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	info, err := dk.InspectContainer(ctx, PoolContainerName(d.Name))
	switch {
	case err == nil && info.State.Running:
		return "active"
	case err == nil:
		return "inactive"
	case docker.IsNotFound(err):
		return "inactive"
	}
	return "unknown"
}
