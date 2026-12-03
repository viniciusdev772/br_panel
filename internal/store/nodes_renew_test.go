package store

import (
	"path/filepath"
	"testing"
	"time"
)

func TestRenewNodeSwapsOnlyFromTheCurrentFingerprint(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	now := time.Now()
	if err := s.AddNode(Node{Name: "srv2", CertFP: "a", Created: now, LastSeen: now}); err != nil {
		t.Fatal(err)
	}
	if err := s.RenewNode("srv2", "a", "b"); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.NodeByFP("a"); ok {
		t.Error("o fingerprint antigo deveria ter deixado de valer")
	}
	if n, ok := s.NodeByFP("b"); !ok || n.Name != "srv2" {
		t.Error("o novo deveria valer")
	}
	if err := s.RenewNode("srv2", "a", "c"); err == nil {
		t.Error("renovar a partir de um fingerprint que não é o atual deveria falhar")
	}
	if err := s.RenewNode("outro", "b", "c"); err == nil {
		t.Error("servidor inexistente deveria falhar")
	}
}
