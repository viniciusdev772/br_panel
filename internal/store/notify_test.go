package store

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestNotifyChannelsSealedAndFiltered(t *testing.T) {
	s, dir := newTestStore(t)
	c := NotifyChannel{Name: "equipe", Kind: "slack", Config: NotifyConfig{URL: "https://hooks.slack.com/services/T000/B000/segredo-do-slack"}}
	if _, err := s.AddNotifyChannel(c); err != ErrNoKey {
		t.Fatalf("sem chave deve recusar: %v", err)
	}
	s.UseKey(testBox(t))
	id, err := s.AddNotifyChannel(c)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddNotifyChannel(c); err != ErrExists {
		t.Fatalf("nome repetido: %v", err)
	}
	if _, err := s.db.Exec(`PRAGMA wal_checkpoint(FULL)`); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"t.db", "t.db-wal"} {
		raw, _ := os.ReadFile(filepath.Join(dir, f))
		if bytes.Contains(raw, []byte("segredo-do-slack")) {
			t.Fatalf("o segredo está em texto puro em %s", f)
		}
	}
	got, ok := s.GetNotifyChannel(id)
	if !ok || got.Config.URL != c.Config.URL || !got.Enabled || got.Broken {
		t.Fatalf("GetNotifyChannel: %+v ok=%v", got, ok)
	}

	// Default topics: failures and deploy_ok, not backup_ok; every app.
	if !got.Wants(TopicDeployFail, "loja") || !got.Wants(TopicDeployOK, "api") || got.Wants(TopicBackupOK, "loja") || got.Wants("", "loja") {
		t.Error("filtro de tópicos padrão incorreto")
	}
	// Explicit topics and apps.
	got.Topics, got.Apps = []string{TopicBackupOK}, []string{"pg"}
	if !got.Wants(TopicBackupOK, "pg") || got.Wants(TopicBackupOK, "outro") || got.Wants(TopicDeployFail, "pg") {
		t.Error("filtro de tópicos/apps incorreto")
	}
	if err := s.SetNotifyEnabled(id, false); err != nil {
		t.Fatal(err)
	}
	off, _ := s.GetNotifyChannel(id)
	if off.Enabled || off.Wants(TopicBackupOK, "pg") {
		t.Error("canal desligado não deve receber")
	}
	if err := s.DeleteNotifyChannel(id); err != nil || len(s.ListNotifyChannels()) != 0 {
		t.Fatalf("delete: %v", err)
	}
}

func TestNotifyChannelWithLostKeyIsListedBroken(t *testing.T) {
	s, _ := newTestStore(t)
	s.UseKey(testBox(t))
	if _, err := s.AddNotifyChannel(NotifyChannel{Name: "x", Kind: "webhook", Config: NotifyConfig{URL: "https://example.com/in"}}); err != nil {
		t.Fatal(err)
	}
	s.UseKey(testBox(t)) // another key: the old config cannot be opened
	l := s.ListNotifyChannels()
	if len(l) != 1 || !l[0].Broken || l[0].Wants(TopicDeployFail, "a") {
		t.Fatalf("canal com chave perdida: %+v", l)
	}
}

func TestDeployToken(t *testing.T) {
	s, _ := newTestStore(t)
	if err := s.Create(App{Name: "loja", Repo: "https://github.com/o/r", Branch: "main", StartCmd: "x"}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetDeployToken("nao-existe", "abc"); err != ErrNotFound {
		t.Fatalf("app inexistente: %v", err)
	}
	if s.HasDeployToken("loja") {
		t.Fatal("gatilho começa desligado")
	}
	if _, ok := s.AppByDeployToken(""); ok {
		t.Fatal("hash vazio nunca casa")
	}
	if err := s.SetDeployToken("loja", "hash1"); err != nil {
		t.Fatal(err)
	}
	if a, ok := s.AppByDeployToken("hash1"); !ok || a.Name != "loja" || !s.HasDeployToken("loja") {
		t.Fatalf("AppByDeployToken: %+v %v", a, ok)
	}
	if err := s.SetDeployToken("loja", "hash2"); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.AppByDeployToken("hash1"); ok {
		t.Fatal("token regenerado deve invalidar o antigo")
	}
	if err := s.SetDeployToken("loja", ""); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.AppByDeployToken("hash2"); ok || s.HasDeployToken("loja") {
		t.Fatal("token desligado não casa")
	}
}
