package store

import (
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestInvitesAreSingleUse(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.CreateInvite("h1", "srv2", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateInvite("old", "srv3", time.Now().Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	if got := s.PendingInvites(); len(got) != 1 || got[0] != "srv2" {
		t.Fatalf("convites pendentes: %v", got)
	}
	if _, err := s.RedeemInvite("old"); !errors.Is(err, ErrInvite) {
		t.Fatalf("convite vencido: %v", err)
	}

	// Two agents racing with the same token: exactly one wins.
	var wg sync.WaitGroup
	wins := make(chan string, 8)
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if n, err := s.RedeemInvite("h1"); err == nil {
				wins <- n
			}
		}()
	}
	wg.Wait()
	close(wins)
	if len(wins) != 1 || <-wins != "srv2" {
		t.Fatal("o convite deveria valer uma vez só")
	}
}

func TestNodes(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	now := time.Now().Truncate(time.Second)
	if err := s.AddNode(Node{Name: "srv2", CertFP: "fp1", Arch: "amd64", Created: now, LastSeen: now}); err != nil {
		t.Fatal(err)
	}
	if n, ok := s.NodeByFP("fp1"); !ok || n.Name != "srv2" || n.Arch != "amd64" {
		t.Fatalf("por impressão digital: %+v %v", n, ok)
	}
	// Joining again replaces the certificate: the old one stops identifying the server.
	if err := s.AddNode(Node{Name: "srv2", CertFP: "fp2", Created: now, LastSeen: now}); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.NodeByFP("fp1"); ok {
		t.Fatal("certificado antigo ainda vale")
	}
	s.TouchNode("srv2", "192.0.2.10", "vps2", "v1.2.3", now.Add(time.Minute))
	if n, _ := s.GetNode("srv2"); n.PublicIP != "192.0.2.10" || n.Version != "v1.2.3" || !n.LastSeen.Equal(now.Add(time.Minute)) {
		t.Fatalf("touch: %+v", n)
	}
	if l := s.ListNodes(); len(l) != 1 {
		t.Fatalf("lista: %+v", l)
	}
	if err := s.DeleteNode("srv2"); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.NodeByFP("fp2"); ok {
		t.Fatal("servidor removido ainda reconhecido")
	}
	if err := s.DeleteNode("srv2"); err == nil {
		t.Fatal("remover de novo deveria falhar")
	}
}
