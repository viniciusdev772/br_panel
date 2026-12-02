package deploy

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/viniciusdev772/br_panel/internal/docker"
	"github.com/viniciusdev772/br_panel/internal/docker/dockertest"
	"github.com/viniciusdev772/br_panel/internal/store"
)

// fakeTimers collects the grace timers the watcher starts, so a test fires them by hand.
type fakeTimers struct {
	mu     sync.Mutex
	graces []time.Duration
	fns    []func()
	stops  int
}

func (f *fakeTimers) after(d time.Duration, fn func()) func() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.graces = append(f.graces, d)
	f.fns = append(f.fns, fn)
	return func() bool { f.mu.Lock(); f.stops++; f.mu.Unlock(); return true }
}

func (f *fakeTimers) fireLast(t *testing.T) {
	t.Helper()
	f.mu.Lock()
	if len(f.fns) == 0 {
		f.mu.Unlock()
		t.Fatal("no timer pending")
	}
	fn := f.fns[len(f.fns)-1]
	f.fns = f.fns[:len(f.fns)-1]
	f.mu.Unlock()
	fn()
}

func watchFixture(t *testing.T) (*Deployer, *store.Store, *dockertest.Server, *fakeTimers) {
	t.Helper()
	d, st := mountDeployer(t)
	fake := dockertest.New(t)
	d.Docker = func() *docker.Client { return fake.Client() }
	ft := &fakeTimers{}
	d.dkw.after = ft.after
	fake.AddImage("app:1", dockertest.ImageSpec{Cmd: []string{"sleep", "99"}, Healthcheck: []string{"CMD-SHELL", "true"}})
	return d, st, fake, ft
}

func startApp(t *testing.T, fake *dockertest.Server, name, app string) string {
	t.Helper()
	dk := fake.Client()
	c, err := dk.CreateContainer(context.Background(), docker.ContainerSpec{Name: name, Image: "app:1",
		Labels: map[string]string{"brpanel.managed": "1", "brpanel.kind": "app", "brpanel.app": app}})
	if err != nil {
		t.Fatal(err)
	}
	if err := dk.StartContainer(context.Background(), c.ID); err != nil {
		t.Fatal(err)
	}
	return c.ID
}

func event(action, id, name, app string, extra map[string]string) docker.Event {
	var e docker.Event
	e.Type, e.Action = "container", action
	e.Actor.ID = id
	e.Actor.Attributes = map[string]string{"name": name, "brpanel.kind": "app", "brpanel.app": app}
	for k, v := range extra {
		e.Actor.Attributes[k] = v
	}
	return e
}

func TestWatcherOOMAndCrashEventsAreThrottled(t *testing.T) {
	d, st, fake, _ := watchFixture(t)
	id := startApp(t, fake, "brp-loja-r1-0", "loja")
	ctx := context.Background()
	d.handleDockerEvent(ctx, event("oom", id, "brp-loja-r1-0", "loja", nil))
	d.handleDockerEvent(ctx, event("oom", id, "brp-loja-r1-0", "loja", nil)) // repeated: one event
	if n := st.CountEvents("docker", "loja", "", time.Now().Add(-time.Minute)); n != 1 {
		t.Fatalf("oom events = %d", n)
	}
	if ev := st.Events(1)[0]; ev.Topic != store.TopicOOM || ev.Level != "error" {
		t.Fatalf("oom event = %+v", ev)
	}

	// A crash: exit code 1, no stop before it.
	d.handleDockerEvent(ctx, event("die", id, "brp-loja-r1-0", "loja", map[string]string{"exitCode": "1"}))
	d.handleDockerEvent(ctx, event("die", id, "brp-loja-r1-0", "loja", map[string]string{"exitCode": "1"}))
	if ev := st.Events(1)[0]; ev.Topic != store.TopicCrash {
		t.Fatalf("crash event = %+v", ev)
	}
	if n := st.CountEvents("docker", "loja", "", time.Now().Add(-time.Minute)); n != 2 {
		t.Fatalf("events = %d, want oom + crash only", n)
	}
}

func TestWatcherIgnoresCleanExitsAndStops(t *testing.T) {
	d, st, fake, _ := watchFixture(t)
	id := startApp(t, fake, "brp-loja-r1-0", "loja")
	ctx := context.Background()
	for _, code := range []string{"0", "137", "143", ""} {
		d.handleDockerEvent(ctx, event("die", id, "brp-loja-r1-0", "loja", map[string]string{"exitCode": code}))
	}
	// The panel (or the user) stopped it: the app may exit with any code.
	d.handleDockerEvent(ctx, event("kill", id, "brp-loja-r1-0", "loja", map[string]string{"signal": "15"}))
	d.handleDockerEvent(ctx, event("die", id, "brp-loja-r1-0", "loja", map[string]string{"exitCode": "2"}))
	// Cron jobs report through their own path.
	job := event("die", "j1", "brp-loja-job-1", "loja", map[string]string{"exitCode": "1", "brpanel.kind": "job"})
	d.handleDockerEvent(ctx, job)
	if got := st.Events(5); len(got) != 0 {
		t.Fatalf("unexpected events: %+v", got)
	}
}

func TestWatcherUnhealthyRestartsAfterGraceWithBackoffAndLimit(t *testing.T) {
	d, st, fake, ft := watchFixture(t)
	id := startApp(t, fake, "brp-loja-r1-0", "loja")
	ctx := context.Background()
	unhealthy := event("health_status: unhealthy", id, "brp-loja-r1-0", "loja", nil)

	restarts := func() int { return len(fake.CallsTo("POST /containers/" + id + "/restart")) }

	// First: 60 s grace, then still unhealthy -> restart + a feed event that notifies.
	fake.SetHealth("brp-loja-r1-0", "unhealthy")
	d.handleDockerEvent(ctx, unhealthy)
	d.handleDockerEvent(ctx, unhealthy) // a second event does not start a second timer
	if len(ft.graces) != 1 || ft.graces[0] != 60*time.Second {
		t.Fatalf("timers = %v", ft.graces)
	}
	if restarts() != 0 {
		t.Fatal("restarted before the grace period")
	}
	ft.fireLast(t)
	if restarts() != 1 {
		t.Fatalf("restarts = %d", restarts())
	}
	if ev := st.Events(1)[0]; ev.Topic != store.TopicUnhealthy || !strings.HasPrefix(ev.Message, autoRestartMsg) {
		t.Fatalf("event = %+v", ev)
	}

	// Second round: the grace doubles, and the restart goes on without a new notification.
	d.handleDockerEvent(ctx, unhealthy)
	if got := ft.graces[len(ft.graces)-1]; got != 120*time.Second {
		t.Fatalf("second grace = %v, want 2m", got)
	}
	ft.fireLast(t)
	if ev := st.Events(1)[0]; ev.Topic != "" || restarts() != 2 {
		t.Fatalf("second restart: restarts=%d event=%+v", restarts(), ev)
	}
	d.handleDockerEvent(ctx, unhealthy)
	ft.fireLast(t)
	if restarts() != 3 {
		t.Fatalf("restarts = %d", restarts())
	}

	// Limit reached (3/hour): no more restarts, one notification that says so.
	d.handleDockerEvent(ctx, unhealthy)
	ft.fireLast(t)
	if restarts() != 3 {
		t.Fatalf("restarted past the hourly limit: %d", restarts())
	}
	ev := st.Events(1)[0]
	if ev.Topic != store.TopicUnhealthy || !strings.HasPrefix(ev.Message, "Desisti") {
		t.Fatalf("give-up event = %+v", ev)
	}
	d.handleDockerEvent(ctx, unhealthy)
	ft.fireLast(t)
	if n := st.CountEvents("docker", "loja", "Desisti", time.Now().Add(-time.Hour)); n != 1 {
		t.Fatalf("give-up notifications = %d, want 1", n)
	}
}

func TestWatcherUnhealthyRecoversOrStopsMeansNoRestart(t *testing.T) {
	d, _, fake, ft := watchFixture(t)
	id := startApp(t, fake, "brp-loja-r1-0", "loja")
	ctx := context.Background()
	restarts := func() int { return len(fake.CallsTo("POST /containers/" + id + "/restart")) }

	// Recovered meanwhile (inspect says healthy).
	d.handleDockerEvent(ctx, event("health_status: unhealthy", id, "brp-loja-r1-0", "loja", nil))
	fake.SetHealth("brp-loja-r1-0", "healthy")
	ft.fireLast(t)
	if restarts() != 0 {
		t.Fatal("restarted a healthy container")
	}

	// The healthy event cancels the timer.
	fake.SetHealth("brp-loja-r1-0", "unhealthy")
	d.handleDockerEvent(ctx, event("health_status: unhealthy", id, "brp-loja-r1-0", "loja", nil))
	d.handleDockerEvent(ctx, event("health_status: healthy", id, "brp-loja-r1-0", "loja", nil))
	if ft.stops != 1 {
		t.Fatalf("timer not cancelled: %d", ft.stops)
	}

	// Stopped on purpose during the grace period.
	d.handleDockerEvent(ctx, event("health_status: unhealthy", id, "brp-loja-r1-0", "loja", nil))
	if err := fake.Client().StopContainer(ctx, id, 1); err != nil {
		t.Fatal(err)
	}
	ft.fireLast(t)
	if restarts() != 0 {
		t.Fatal("restarted a stopped container")
	}
}

func TestRunDockerWatcherTurnsDaemonEventsIntoFeedEvents(t *testing.T) {
	d, st, fake, _ := watchFixture(t)
	startApp(t, fake, "brp-loja-r1-0", "loja")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go d.RunDockerWatcher(ctx)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		fake.Emit("container", "oom", "brp-loja-r1-0")
		time.Sleep(50 * time.Millisecond)
		if st.CountEvents("docker", "loja", "", time.Now().Add(-time.Minute)) > 0 {
			return
		}
	}
	t.Fatal("no oom event in the feed")
}
