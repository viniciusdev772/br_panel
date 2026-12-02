package docker_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/viniciusdev772/br_panel/internal/docker"
	"github.com/viniciusdev772/br_panel/internal/docker/dockertest"
)

type collector struct {
	mu  sync.Mutex
	got []string
}

func (c *collector) add(e docker.Event) {
	c.mu.Lock()
	c.got = append(c.got, e.Action+"/"+e.Actor.Attributes["name"])
	c.mu.Unlock()
}

func (c *collector) wait(t *testing.T, n int) []string {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		c.mu.Lock()
		l := append([]string(nil), c.got...)
		c.mu.Unlock()
		if len(l) >= n {
			return l
		}
		time.Sleep(10 * time.Millisecond)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	t.Fatalf("got %v, want %d events", c.got, n)
	return nil
}

func TestWatchReconnectsAfterDroppedStream(t *testing.T) {
	srv := dockertest.New(t)
	dk := srv.Client()
	srv.AddImage("a:1", dockertest.ImageSpec{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var col collector
	var attempts sync.Mutex
	pauses := 0
	done := make(chan struct{})
	go func() {
		defer close(done)
		docker.Watch(ctx, dk, docker.WatchOpts{
			Filter: docker.EventFilter{Types: []string{"container"}},
			Sleep: func(ctx context.Context, d time.Duration) bool {
				attempts.Lock()
				pauses++
				attempts.Unlock()
				return ctx.Err() == nil
			},
		}, col.add)
	}()
	time.Sleep(100 * time.Millisecond) // the stream is open
	srv.Emit("container", "oom", "one")
	col.wait(t, 1)

	// The daemon restarts: the stream drops, an event happens meanwhile, the watcher reconnects
	// and gets that event exactly once.
	srv.DropEventStreams()
	srv.Emit("container", "die", "two")
	got := col.wait(t, 2)
	time.Sleep(200 * time.Millisecond)
	got = col.wait(t, 2)
	if len(got) != 2 || got[0] != "oom/one" || got[1] != "die/two" {
		t.Fatalf("events = %v", got)
	}
	attempts.Lock()
	if pauses == 0 {
		t.Error("no pause between reconnections")
	}
	attempts.Unlock()
	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("Watch did not stop with ctx")
	}
}

func TestWatchBackoffGrowsAndResets(t *testing.T) {
	srv := dockertest.New(t)
	dk := srv.Client()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var mu sync.Mutex
	var seen []time.Duration
	go docker.Watch(ctx, dk, docker.WatchOpts{
		Sleep: func(ctx context.Context, d time.Duration) bool {
			mu.Lock()
			seen = append(seen, d)
			n := len(seen)
			mu.Unlock()
			if n >= 3 {
				cancel()
				return false
			}
			return true
		},
		Backoff: func(a int) time.Duration { return time.Duration(a) * time.Second },
	}, func(docker.Event) {})
	for i := 0; i < 3; i++ { // every connection that ends by itself counts as a failure
		time.Sleep(50 * time.Millisecond)
		srv.DropEventStreams()
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := len(seen)
		mu.Unlock()
		if n >= 3 {
			break
		}
		time.Sleep(20 * time.Millisecond)
		srv.DropEventStreams()
	}
	mu.Lock()
	defer mu.Unlock()
	if len(seen) < 3 || seen[0] != time.Second || seen[1] != 2*time.Second || seen[2] != 3*time.Second {
		t.Fatalf("pauses = %v", seen)
	}
}
