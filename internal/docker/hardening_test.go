package docker_test

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/viniciusdev772/br_panel/internal/docker"
	"github.com/viniciusdev772/br_panel/internal/docker/dockertest"
)

// Ids, names and image references go into the request path; a hostile value must be refused
// before any request leaves, never reach the daemon as another endpoint or query.
func TestHostileIDsNeverReachTheDaemon(t *testing.T) {
	srv := dockertest.New(t)
	dk := srv.Client()
	ctx := context.Background()
	hostile := []string{
		"", "x/../../images/alpine", "x?force=1", "x#frag", "x%2F..%2Fimages", "a b", "-rf", "x\ny", "a/b", "..", ".hidden",
	}
	for _, id := range hostile {
		calls := map[string]func() error{
			"RemoveContainer":  func() error { return dk.RemoveContainer(ctx, id, true, true) },
			"StartContainer":   func() error { return dk.StartContainer(ctx, id) },
			"StopContainer":    func() error { return dk.StopContainer(ctx, id, 1) },
			"RestartContainer": func() error { return dk.RestartContainer(ctx, id, 1) },
			"KillContainer":    func() error { return dk.KillContainer(ctx, id, "") },
			"RenameContainer":  func() error { return dk.RenameContainer(ctx, id, "ok") },
			"RenameTarget":     func() error { return dk.RenameContainer(ctx, "ok", id) },
			"InspectContainer": func() error { _, err := dk.InspectContainer(ctx, id); return err },
			"WaitContainer":    func() error { _, err := dk.WaitContainer(ctx, id, ""); return err },
			"UpdateContainer":  func() error { _, err := dk.UpdateContainer(ctx, id, docker.UpdateSpec{Memory: 1 << 20}); return err },
			"Logs":             func() error { _, err := dk.Logs(ctx, id, docker.LogOpts{}); return err },
			"FollowLogs":       func() error { return dk.FollowLogs(ctx, id, docker.LogOpts{}, func(docker.LogLine) {}) },
			"Stats":            func() error { _, err := dk.Stats(ctx, id); return err },
			"Exec":             func() error { _, err := dk.Exec(ctx, id, docker.ExecSpec{Cmd: []string{"true"}}, nil, nil); return err },
			"ExecInspect":      func() error { _, err := dk.ExecInspect(ctx, id); return err },
			"InspectNetwork":   func() error { _, err := dk.InspectNetwork(ctx, id); return err },
			"RemoveNetwork":    func() error { return dk.RemoveNetwork(ctx, id) },
			"ConnectNetwork":   func() error { return dk.ConnectNetwork(ctx, id, "c", nil) },
			"Disconnect":       func() error { return dk.DisconnectNetwork(ctx, id, "c", true) },
			"InspectVolume":    func() error { _, err := dk.InspectVolume(ctx, id); return err },
			"RemoveVolume":     func() error { return dk.RemoveVolume(ctx, id, true) },
			"CreateName": func() error {
				_, err := dk.CreateContainer(ctx, docker.ContainerSpec{Name: id + "x", Image: "a"})
				return err
			},
		}
		for name, f := range calls {
			if id == "" && name == "CreateName" {
				continue // "x" alone is a valid name
			}
			if err := f(); err == nil {
				t.Errorf("%s(%q) was accepted", name, id)
			}
		}
	}
	for _, ref := range []string{"", "a/../b", "x?y", "x#y", "a b", "-x", "a//b", "x%2e", "x\ny"} {
		if _, err := dk.InspectImage(ctx, ref); err == nil {
			t.Errorf("InspectImage(%q) was accepted", ref)
		}
		if err := dk.TagImage(ctx, ref, "r", "t"); err == nil {
			t.Errorf("TagImage(%q) was accepted", ref)
		}
		if _, err := dk.RemoveImage(ctx, ref, true); err == nil {
			t.Errorf("RemoveImage(%q) was accepted", ref)
		}
	}
	if err := dk.TagImage(ctx, "a", "r?x", "t"); err == nil {
		t.Error("TagImage accepted a hostile repo")
	}
	if err := dk.TagImage(ctx, "a", "r", "t/../x"); err == nil {
		t.Error("TagImage accepted a hostile tag")
	}
	if n := len(srv.Calls()); n != 0 {
		t.Fatalf("%d requests reached the daemon: %+v", n, srv.Calls())
	}

	// legitimate references still work
	srv.AddImage("mirror.gcr.io/library/alpine:3.20", dockertest.ImageSpec{})
	if _, err := dk.InspectImage(ctx, "mirror.gcr.io/library/alpine:3.20"); err != nil {
		t.Fatalf("a normal reference was refused: %v", err)
	}
}

func TestPublishNeedsAnExplicitHostAddress(t *testing.T) {
	srv := dockertest.New(t)
	srv.AddImage("app:1", dockertest.ImageSpec{})
	dk := srv.Client()
	ctx := context.Background()
	bad := map[string]docker.PortBinding{
		"empty address":     {HostPort: 10001, ContainerPort: 3000},
		"all interfaces v4": {HostIP: "0.0.0.0", HostPort: 10001, ContainerPort: 3000},
		"all interfaces v6": {HostIP: "::", HostPort: 10001, ContainerPort: 3000},
		"not an address":    {HostIP: "localhost", HostPort: 10001, ContainerPort: 3000},
	}
	for name, p := range bad {
		if _, err := dk.CreateContainer(ctx, docker.ContainerSpec{Name: "p1", Image: "app:1", Publish: []docker.PortBinding{p}}); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if n := len(srv.CallsTo("POST /containers/create")); n != 0 {
		t.Fatalf("%d create calls for invalid specs", n)
	}
	for name, p := range map[string]docker.PortBinding{
		"loopback":        {HostIP: "127.0.0.1", HostPort: 10001, ContainerPort: 3000},
		"explicit public": {HostIP: "0.0.0.0", Public: true, HostPort: 10002, ContainerPort: 3001},
	} {
		if _, err := dk.CreateContainer(ctx, docker.ContainerSpec{Name: strings.ReplaceAll(name, " ", "-"), Image: "app:1", Publish: []docker.PortBinding{p}}); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestMemoryLimitWithoutSwapIsNotDoubled(t *testing.T) {
	srv := dockertest.New(t)
	srv.AddImage("app:1", dockertest.ImageSpec{})
	dk := srv.Client()
	ctx := context.Background()
	hostConfig := func(call dockertest.Call) map[string]any {
		var m map[string]any
		if err := json.Unmarshal(call.Body, &m); err != nil {
			t.Fatal(err)
		}
		hc, _ := m["HostConfig"].(map[string]any)
		return hc
	}

	c, err := dk.CreateContainer(ctx, docker.ContainerSpec{Name: "mem", Image: "app:1", Memory: 256 << 20})
	if err != nil {
		t.Fatal(err)
	}
	cs := srv.CallsTo("POST /containers/create")
	if hc := hostConfig(cs[len(cs)-1]); hc["Memory"] != float64(256<<20) || hc["MemorySwap"] != float64(256<<20) {
		t.Fatalf("Memory only: HostConfig = %v (MemorySwap 0 would let the daemon double the cap)", hc)
	}
	// an explicit swap choice is kept (-1 = unlimited)
	if _, err := dk.CreateContainer(ctx, docker.ContainerSpec{Name: "mem2", Image: "app:1", Memory: 256 << 20, MemorySwap: -1}); err != nil {
		t.Fatal(err)
	}
	cs = srv.CallsTo("POST /containers/create")
	if hc := hostConfig(cs[len(cs)-1]); hc["MemorySwap"] != float64(-1) {
		t.Fatalf("explicit swap lost: %v", hc)
	}
	// no memory limit: nothing is sent
	if _, err := dk.CreateContainer(ctx, docker.ContainerSpec{Name: "mem3", Image: "app:1"}); err != nil {
		t.Fatal(err)
	}
	cs = srv.CallsTo("POST /containers/create")
	if hc := hostConfig(cs[len(cs)-1]); hc["Memory"] != nil || hc["MemorySwap"] != nil {
		t.Fatalf("limits sent without being set: %v", hc)
	}

	if _, err := dk.UpdateContainer(ctx, c.ID, docker.UpdateSpec{Memory: 128 << 20}); err != nil {
		t.Fatal(err)
	}
	us := srv.CallsTo("POST /containers/" + c.ID + "/update")
	var b map[string]any
	if err := json.Unmarshal(us[len(us)-1].Body, &b); err != nil {
		t.Fatal(err)
	}
	if b["Memory"] != float64(128<<20) || b["MemorySwap"] != float64(128<<20) {
		t.Fatalf("update body = %v", b)
	}
}

func TestEventsSinceKeepsNanoseconds(t *testing.T) {
	srv := dockertest.New(t)
	srv.AddImage("app:1", dockertest.ImageSpec{})
	dk := srv.Client()
	ctx := context.Background()
	if _, err := dk.CreateContainer(ctx, docker.ContainerSpec{Name: "ev1", Image: "app:1"}); err != nil {
		t.Fatal(err)
	}
	collect := func(since time.Time) []docker.Event {
		ectx, cancel := context.WithTimeout(ctx, 400*time.Millisecond)
		defer cancel()
		var got []docker.Event
		if err := dk.Events(ectx, docker.EventFilter{Types: []string{"container"}, Since: since}, func(e docker.Event) { got = append(got, e) }); err != nil {
			t.Fatal(err)
		}
		return got
	}
	all := collect(time.Now().Add(-time.Minute))
	if len(all) == 0 {
		t.Fatal("no events replayed")
	}
	last := all[len(all)-1]

	// reconnecting right after the last event does not replay it, even within the same second
	if again := collect(last.At().Add(time.Nanosecond)); len(again) != 0 {
		t.Fatalf("replayed %d events already seen: %+v", len(again), again)
	}
	// and Since is inclusive at the exact nanosecond
	if again := collect(last.At()); len(again) == 0 {
		t.Fatal("Since is not inclusive")
	}
	qs := srv.CallsTo("GET /events")
	since := qs[len(qs)-1].Query.Get("since")
	if _, frac, ok := strings.Cut(since, "."); !ok || len(frac) != 9 {
		t.Fatalf("since = %q, want seconds.nanoseconds", since)
	}
}

func TestDiskUsageSharesOneRequestAndHonoursEachContext(t *testing.T) {
	srv := dockertest.New(t)
	dk := srv.Client()

	// concurrent callers share the daemon call and then the cache
	var wg sync.WaitGroup
	for range 6 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := dk.DiskUsage(context.Background(), false); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if n := len(srv.CallsTo("GET /system/df")); n != 1 {
		t.Fatalf("%d df requests for 6 concurrent callers, want 1", n)
	}
	if _, err := dk.DiskUsage(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	if n := len(srv.CallsTo("GET /system/df")); n != 2 {
		t.Fatalf("refresh did not ask again: %d", n)
	}

	// a hung df does not hold callers past their own context
	srv.Slow("/system/df", time.Minute)
	start := time.Now()
	var wg2 sync.WaitGroup
	for range 3 {
		wg2.Add(1)
		go func() {
			defer wg2.Done()
			ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
			defer cancel()
			if _, err := dk.DiskUsage(ctx, true); err == nil {
				t.Error("a hung df returned no error")
			}
		}()
	}
	wg2.Wait()
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("callers waited %v behind a hung df", d)
	}
}
