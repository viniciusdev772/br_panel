package deploy

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/viniciusdev772/br_panel/internal/store"
	"github.com/viniciusdev772/br_panel/internal/volume"
)

func owned(t *testing.T, p string) (uid, gid uint32, mode os.FileMode) {
	t.Helper()
	fi, err := os.Lstat(p)
	if err != nil {
		t.Fatal(err)
	}
	st := fi.Sys().(*syscall.Stat_t)
	return st.Uid, st.Gid, fi.Mode().Perm()
}

// A docker app on another server gets its storage there: the folders and files are made by the
// agent with the numeric owner of the image user, the container binds them (the agent judged
// every source), the backup keeps the numeric owners and the restore gives them back.
func TestRemoteDockerAppWithStorage(t *testing.T) {
	if os.Getuid() != 0 {
		t.Skip("precisa de root (donos numéricos)")
	}
	r := newRemoteRig(t)
	host := t.TempDir()
	r.createRemote(t, store.App{Name: "loja", Port: 3400, Docker: store.DockerSpec{Source: "image", Image: "nginx:alpine", ContainerPort: 80, User: "1000:1000", HealthTimeout: 3}})
	for _, mo := range []store.Mount{
		{App: "loja", Name: "dados", Kind: store.MountVolume, Target: "/var/lib/dados"},
		{App: "loja", Name: "conf", Kind: store.MountFile, Target: "/etc/loja.conf", Content: "a=1\n"},
		{App: "loja", Name: "ext", Kind: store.MountBind, Source: host, Target: "/ext"},
	} {
		if _, err := r.st.AddMount(mo); err != nil {
			t.Fatal(err)
		}
	}
	if log, err := r.deploy(t, "loja"); err != nil {
		t.Fatalf("deploy: %v\n%s", err, log)
	}
	vol := r.d.Paths.VolumeDir("loja", "dados")
	if uid, gid, mode := owned(t, vol); uid != 1000 || gid != 1000 || mode != 0o750 {
		t.Errorf("pasta do volume: %d:%d %v", uid, gid, mode)
	}
	var confPath string
	for _, m := range r.st.ListMounts("loja") {
		if m.Name == "conf" {
			confPath = r.d.Paths.FileMount("loja", m.ID)
		}
	}
	if uid, _, mode := owned(t, confPath); uid != 1000 || mode != 0o600 {
		t.Errorf("arquivo montado: dono %d modo %v", uid, mode)
	}
	create := r.far.CallsTo("POST /containers/create")
	body := string(create[len(create)-1].Body)
	for _, want := range []string{vol, confPath, host, `"CreateMountpoint":false`} {
		if !strings.Contains(body, want) {
			t.Errorf("a criação do contêiner devia ter %q:\n%s", want, body)
		}
	}
	if len(r.srv.ContainerNames()) != 0 {
		t.Error("o Docker deste servidor não pode ser tocado")
	}
	if _, err := os.Stat(filepath.Join(r.d.DataDir, "volumes")); err != nil {
		t.Logf("(a pasta é a do servidor remoto, que neste teste divide o disco)")
	}

	// Backup with numeric owners, restore giving them back.
	if err := os.WriteFile(filepath.Join(vol, "dado.txt"), []byte("importante"), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.Lchown(filepath.Join(vol, "dado.txt"), 1234, 4321); err != nil {
		t.Fatal(err)
	}
	if err := r.d.BackupVolumes("loja", "manual"); err != nil {
		t.Fatal(err)
	}
	waitVolumeIdleFor(t, r.d, "loja")
	bs := r.d.VolumeBackups("loja")
	if len(bs) != 1 {
		t.Fatalf("backups: %+v\n%s", bs, TailFile(r.d.Paths.VolumeLogFile("loja"), 2000))
	}
	if err := os.Remove(filepath.Join(vol, "dado.txt")); err != nil {
		t.Fatal(err)
	}
	if err := r.d.RestoreVolume("loja", bs[0].File); err != nil {
		t.Fatal(err)
	}
	waitVolumeIdleFor(t, r.d, "loja")
	b, err := os.ReadFile(filepath.Join(vol, "dado.txt"))
	if err != nil || string(b) != "importante" {
		t.Fatalf("restaurado: %q %v\n%s", b, err, TailFile(r.d.Paths.VolumeLogFile("loja"), 2000))
	}
	if uid, gid, _ := owned(t, filepath.Join(vol, "dado.txt")); uid != 1234 || gid != 4321 {
		t.Errorf("os donos numéricos devem voltar: %d:%d", uid, gid)
	}
	_ = volume.FileName
}

func waitVolumeIdleFor(t *testing.T, d *Deployer, app string) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for d.VolumeBusy(app) != "" {
		if time.Now().After(deadline) {
			t.Fatal("a operação de volume não terminou")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// The agent is the judge of the folders a container may see: a host folder the rules refuse
// (the server's /etc, the panel's data folder) never reaches the daemon.
func TestRemoteDockerRefusesProtectedBindSources(t *testing.T) {
	r := newRemoteRig(t)
	for name, src := range map[string]string{"etc": "/etc", "dados": r.d.DataDir, "raiz": "/"} {
		app := "app-" + name
		r.createRemote(t, store.App{Name: app, Port: 3410 + len(name)})
		if _, err := r.st.AddMount(store.Mount{App: app, Name: "ext", Kind: store.MountBind, Source: src, Target: "/ext"}); err != nil {
			t.Fatal(err)
		}
		if _, err := r.deploy(t, app); err == nil {
			t.Errorf("%s: devia recusar a pasta %q", name, src)
		}
	}
	if len(r.far.ContainerNames()) != 0 {
		t.Errorf("nenhum contêiner devia ter sido criado: %v", r.far.ContainerNames())
	}
}
