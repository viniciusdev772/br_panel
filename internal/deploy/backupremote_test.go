package deploy

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/viniciusdev772/br_panel/internal/secretbox"
	"github.com/viniciusdev772/br_panel/internal/store"
	"github.com/viniciusdev772/br_panel/internal/volume"
)

func waitVolumeIdle(t *testing.T, d *Deployer, app string) {
	t.Helper()
	for i := 0; i < 400; i++ {
		if d.VolumeBusy(app) == "" {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("a operação de volume não terminou")
}

type uploadCall struct{ target, path, key string }

func volumeApp(t *testing.T) (*Deployer, *store.Store) {
	t.Helper()
	d, st := mountDeployer(t)
	st.UseKey(testBox(t))
	if _, err := st.AddMount(store.Mount{App: "web", Name: "uploads", Kind: store.MountVolume, Target: "storage/uploads"}); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(d.Paths.VolumeDir("web", "uploads"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(d.Paths.VolumeDir("web", "uploads"), "a.txt"), []byte("dados"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddBackupTarget(store.BackupTarget{Name: "nuvem", Endpoint: "https://s3.example.com", Region: "us-east-1", Bucket: "bucket-x", AccessKey: "a", SecretKey: "b", PathStyle: true}); err != nil {
		t.Fatal(err)
	}
	return d, st
}

func TestBackupVolumesUploadsToTheTarget(t *testing.T) {
	d, st := volumeApp(t)
	var mu sync.Mutex
	var calls []uploadCall
	d.Upload = func(ctx context.Context, target, path, key string) error {
		if fi, err := os.Stat(path); err != nil || fi.Size() == 0 {
			t.Errorf("o backup local deveria existir antes do envio: %v", err)
		}
		mu.Lock()
		calls = append(calls, uploadCall{target, path, key})
		mu.Unlock()
		return nil
	}
	// No target: nothing is uploaded.
	if err := d.BackupVolumes("web", "manual"); err != nil {
		t.Fatal(err)
	}
	waitVolumeIdle(t, d, "web")
	if len(calls) != 0 {
		t.Fatalf("sem destino não envia: %v", calls)
	}
	if err := st.SetAppBackupTarget("web", "nuvem"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(1100 * time.Millisecond) // the file name has a one-second stamp
	if err := d.BackupVolumes("web", "manual"); err != nil {
		t.Fatal(err)
	}
	waitVolumeIdle(t, d, "web")
	if len(calls) != 1 || calls[0].target != "nuvem" || !strings.HasPrefix(calls[0].key, "apps/web/uploads-") || !strings.HasSuffix(calls[0].key, ".tar.gz") {
		t.Fatalf("envios: %+v", calls)
	}
	if filepath.Base(calls[0].path) != filepath.Base(calls[0].key) {
		t.Errorf("a chave remota deve terminar com o nome do arquivo local: %+v", calls[0])
	}
}

func TestUploadFailureKeepsTheLocalBackupAndRaisesAnEvent(t *testing.T) {
	d, st := volumeApp(t)
	if err := st.SetAppBackupTarget("web", "nuvem"); err != nil {
		t.Fatal(err)
	}
	d.Upload = func(ctx context.Context, target, path, key string) error {
		return errors.New("armazenamento S3: HTTP 503")
	}
	if err := d.BackupVolumes("web", "manual"); err != nil {
		t.Fatal(err)
	}
	waitVolumeIdle(t, d, "web")
	if got := d.VolumeBackups("web"); len(got) != 1 {
		t.Fatalf("o backup local deve ficar: %v", got)
	}
	found := false
	for _, ev := range st.Events(20) {
		if ev.Topic == store.TopicBackupFail && ev.Resource == "web" && strings.Contains(ev.Message, "S3") {
			found = true
		}
	}
	if !found {
		t.Errorf("faltou o evento backup_fail: %+v", st.Events(20))
	}
}

func TestFetchVolumeBackupDownloadsThenRestoreWorks(t *testing.T) {
	d, st := volumeApp(t)
	if err := d.FetchVolumeBackup("web", "uploads-20240101-000000.tar.gz"); err == nil {
		t.Fatal("sem destino deve recusar")
	}
	if err := st.SetAppBackupTarget("web", "nuvem"); err != nil {
		t.Fatal(err)
	}
	if err := d.FetchVolumeBackup("web", "../x.tar.gz"); err == nil {
		t.Fatal("nome inválido deve recusar")
	}
	src := filepath.Join(t.TempDir(), "remote.tar.gz")
	if err := archiveVolume(d.Paths.VolumeDir("web", "uploads"), src); err != nil {
		t.Fatal(err)
	}
	var gotKey string
	d.Download = func(ctx context.Context, target, key, dst string) error {
		gotKey = key
		b, err := os.ReadFile(src)
		if err != nil {
			return err
		}
		return os.WriteFile(dst, b, 0o600)
	}
	file := volume.FileName("uploads", time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC))
	if err := d.FetchVolumeBackup("web", file); err != nil {
		t.Fatal(err)
	}
	waitVolumeIdle(t, d, "web")
	if gotKey != "apps/web/"+file {
		t.Errorf("chave: %q", gotKey)
	}
	if _, ok := d.VolumeBackupPath("web", file); !ok {
		t.Error("o backup baixado deve aparecer na lista local")
	}
}

func testBox(t *testing.T) *secretbox.Box {
	t.Helper()
	b, err := secretbox.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return b
}
