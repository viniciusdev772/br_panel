package dbengine

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/viniciusdev772/br_panel/internal/docker"
	"github.com/viniciusdev772/br_panel/internal/docker/dockertest"
)

// Real-daemon tests of the MariaDB and MongoDB containers (see dockerdb_real_test.go).
const (
	realMariaDB = "mirror.gcr.io/library/mariadb:11.8"
	realMongo   = "mirror.gcr.io/library/mongo:8"
)

func TestRealDockerMariaDBEndToEnd(t *testing.T) {
	m, dk := realFix(t, realMariaDB)
	name := dockertest.Unique("my")
	if _, err := m.CreateWith(name, MySQL, CreateOpts{Runtime: "docker", Image: realMariaDB}); err != nil {
		t.Fatal(err)
	}
	d := realWait(t, m, name)
	ctx := context.Background()

	if os.Geteuid() == 0 {
		if o, ok := ownerOf(filepath.Join(m.DBRoot(), name, "data")); !ok || o.UID == 0 {
			t.Errorf("dono dos dados = %+v (deveria ser a conta mysql da imagem)", o)
		}
	}
	if err := waitTCP(ctx, "127.0.0.1:"+strconv.Itoa(d.Port), 10*time.Second); err != nil {
		t.Fatal(err)
	}
	if st := m.State(d); st != "active" {
		t.Errorf("estado = %q", st)
	}

	// table and row through exec
	if err := m.CreateItem(ctx, name, "pessoas", "nome texto, idade inteiro"); err != nil {
		t.Fatal(err)
	}
	inst, ops, err := m.opsFor(name)
	if err != nil {
		t.Fatal(err)
	}
	r, vi := ops.(dockerOps).view(inst)
	e := mysqlEngine{}
	bins := dockerKinds[MySQL].bins
	if _, err := e.query(ctx, r, vi, bins, "INSERT INTO pessoas (nome, idade) VALUES ('Ana', 30)"); err != nil {
		t.Fatal(err)
	}
	pv, err := m.Preview(ctx, name, "pessoas")
	if err != nil || pv.Total != 1 || len(pv.Rows) != 1 {
		t.Fatalf("preview = %+v, %v", pv, err)
	}

	// backup, lose the table, restore
	if err := m.Backup(name, "teste"); err != nil {
		t.Fatal(err)
	}
	realIdle(t, m, name)
	b := m.Backups(name)
	if len(b) != 1 || !strings.HasSuffix(b[0].File, ".sql.gz") || b[0].Size == 0 {
		t.Fatalf("backups = %+v", b)
	}
	if _, err := e.query(ctx, r, vi, bins, "DROP TABLE pessoas"); err != nil {
		t.Fatal(err)
	}
	if tabs, _ := m.Tables(ctx, name); len(tabs) != 0 {
		t.Fatalf("a tabela deveria ter sumido: %v", tabs)
	}
	if err := m.Restore(name, b[0].File); err != nil {
		t.Fatal(err)
	}
	realIdle(t, m, name)
	pv, err = m.Preview(ctx, name, "pessoas")
	if err != nil || pv.Total != 1 || len(pv.Rows) != 1 || pv.Rows[0][0] != "Ana" {
		t.Fatalf("depois da restauração: %+v, %v", pv, err)
	}

	// the new password works for the client inside the container (root@localhost) and for TCP
	if err := m.RegeneratePassword(name); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Tables(ctx, name); err != nil {
		t.Fatalf("a nova senha não funcionou: %v", err)
	}
	// reachable from the host through the published port with the new password: a wrong one is refused
	out, err := dockerExec(ctx, dk, DockerContainerName(name), []string{"MYSQL_PWD=errada"}, "mariadb", "--no-defaults", "-h", "127.0.0.1", "-u", "root", "-e", "SELECT 1")
	if err == nil {
		t.Errorf("a senha errada não deveria entrar: %s", out)
	}

	if !reaches(t, dk, DBNetName(name), name, 3306) {
		t.Error("o alias do banco deveria responder na rede dele")
	}
	if err := m.SetPublic(name, true); err != nil {
		t.Fatal(err)
	}
	info, _ := dk.InspectContainer(ctx, DockerContainerName(name))
	if hp := info.NetworkSettings.Ports["3306/tcp"]; len(hp) == 0 || hp[0].HostIP != "0.0.0.0" {
		t.Errorf("público: %+v", info.NetworkSettings.Ports)
	}
	if err := m.Delete(name); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(m.DBRoot(), name)); !os.IsNotExist(err) {
		t.Errorf("dados continuam: %v", err)
	}
}

func TestRealDockerMongoEndToEnd(t *testing.T) {
	m, dk := realFix(t, realMongo)
	name := dockertest.Unique("mg")
	if _, err := m.CreateWith(name, MongoDB, CreateOpts{Runtime: "docker", Image: realMongo}); err != nil {
		t.Fatal(err)
	}
	d := realWait(t, m, name)
	ctx := context.Background()
	if err := waitTCP(ctx, "127.0.0.1:"+strconv.Itoa(d.Port), 10*time.Second); err != nil {
		t.Fatal(err)
	}
	if st := m.State(d); st != "active" {
		t.Errorf("estado = %q", st)
	}

	if err := m.CreateItem(ctx, name, "clientes", `{"nome": "Ana"}`); err != nil {
		t.Fatal(err)
	}
	tabs, err := m.Tables(ctx, name)
	if err != nil || len(tabs) != 1 || tabs[0] != "clientes" {
		t.Fatalf("coleções = %v, %v", tabs, err)
	}
	pv, err := m.Preview(ctx, name, "clientes")
	if err != nil || pv.Total != 1 || len(pv.Rows) != 1 {
		t.Fatalf("preview = %+v, %v", pv, err)
	}

	if err := m.Backup(name, "teste"); err != nil {
		t.Fatal(err)
	}
	realIdle(t, m, name)
	b := m.Backups(name)
	if len(b) != 1 || !strings.HasSuffix(b[0].File, ".archive.gz") || b[0].Size == 0 {
		t.Fatalf("backups = %+v", b)
	}

	// the password changes after the backup was taken: restoring the old dump must not bring the
	// old admin account (and so the old password) back
	if err := m.RegeneratePassword(name); err != nil {
		t.Fatal(err)
	}
	inst, ops, err := m.opsFor(name)
	if err != nil {
		t.Fatal(err)
	}
	r, vi := ops.(dockerOps).view(inst)
	mg := mongoEngine{}
	bins := dockerKinds[MongoDB].bins
	if _, err := mg.eval(ctx, r, vi, bins, mg.authURI(vi), `db.clientes.drop();`); err != nil {
		t.Fatal(err)
	}
	if tabs, _ = m.Tables(ctx, name); len(tabs) != 0 {
		t.Fatalf("a coleção deveria ter sumido: %v", tabs)
	}
	if err := m.Restore(name, b[0].File); err != nil {
		t.Fatal(err)
	}
	realIdle(t, m, name)
	pv, err = m.Preview(ctx, name, "clientes")
	if err != nil || pv.Total != 1 || len(pv.Rows) != 1 {
		t.Fatalf("depois da restauração: %+v, %v", pv, err)
	}
	if _, err := m.Tables(ctx, name); err != nil {
		t.Fatalf("a senha atual deveria continuar valendo depois da restauração: %v", err)
	}

	if !reaches(t, dk, DBNetName(name), name, 27017) {
		t.Error("o alias do banco deveria responder na rede dele")
	}
	if left, _ := filepath.Glob(filepath.Join(m.DBRoot(), name, "run", "*")); len(left) != 0 {
		t.Errorf("arquivos temporários esquecidos em run/: %v", left)
	}
	// /data/configdb is a bind mount of conf/, so the image's VOLUME leaves no anonymous volume
	cs, err := dk.ListContainers(ctx, docker.ListOpts{All: true, Filters: map[string][]string{"name": {DockerContainerName(name)}}})
	if err != nil || len(cs) != 1 {
		t.Fatalf("contêiner: %v %v", cs, err)
	}
	for _, mt := range cs[0].Mounts {
		if mt.Type != "bind" {
			t.Errorf("mount que não é bind (sobra depois da exclusão): %+v", mt)
		}
	}
	if err := m.Delete(name); err != nil {
		t.Fatal(err)
	}
	if _, err := dk.InspectContainer(ctx, DockerContainerName(name)); !docker.IsNotFound(err) {
		t.Errorf("contêiner continua: %v", err)
	}
}

// dockerExec runs one command in a container and returns its output; a non-zero exit is an error.
func dockerExec(ctx context.Context, dk *docker.Client, container string, env []string, name string, args ...string) (string, error) {
	return containerRunner{dk: dk, id: container}.out(ctx, env, nil, name, args...)
}
