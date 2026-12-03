package agent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/viniciusdev772/br_panel/internal/node"
)

func TestUpdateChecksAndPolicy(t *testing.T) {
	old := restartDelay
	restartDelay = time.Millisecond
	t.Cleanup(func() { restartDelay = old })

	hub, _, addr := startHub(t)
	program := []byte("programa novo")
	hub.Binary = func(string) (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(program)), nil }
	sum := sha256.Sum256(program)
	good := hex.EncodeToString(sum[:])

	target := filepath.Join(t.TempDir(), "brpanel-agent")
	if err := os.WriteFile(target, []byte("velho"), 0o755); err != nil {
		t.Fatal(err)
	}
	restarted := make(chan struct{}, 2)
	up := UpdateFunc(Config{Panel: addr, Pin: hub.ID.Pin()}, target, func() { restarted <- struct{}{} })

	// A checksum that does not match leaves the program alone and does not restart.
	bad := hex.EncodeToString(make([]byte, 32))
	if err := up(context.Background(), bad); err == nil {
		t.Fatal("checksum diferente deveria falhar")
	}
	if b, _ := os.ReadFile(target); string(b) != "velho" {
		t.Fatalf("programa mudou mesmo com checksum errado: %q", b)
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(target), ".brpanel-agent-*")); len(left) != 0 {
		t.Errorf("sobrou arquivo temporário: %v", left)
	}
	// A wrong pin never downloads anything.
	if err := UpdateFunc(Config{Panel: addr, Pin: "sha256//AAAA"}, target, nil)(context.Background(), good); err == nil {
		t.Fatal("pin errado deveria falhar")
	}

	if err := up(context.Background(), good); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(target); !bytes.Equal(b, program) {
		t.Fatalf("programa: %q", b)
	}
	select {
	case <-restarted:
	case <-time.After(3 * time.Second):
		t.Fatal("sem reinício")
	}

	// The route: only a well-formed checksum, and only when the agent can update itself.
	r := pipeRemote(t, Handler(node.Local{}, Policy{Roots: []string{t.TempDir()}}))
	if err := r.UpdateAgent(context.Background(), good); err == nil {
		t.Error("agente sem Update deveria recusar")
	}
	calls := 0
	r = pipeRemote(t, Handler(node.Local{}, Policy{Roots: []string{t.TempDir()}, Update: func(_ context.Context, sha string) error { calls++; return nil }}))
	for _, s := range []string{"", "xyz", good + "00", "../../etc/passwd", "ABCDEF" + good[6:]} {
		if err := r.UpdateAgent(context.Background(), s); err == nil {
			t.Errorf("checksum %q deveria ser recusado", s)
		}
	}
	if calls != 0 {
		t.Fatalf("checksum inválido chegou ao atualizador: %d", calls)
	}
	if err := r.UpdateAgent(context.Background(), good); err != nil || calls != 1 {
		t.Fatalf("checksum válido: %v %d", err, calls)
	}
}
