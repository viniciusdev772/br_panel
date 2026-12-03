package agent

import (
	"context"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/viniciusdev772/br_panel/internal/cluster"
	"github.com/viniciusdev772/br_panel/internal/node"
)

// Renewed swaps the fingerprint like store.RenewNode: only from the current one.
func (r *fakeReg) Renewed(name, oldFP, newFP string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.nodes[oldFP] != name {
		return errors.New("fingerprint antigo não é o atual")
	}
	delete(r.nodes, oldFP)
	r.nodes[newFP] = name
	return nil
}

func certFP(t *testing.T, dir string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, "agent.pem"))
	if err != nil {
		t.Fatal(err)
	}
	blk, _ := pem.Decode(b)
	if _, err := x509.ParseCertificate(blk.Bytes); err != nil {
		t.Fatal(err)
	}
	return cluster.Fingerprint(blk.Bytes)
}

func TestAgentRenewsItsCertificate(t *testing.T) {
	old := renewCheckEvery
	renewCheckEvery = 100 * time.Millisecond
	t.Cleanup(func() { renewCheckEvery = old })

	connected := make(chan string, 8)
	hub, reg, addr := startHub(t, func(n string) { connected <- n })
	hub.CertLife = 3 * time.Second // renewed after two thirds: about 2 s
	dir := t.TempDir()
	cfg, err := Join(context.Background(), dir, addr, hub.ID.Pin(), invite(reg, "srv2"), node.Hello{})
	if err != nil {
		t.Fatal(err)
	}
	first := certFP(t, dir)
	if _, ok := reg.Known(first); !ok {
		t.Fatal("certificado do convite deveria estar registrado")
	}
	// Not due yet: nothing changes.
	if did, err := Renew(context.Background(), dir, time.Now()); err != nil || did {
		t.Fatalf("antes da hora: %v %v", did, err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	defer func() { cancel(); <-done }() // Run must be gone before renewCheckEvery is restored
	go func() {
		defer close(done)
		_ = Run(ctx, dir, func(c Config) http.Handler {
			return Handler(node.Local{}, Policy{Roots: c.Roots, Hello: node.Hello{Name: c.Name}})
		})
	}()
	<-connected
	deadline := time.Now().Add(15 * time.Second)
	for certFP(t, dir) == first {
		if time.Now().After(deadline) {
			t.Fatal("o certificado não foi renovado")
		}
		time.Sleep(50 * time.Millisecond)
	}
	if _, ok := reg.Known(first); ok {
		t.Error("o certificado antigo deveria deixar de valer")
	}
	if n, ok := reg.Known(certFP(t, dir)); !ok || n != cfg.Name {
		t.Errorf("o novo deveria valer para %q: %q %v", cfg.Name, n, ok)
	}
	select { // reconnected with the new certificate
	case <-connected:
	case <-time.After(15 * time.Second):
		t.Fatal("o agente não reconectou depois de renovar")
	}
}

func TestRenewRefusals(t *testing.T) {
	hub, reg, addr := startHub(t)
	dir := t.TempDir()
	if _, err := Join(context.Background(), dir, addr, hub.ID.Pin(), invite(reg, "srv2"), node.Hello{}); err != nil {
		t.Fatal(err)
	}
	// Without a client certificate the route refuses.
	hc := &http.Client{Transport: &http.Transport{TLSClientConfig: pinned(hub.ID.Pin())}}
	resp, err := hc.Post("https://"+addr+cluster.PathRenew, "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("sem certificado: %d", resp.StatusCode)
	}
	// Removed from the panel: the old certificate cannot renew.
	reg.forget("srv2")
	if did, err := Renew(context.Background(), dir, time.Now().AddDate(1, 0, 0)); err == nil || did {
		t.Fatalf("servidor removido não renova: %v %v", did, err)
	}
}
