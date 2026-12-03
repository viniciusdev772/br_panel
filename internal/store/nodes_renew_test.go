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
	if n, ok := s.NodeByFP("b"); !ok || n.Name != "srv2" || n.CertFP != "b" {
		t.Error("o novo deveria valer")
	}
	// Until the new certificate is used, the old one still works: a lost reply must not lock the
	// agent out, and it may renew again from the old one.
	if _, ok := s.NodeByFP("a"); !ok {
		t.Error("o anterior deveria valer até o novo ser usado")
	}
	if err := s.RenewNode("srv2", "a", "c"); err != nil {
		t.Fatalf("renovar de novo a partir do anterior: %v", err)
	}
	if _, ok := s.NodeByFP("b"); ok {
		t.Error("o certificado que nunca chegou ao agente deveria ter deixado de valer")
	}
	if _, ok := s.NodeByFP("a"); !ok {
		t.Error("o anterior continua valendo até o novo ser usado")
	}

	// The agent connects with the new certificate: the old one retires for good.
	s.ConfirmCert("srv2", "c")
	if _, ok := s.NodeByFP("a"); ok {
		t.Error("depois de confirmado, o anterior deveria ter deixado de valer")
	}
	if err := s.RenewNode("srv2", "a", "d"); err == nil {
		t.Error("renovar a partir de um fingerprint aposentado deveria falhar")
	}
	if err := s.RenewNode("srv2", "zzz", "d"); err == nil {
		t.Error("renovar a partir de um fingerprint desconhecido deveria falhar")
	}
	if err := s.RenewNode("outro", "c", "d"); err == nil {
		t.Error("servidor inexistente deveria falhar")
	}
	if _, ok := s.NodeByFP(""); ok {
		t.Error("fingerprint vazio nunca identifica um servidor")
	}

	// Joining again resets everything: neither old fingerprint works.
	if err := s.RenewNode("srv2", "c", "e"); err != nil {
		t.Fatal(err)
	}
	if err := s.AddNode(Node{Name: "srv2", CertFP: "novo", Created: now, LastSeen: now}); err != nil {
		t.Fatal(err)
	}
	for _, fp := range []string{"c", "e"} {
		if _, ok := s.NodeByFP(fp); ok {
			t.Errorf("%s deveria ter deixado de valer depois de entrar de novo", fp)
		}
	}
}
