package dbengine

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/viniciusdev772/br_panel/internal/secretbox"
	"github.com/viniciusdev772/br_panel/internal/store"
)

func targetManager(t *testing.T) *Manager {
	t.Helper()
	m := newTestManager(t)
	box, err := secretbox.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	m.Store.UseKey(box)
	if err := m.Store.CreateDatabase(store.Database{Name: "pg", Kind: "postgres", Port: 5432, Status: store.DBReady, BackupSchedule: "off"}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Store.AddBackupTarget(store.BackupTarget{Name: "nuvem", Endpoint: "https://s3.example.com", Region: "us-east-1", Bucket: "bucket-x", AccessKey: "a", SecretKey: "b"}); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestUploadBackup(t *testing.T) {
	m := targetManager(t)
	var gotTarget, gotKey, gotPath string
	m.Upload = func(ctx context.Context, target, path, key string) error {
		gotTarget, gotPath, gotKey = target, path, key
		return nil
	}
	var log bytes.Buffer
	m.uploadBackup(&log, "pg", "20240101-000000.sql.gz")
	if gotKey != "" {
		t.Fatal("sem destino não envia")
	}
	if err := m.Store.SetDatabaseBackupTarget("pg", "nuvem"); err != nil {
		t.Fatal(err)
	}
	m.uploadBackup(&log, "pg", "20240101-000000.sql.gz")
	if gotTarget != "nuvem" || gotKey != "db/pg/20240101-000000.sql.gz" || filepath.Base(gotPath) != "20240101-000000.sql.gz" {
		t.Fatalf("envio: %q %q %q", gotTarget, gotKey, gotPath)
	}
}

func TestUploadBackupFailureRaisesAnEvent(t *testing.T) {
	m := targetManager(t)
	_ = m.Store.SetDatabaseBackupTarget("pg", "nuvem")
	m.Upload = func(ctx context.Context, target, path, key string) error {
		return errors.New("armazenamento S3: HTTP 503")
	}
	var log bytes.Buffer
	m.uploadBackup(&log, "pg", "20240101-000000.sql.gz")
	if !strings.Contains(log.String(), "FALHOU") {
		t.Errorf("log: %q", log.String())
	}
	for _, ev := range m.Store.Events(10) {
		if ev.Topic == store.TopicBackupFail && ev.Resource == "pg" {
			return
		}
	}
	t.Errorf("faltou o evento backup_fail: %+v", m.Store.Events(10))
}

func TestFetchBackup(t *testing.T) {
	m := targetManager(t)
	if err := m.FetchBackup("pg", "20240101-000000.sql.gz"); err == nil {
		t.Fatal("sem destino deve recusar")
	}
	_ = m.Store.SetDatabaseBackupTarget("pg", "nuvem")
	if err := m.FetchBackup("pg", "../x"); err == nil {
		t.Fatal("nome inválido deve recusar")
	}
	var gotKey string
	m.Download = func(ctx context.Context, target, key, dst string) error {
		gotKey = key
		return os.WriteFile(dst, []byte("dump"), 0o600)
	}
	if err := m.FetchBackup("pg", "20240101-000000.sql.gz"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 400 && m.Busy("pg") != ""; i++ {
		time.Sleep(10 * time.Millisecond)
	}
	if gotKey != "db/pg/20240101-000000.sql.gz" {
		t.Errorf("chave: %q", gotKey)
	}
	if _, ok := m.BackupPath("pg", "20240101-000000.sql.gz"); !ok {
		t.Error("o backup baixado deve aparecer na lista")
	}
}
