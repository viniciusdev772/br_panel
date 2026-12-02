package store

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestBackupTargetsSealedAndDetached(t *testing.T) {
	s, dir := newTestStore(t)
	tg := BackupTarget{Name: "nuvem", Endpoint: "https://s3.example.com", Region: "us-east-1", Bucket: "meu-bucket", Prefix: "painel/",
		AccessKey: "AKEXEMPLO", SecretKey: "segredo-do-s3", PathStyle: true}
	if _, err := s.AddBackupTarget(tg); err != ErrNoKey {
		t.Fatalf("sem chave deve recusar: %v", err)
	}
	s.UseKey(testBox(t))
	id, err := s.AddBackupTarget(tg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddBackupTarget(tg); err != ErrExists {
		t.Fatalf("nome repetido: %v", err)
	}
	if _, err := s.db.Exec(`PRAGMA wal_checkpoint(FULL)`); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"t.db", "t.db-wal"} {
		raw, _ := os.ReadFile(filepath.Join(dir, f))
		if bytes.Contains(raw, []byte("segredo-do-s3")) {
			t.Fatalf("o segredo está em texto puro em %s", f)
		}
	}
	got, ok := s.GetBackupTarget(id)
	if !ok || got.SecretKey != "segredo-do-s3" || got.Keep != DefaultKeepBackups || !got.PathStyle || got.Broken {
		t.Fatalf("GetBackupTarget: %+v ok=%v", got, ok)
	}
	if by, ok := s.BackupTargetByName("nuvem"); !ok || by.ID != id {
		t.Fatalf("por nome: %+v", by)
	}

	// Attach an app and a database; unknown targets and resources are refused.
	if err := s.Create(App{Name: "loja", Repo: "https://github.com/o/r", Branch: "main", StartCmd: "x"}); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateDatabase(Database{Name: "pg", Kind: "postgres", Port: 5432, Status: DBReady, BackupSchedule: "off"}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetAppBackupTarget("loja", "nao-existe"); err != ErrNotFound {
		t.Errorf("destino inexistente: %v", err)
	}
	if err := s.SetAppBackupTarget("nada", "nuvem"); err != ErrNotFound {
		t.Errorf("app inexistente: %v", err)
	}
	if err := s.SetAppBackupTarget("loja", "nuvem"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetDatabaseBackupTarget("pg", "nuvem"); err != nil {
		t.Fatal(err)
	}
	if s.AppBackupTarget("loja") != "nuvem" || s.DatabaseBackupTarget("pg") != "nuvem" {
		t.Fatal("destino não gravado")
	}
	if a, d := s.BackupTargetUsers("nuvem"); len(a) != 1 || len(d) != 1 {
		t.Errorf("usuários: %v %v", a, d)
	}
	// Updating the app config leaves the target alone.
	a, _ := s.Get("loja")
	a.Port = 3010
	if err := s.UpdateConfig(a); err != nil {
		t.Fatal(err)
	}
	if s.AppBackupTarget("loja") != "nuvem" {
		t.Error("UpdateConfig apagou o destino")
	}

	// Removing the destination detaches everything that used it.
	if err := s.DeleteBackupTarget(id); err != nil {
		t.Fatal(err)
	}
	if s.AppBackupTarget("loja") != "" || s.DatabaseBackupTarget("pg") != "" || len(s.ListBackupTargets()) != 0 {
		t.Error("destino removido continua ligado")
	}
	if err := s.DeleteBackupTarget(id); err != ErrNotFound {
		t.Errorf("remover de novo: %v", err)
	}
}

func TestBackupTargetWithLostKeyIsListedBroken(t *testing.T) {
	s, _ := newTestStore(t)
	s.UseKey(testBox(t))
	if _, err := s.AddBackupTarget(BackupTarget{Name: "x", Endpoint: "https://s3.example.com", Region: "us-east-1", Bucket: "bucket-x", AccessKey: "a", SecretKey: "b"}); err != nil {
		t.Fatal(err)
	}
	s.UseKey(testBox(t))
	l := s.ListBackupTargets()
	if len(l) != 1 || !l[0].Broken || l[0].SecretKey != "" {
		t.Fatalf("destino com chave perdida: %+v", l)
	}
}
