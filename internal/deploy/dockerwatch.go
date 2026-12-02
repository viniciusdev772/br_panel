package deploy

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/viniciusdev772/br_panel/internal/docker"
	"github.com/viniciusdev772/br_panel/internal/store"
)

// Tunables of the container watcher.
const (
	unhealthyGrace   = 60 * time.Second // wait after "unhealthy" before looking again
	unhealthyGraceMx = 10 * time.Minute
	maxAutoRestarts  = 3 // per container group (app or database) per hour
	crashThrottle    = 10 * time.Minute
	oomThrottle      = 5 * time.Minute
	stopWindow       = 5 * time.Minute // a die this soon after stop/kill is on purpose
)

// autoRestartMsg starts the message of an automatic restart; the persisted per-hour counter counts
// events of the feed that begin with it.
const autoRestartMsg = "Reiniciado por falha de saúde"

// dockerWatchState is the memory of RunDockerWatcher. Everything here is replaceable by tests.
type dockerWatchState struct {
	mu       sync.Mutex
	timers   map[string]func() bool // pending unhealthy checks, by container ID
	last     map[string]time.Time   // throttle of crash/oom events, by kind+container
	stopping map[string]time.Time   // containers recently stopped or killed on purpose

	// after runs f once after d; the returned func cancels. Default time.AfterFunc.
	after func(d time.Duration, f func()) (stop func() bool)
	now   func() time.Time
	// diskFree is the free/total bytes of Docker's filesystem (janitor); nil = statfs.
	diskFree func() (free, total uint64)
}

func (w *dockerWatchState) clock() time.Time {
	if w.now != nil {
		return w.now()
	}
	return time.Now()
}

func (w *dockerWatchState) afterFunc(d time.Duration, f func()) func() bool {
	if w.after != nil {
		return w.after(d, f)
	}
	return time.AfterFunc(d, f).Stop
}

// RunDockerWatcher listens to the Docker event stream of the panel's containers and turns what
// matters into events of the activity feed: oom, crash and unhealthy (which also drive
// notifications). Docker only emits health_status when the state changes and never restarts an
// unhealthy container by itself, so on "unhealthy" the panel waits a grace period, looks again,
// and restarts the container if it is still unhealthy, at most maxAutoRestarts per hour with a
// growing wait. It runs until ctx ends and survives a Docker that is missing or restarting.
func (d *Deployer) RunDockerWatcher(ctx context.Context) {
	docker.Watch(ctx, d.Docker(), docker.WatchOpts{
		Filter: docker.EventFilter{Types: []string{"container"}, Labels: []string{"brpanel.managed=1"}},
		Backoff: func(attempt int) time.Duration {
			// Docker may simply not be installed: look rarely, never spin.
			return min(time.Duration(attempt)*15*time.Second, 2*time.Minute)
		},
	}, func(ev docker.Event) { d.handleDockerEvent(ctx, ev) })
}

// eventTarget names what an event is about: the app or database, and its kind.
func eventTarget(ev docker.Event) (res, kind, name string) {
	a := ev.Actor.Attributes
	name = a["name"]
	kind = a["brpanel.kind"]
	switch {
	case a["brpanel.app"] != "":
		res = a["brpanel.app"]
	case a["brpanel.db"] != "":
		res = a["brpanel.db"]
	default:
		res = name
	}
	return res, kind, name
}

// throttled reports whether key already fired within d, and records the time otherwise.
func (w *dockerWatchState) throttled(key string, d time.Duration) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	now := w.clock()
	if w.last == nil {
		w.last = map[string]time.Time{}
	}
	if t, ok := w.last[key]; ok && now.Sub(t) < d {
		return true
	}
	w.last[key] = now
	return false
}

func (d *Deployer) handleDockerEvent(ctx context.Context, ev docker.Event) {
	res, kind, name := eventTarget(ev)
	if kind == "job" || res == "" {
		return // cron one-offs report through their own path
	}
	w := &d.dkw
	id := ev.Actor.ID
	action := ev.Action
	switch {
	case action == "stop" || action == "kill":
		w.mu.Lock()
		if w.stopping == nil {
			w.stopping = map[string]time.Time{}
		}
		w.stopping[id] = w.clock()
		w.mu.Unlock()
	case action == "start":
		w.mu.Lock()
		delete(w.stopping, id)
		w.mu.Unlock()
	case action == "oom":
		if w.throttled("oom/"+id, oomThrottle) {
			return
		}
		d.Store.AddEventT(store.TopicOOM, "error", "docker", res, "O contêiner "+name+" ficou sem memória e foi encerrado (OOM). Aumente o limite de memória do app.")
	case action == "die":
		code := ev.Actor.Attributes["exitCode"]
		w.mu.Lock()
		at, onPurpose := w.stopping[id]
		onPurpose = onPurpose && w.clock().Sub(at) < stopWindow
		delete(w.stopping, id)
		w.mu.Unlock()
		if onPurpose || code == "" || code == "0" || code == "137" || code == "143" {
			return // clean exit, or a stop/kill (137 without an oom event is a SIGKILL)
		}
		if w.throttled("crash/"+id, crashThrottle) {
			return
		}
		d.Store.AddEventT(store.TopicCrash, "error", "docker", res, "O contêiner "+name+" encerrou com erro (código "+code+"); o Docker reinicia sozinho se o app estiver ativo.")
	case strings.HasPrefix(action, "health_status"):
		status := strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(action, "health_status"), ":"))
		w.mu.Lock()
		cancel := w.timers[id]
		if status != "unhealthy" {
			delete(w.timers, id)
		}
		w.mu.Unlock()
		if status != "unhealthy" {
			if cancel != nil {
				cancel()
			}
			return
		}
		d.scheduleUnhealthy(ctx, id, res, name)
	}
}

// scheduleUnhealthy starts the grace timer of an unhealthy container (one per container).
func (d *Deployer) scheduleUnhealthy(ctx context.Context, id, res, name string) {
	w := &d.dkw
	w.mu.Lock()
	if _, pending := w.timers[id]; pending {
		w.mu.Unlock()
		return
	}
	if w.timers == nil {
		w.timers = map[string]func() bool{}
	}
	since := w.clock().Add(-time.Hour)
	done := d.Store.CountEvents("docker", res, autoRestartMsg, since)
	grace := min(unhealthyGrace<<min(done, 4), unhealthyGraceMx)
	w.timers[id] = w.afterFunc(grace, func() { d.checkUnhealthy(ctx, id, res, name) })
	w.mu.Unlock()
}

// checkUnhealthy runs when the grace period ends: still unhealthy and running means restart.
func (d *Deployer) checkUnhealthy(ctx context.Context, id, res, name string) {
	w := &d.dkw
	w.mu.Lock()
	delete(w.timers, id)
	w.mu.Unlock()
	dk := d.Docker()
	info, err := dk.InspectContainer(ctx, id)
	if err != nil || !info.State.Running || info.State.Health == nil || info.State.Health.Status != "unhealthy" {
		return // gone, stopped on purpose, or recovered meanwhile
	}
	since := w.clock().Add(-time.Hour)
	done := d.Store.CountEvents("docker", res, autoRestartMsg, since)
	if done >= maxAutoRestarts {
		if d.Store.CountEvents("docker", res, "Desisti de reiniciar", since) == 0 {
			d.Store.AddEventT(store.TopicUnhealthy, "error", "docker", res,
				"Desisti de reiniciar o contêiner "+name+": continua sem responder ao teste de saúde depois de "+strconv.Itoa(maxAutoRestarts)+" reinícios na última hora. Veja os logs do app.")
		}
		return
	}
	if err := dk.RestartContainer(ctx, id, 10); err != nil {
		d.Store.AddEventT("", "warn", "docker", res, "Não consegui reiniciar o contêiner "+name+" sem resposta: "+err.Error())
		return
	}
	topic := ""
	if done == 0 { // tell the owner about the first one of the hour only
		topic = store.TopicUnhealthy
	}
	d.Store.AddEventT(topic, "warn", "docker", res,
		fmt.Sprintf("%s: o contêiner %s não respondia ao teste de saúde (%d de %d reinícios na última hora).", autoRestartMsg, name, done+1, maxAutoRestarts))
}
