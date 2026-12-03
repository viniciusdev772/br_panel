package server

import (
	"sync/atomic"
	"testing"
	"time"

	"github.com/viniciusdev772/br_panel/internal/store"
)

func TestRemoteCacheNeverBlocksOnASlowServer(t *testing.T) {
	var c remoteCache
	release := make(chan struct{})
	var calls atomic.Int32
	slow := func() string {
		calls.Add(1)
		<-release
		return "active"
	}
	start := time.Now()
	if got := c.get("web", 50*time.Millisecond, slow); got != "unknown" {
		t.Fatalf("servidor lento deveria dar unknown, deu %q", got)
	}
	if time.Since(start) > time.Second {
		t.Fatal("esperou demais")
	}
	// While the first query runs no second one starts.
	if got := c.get("web", 10*time.Millisecond, slow); got != "unknown" || calls.Load() != 1 {
		t.Fatalf("segunda consulta: %q, %d chamadas", got, calls.Load())
	}
	close(release)
	time.Sleep(50 * time.Millisecond)
	if got := c.get("web", time.Second, slow); got != "active" {
		t.Fatalf("depois de responder: %q", got)
	}
}

func TestAppStateOfAnUnreachableServerIsUnknown(t *testing.T) {
	s, _ := newTestServer(t)
	a := store.App{Name: "web", Repo: "r", Branch: "main", StartCmd: "x", Node: "srv2"}
	if got := s.appState(a); got != "unknown" {
		t.Fatalf("sem túnel o estado é desconhecido, não parado: %q", got)
	}
}
