package dbengine

import (
	"bytes"
	"context"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/viniciusdev772/br_panel/internal/docker"
	"github.com/viniciusdev772/br_panel/internal/docker/dockertest"
	"github.com/viniciusdev772/br_panel/internal/store"
)

// Real-daemon tests of the Docker databases. Docker Hub is rate limited on the dev boxes, so the
// images come from the mirror (CreateOpts.Image); they are pulled once if missing.
const (
	realRedis    = "mirror.gcr.io/library/redis:7-alpine"
	realPostgres = "mirror.gcr.io/library/postgres:17-alpine"
)

func realFix(t *testing.T, images ...string) (*Manager, *docker.Client) {
	t.Helper()
	if testing.Short() {
		t.Skip("teste com daemon real é lento")
	}
	dk := dockertest.RequireDaemon(t)
	for _, im := range images {
		dockertest.RealImage(t, dk, im)
	}
	dockertest.RealImage(t, dk, dockertest.Alpine)
	dockertest.Cleanup(t, dk)
	fakeSystemctl(t, "")
	m := newTestManager(t)
	_ = os.MkdirAll(filepath.Join(m.DataDir, "logs"), 0o755)
	m.Docker = func() *docker.Client { return dk }
	m.ExtraLabels = dockertest.Labels(t)
	return m, dk
}

func realWait(t *testing.T, m *Manager, name string) store.Database {
	t.Helper()
	for end := time.Now().Add(3 * time.Minute); time.Now().Before(end); time.Sleep(300 * time.Millisecond) {
		d, _ := m.Store.GetDatabase(name)
		switch d.Status {
		case store.DBReady:
			return d
		case store.DBFailed:
			log, _ := os.ReadFile(m.LogPath(name))
			t.Fatalf("o banco falhou:\n%s", log)
		}
	}
	t.Fatal("o banco não ficou pronto")
	return store.Database{}
}

func realIdle(t *testing.T, m *Manager, name string) {
	t.Helper()
	for end := time.Now().Add(2 * time.Minute); time.Now().Before(end); time.Sleep(200 * time.Millisecond) {
		if m.Busy(name) == "" {
			return
		}
	}
	t.Fatal("operação não terminou")
}

// reaches runs `nc -z host port` in a throw-away alpine container on network (or none).
func reaches(t *testing.T, dk *docker.Client, network, host string, port int) bool {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	c, err := dk.CreateContainer(ctx, docker.ContainerSpec{Name: dockertest.Unique("brpaneldb-probe"), Image: dockertest.Alpine,
		Cmd: []string{"sleep", "60"}, Network: network, Labels: dockertest.Labels(t), Init: true})
	if err != nil {
		t.Fatal(err)
	}
	defer dk.RemoveContainer(context.Background(), c.ID, true, false)
	if err := dk.StartContainer(ctx, c.ID); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	res, err := dk.Exec(ctx, c.ID, docker.ExecSpec{Cmd: []string{"nc", "-z", "-w", "3", host, strconv.Itoa(port)}}, &out, &out)
	if err != nil {
		t.Fatal(err)
	}
	return res.ExitCode == 0
}

func TestRealDockerRedisEndToEnd(t *testing.T) {
	m, dk := realFix(t, realRedis)
	name := dockertest.Unique("rd")
	if _, err := m.CreateWith(name, Redis, CreateOpts{Runtime: "docker", Image: realRedis}); err != nil {
		t.Fatal(err)
	}
	d := realWait(t, m, name)
	ctx := context.Background()

	// published on loopback, reachable from the host like a systemd database
	if err := waitTCP(ctx, "127.0.0.1:"+strconv.Itoa(d.Port), 10*time.Second); err != nil {
		t.Fatal(err)
	}
	info, err := dk.InspectContainer(ctx, DockerContainerName(name))
	if err != nil {
		t.Fatal(err)
	}
	if hp := info.NetworkSettings.Ports["6379/tcp"]; len(hp) == 0 || hp[0].HostIP != "127.0.0.1" || hp[0].HostPort != strconv.Itoa(d.Port) {
		t.Errorf("publicação: %+v", info.NetworkSettings.Ports)
	}
	if st := m.State(d); st != "active" {
		t.Errorf("estado = %q", st)
	}

	// write/read through exec
	if err := m.CreateItem(ctx, name, "k1", "v1"); err != nil {
		t.Fatal(err)
	}
	keys, err := m.Tables(ctx, name)
	if err != nil || len(keys) != 1 || keys[0] != "k1" {
		t.Fatalf("chaves = %v, %v", keys, err)
	}
	pv, err := m.Preview(ctx, name, "k1")
	if err != nil || len(pv.Rows) != 1 || pv.Rows[0][2] != "v1" {
		t.Fatalf("preview = %+v, %v", pv, err)
	}

	// backup appears; a key added afterwards is gone after the restore
	if err := m.Backup(name, "teste"); err != nil {
		t.Fatal(err)
	}
	realIdle(t, m, name)
	b := m.Backups(name)
	if len(b) != 1 || !strings.HasSuffix(b[0].File, ".rdb") || b[0].Size == 0 {
		t.Fatalf("backups = %+v", b)
	}
	if err := m.CreateItem(ctx, name, "k2", "v2"); err != nil {
		t.Fatal(err)
	}
	if err := m.Restore(name, b[0].File); err != nil {
		t.Fatal(err)
	}
	realIdle(t, m, name)
	if err := waitDockerReady(ctx, dk, DockerContainerName(name), time.Minute); err != nil {
		t.Fatal(err)
	}
	keys, err = retryTables(t, m, name)
	if err != nil || len(keys) != 1 || keys[0] != "k1" {
		t.Fatalf("depois da restauração: %v, %v", keys, err)
	}

	// the password change works live and in the file
	if err := m.RegeneratePassword(name); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Tables(ctx, name); err != nil {
		t.Fatalf("a nova senha não funcionou: %v", err)
	}

	// Public recreates the container with a new HostIp
	if err := m.SetPublic(name, true); err != nil {
		t.Fatal(err)
	}
	info, _ = dk.InspectContainer(ctx, DockerContainerName(name))
	if hp := info.NetworkSettings.Ports["6379/tcp"]; len(hp) == 0 || hp[0].HostIP != "0.0.0.0" {
		t.Errorf("público: %+v", info.NetworkSettings.Ports)
	}
	if err := m.SetPublic(name, false); err != nil {
		t.Fatal(err)
	}
	info, _ = dk.InspectContainer(ctx, DockerContainerName(name))
	if hp := info.NetworkSettings.Ports["6379/tcp"]; len(hp) == 0 || hp[0].HostIP != "127.0.0.1" {
		t.Errorf("de volta ao loopback: %+v", info.NetworkSettings.Ports)
	}

	// network isolation: the alias works only from a container on the database's network
	if !reaches(t, dk, DBNetName(name), name, 6379) {
		t.Error("um contêiner na rede do banco deveria alcançá-lo pelo alias")
	}
	other := dockertest.Unique("brpanel-test-net")
	if _, err := dk.EnsureNetwork(ctx, docker.NetworkSpec{Name: other, Labels: dockertest.Labels(t)}); err != nil {
		t.Fatal(err)
	}
	if reaches(t, dk, other, name, 6379) {
		t.Error("um contêiner em outra rede não pode alcançar o banco")
	}

	// delete removes the container, the network and the data
	if err := m.Delete(name); err != nil {
		t.Fatal(err)
	}
	if _, err := dk.InspectContainer(ctx, DockerContainerName(name)); !docker.IsNotFound(err) {
		t.Errorf("contêiner continua: %v", err)
	}
	if _, err := dk.InspectNetwork(ctx, DBNetName(name)); !docker.IsNotFound(err) {
		t.Errorf("rede continua: %v", err)
	}
	if _, err := os.Stat(filepath.Join(m.DBRoot(), name)); !os.IsNotExist(err) {
		t.Errorf("dados continuam: %v", err)
	}
	if c, err := net.DialTimeout("tcp", "127.0.0.1:"+strconv.Itoa(d.Port), time.Second); err == nil {
		c.Close()
		t.Error("a porta deveria estar livre")
	}
}

// retryTables waits for a restarted redis to answer after loading the restored snapshot.
func retryTables(t *testing.T, m *Manager, name string) (keys []string, err error) {
	t.Helper()
	for end := time.Now().Add(30 * time.Second); time.Now().Before(end); time.Sleep(500 * time.Millisecond) {
		if keys, err = m.Tables(context.Background(), name); err == nil {
			return keys, nil
		}
	}
	return keys, err
}

func TestRealDockerPostgresEndToEnd(t *testing.T) {
	m, dk := realFix(t, realPostgres)
	name := dockertest.Unique("pg")
	if _, err := m.CreateWith(name, Postgres, CreateOpts{Runtime: "docker", Image: realPostgres}); err != nil {
		t.Fatal(err)
	}
	d := realWait(t, m, name)
	ctx := context.Background()

	if os.Geteuid() == 0 { // postgres-alpine runs as uid 70, not the 999 of the Debian image
		if o, ok := ownerOf(filepath.Join(m.DBRoot(), name, "data")); !ok || o.UID != 70 {
			t.Errorf("dono dos dados = %+v (esperado uid 70)", o)
		}
	}
	if err := waitTCP(ctx, "127.0.0.1:"+strconv.Itoa(d.Port), 10*time.Second); err != nil {
		t.Fatal(err)
	}

	if err := m.CreateItem(ctx, name, "pessoas", "nome texto, idade inteiro"); err != nil {
		t.Fatal(err)
	}
	tabs, err := m.Tables(ctx, name)
	if err != nil || len(tabs) != 1 || tabs[0] != "public.pessoas" {
		t.Fatalf("tabelas = %v, %v", tabs, err)
	}

	if err := m.Backup(name, "teste"); err != nil {
		t.Fatal(err)
	}
	realIdle(t, m, name)
	b := m.Backups(name)
	if len(b) != 1 || !strings.HasSuffix(b[0].File, ".sql.gz") || b[0].Size == 0 {
		t.Fatalf("backups = %+v", b)
	}

	// lose the table, restore it from the backup
	inst, ops, err := m.opsFor(name)
	if err != nil {
		t.Fatal(err)
	}
	r, vi := ops.(dockerOps).view(inst)
	pg := pgEngine{}
	if _, err := pg.psql(ctx, r, vi, pgBins{}, vi.DBName, "-c", "DROP TABLE pessoas"); err != nil {
		t.Fatal(err)
	}
	if tabs, _ = m.Tables(ctx, name); len(tabs) != 0 {
		t.Fatalf("a tabela deveria ter sumido: %v", tabs)
	}
	if err := m.Restore(name, b[0].File); err != nil {
		t.Fatal(err)
	}
	realIdle(t, m, name)
	if tabs, err = m.Tables(ctx, name); err != nil || len(tabs) != 1 {
		t.Fatalf("depois da restauração: %v, %v", tabs, err)
	}

	if err := m.RegeneratePassword(name); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Tables(ctx, name); err != nil {
		t.Fatalf("a nova senha não funcionou: %v", err)
	}
	if !reaches(t, dk, DBNetName(name), name, 5432) {
		t.Error("o alias do banco deveria responder na rede dele")
	}
	if err := m.Delete(name); err != nil {
		t.Fatal(err)
	}
}
