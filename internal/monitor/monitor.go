// Package monitor samples CPU and memory of every app's service cgroup (or containers) into the database.
package monitor

import (
	"context"
	"path/filepath"
	"sync"
	"time"

	"github.com/viniciusdev772/br_panel/internal/docker"
	"github.com/viniciusdev772/br_panel/internal/node"
	"github.com/viniciusdev772/br_panel/internal/store"
	"github.com/viniciusdev772/br_panel/internal/sysinfo"
	"github.com/viniciusdev772/br_panel/internal/systemd"
)

const (
	// SampleEvery is the sampling interval.
	SampleEvery = 15 * time.Second
	// Retention is how long samples are kept.
	Retention = 24 * time.Hour
	// MaxChartPoints bounds the points returned for a chart.
	MaxChartPoints = 240
	// CgroupRoot is where systemd places system services in cgroup v2.
	CgroupRoot = "/sys/fs/cgroup/system.slice"
	// cgroupMount is the root of the cgroup filesystem, where container cgroups are resolved from.
	cgroupMount = "/sys/fs/cgroup"
	// statsDeadline bounds the one-shot Stats calls of a tick, so a tick never outlasts SampleEvery.
	statsDeadline = 10 * time.Second
	// retryEvery is how many ticks a container that needed the Stats fallback waits before the
	// cgroup files are tried again.
	retryEvery = 20
)

type cpuPrev struct {
	usec uint64
	at   time.Time
}

// reader returns the cumulative CPU time (µs) and the working-set memory (bytes) of one unit or
// container; ok is false when it cannot be read (stopped: a gap in the chart).
type reader func() (usec, mem uint64, ok bool)

// sampler periodically records CPU and RAM of every app.
type sampler struct {
	store  *store.Store
	cgRoot string // /sys/fs/cgroup/system.slice
	prev   map[string]cpuPrev
	// remote yields the node of an app that runs on another server (nil for local apps and when
	// the server cannot be reached). The monitor never imports cluster: server injects it.
	remote func(store.App) node.Node

	// Containers. dk is nil when the panel has no Docker client; the daemon is only asked when an
	// app or database runs in a container.
	dk       func() *docker.Client
	procRoot string // procfs of the host (a fake tree in tests)
	cgMount  string // cgroup filesystem of the host

	mu     sync.Mutex
	cgByID map[string]docker.Cgroup // cgroup of each container, resolved once from its PID
	viaAPI map[string]int           // containers read through Stats: ticks since the last cgroup attempt
}

// Run samples until ctx is cancelled. dk yields the Docker client (nil or a daemon that does not
// answer simply leave container apps without points).
func Run(ctx context.Context, st *store.Store, dk func() *docker.Client, remote func(store.App) node.Node) {
	sm := &sampler{store: st, remote: remote, cgRoot: CgroupRoot, prev: map[string]cpuPrev{}, dk: dk,
		procRoot: sysinfo.ProcRoot, cgMount: cgroupMount, cgByID: map[string]docker.Cgroup{}, viaAPI: map[string]int{}}
	tick := time.NewTicker(SampleEvery)
	defer tick.Stop()
	lastPrune := time.Time{}
	for {
		sm.sample(time.Now())
		if time.Since(lastPrune) > time.Hour {
			st.PruneMetrics(time.Now().Add(-Retention))
			lastPrune = time.Now()
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (sm *sampler) sample(now time.Time) {
	seen := map[string]bool{}
	// record stores one chart point for key, summing the CPU and memory of all its readers (the
	// instances of an app).
	record := func(key string, readers ...reader) {
		var usec, mem uint64
		ok := false
		for _, rd := range readers {
			if u, m, found := rd(); found {
				usec, mem, ok = usec+u, mem+m, true
			}
		}
		if !ok { // stopped: leave a gap in the chart
			return
		}
		seen[key] = true
		cpu := 0.0
		if p, had := sm.prev[key]; had && usec >= p.usec {
			if dt := now.Sub(p.at).Microseconds(); dt > 0 {
				cpu = float64(usec-p.usec) / float64(dt) * 100
			}
		}
		sm.prev[key] = cpuPrev{usec, now}
		_ = sm.store.InsertMetrics(key, []store.Point{{TS: now.Unix(), CPU: round1(cpu), Mem: int64(mem)}})
	}
	unitReaders := func(units ...string) []reader {
		var out []reader
		for _, unit := range units {
			dir := filepath.Join(sm.cgRoot, unit)
			out = append(out, func() (uint64, uint64, bool) { return sysinfo.ReadCgroup(dir) })
		}
		return out
	}

	apps, dbs := sm.store.List(), sm.store.ListDatabases()
	var groups map[string][]reader
	for _, a := range apps {
		if a.IsDocker() {
			groups = sm.containerGroups()
			break
		}
	}
	if groups == nil {
		for _, d := range dbs {
			if d.Runtime == store.RuntimeDocker {
				groups = sm.containerGroups()
				break
			}
		}
	}
	remoteReadings := sm.fetchRemote(apps, dbs)
	remoteReader := func(nodeName, unit string) reader {
		return func() (uint64, uint64, bool) {
			s, ok := remoteReadings[nodeName][unit]
			return s.CPUUsec, s.MemBytes, ok && s.OK
		}
	}
	for _, a := range apps {
		if a.IsDocker() {
			record(a.Name, groups[a.Name]...)
			continue
		}
		if a.Remote() {
			// A server with no contact has no readings: a gap in the chart, never a zero.
			var rds []reader
			for _, unit := range systemd.ReplicaUnits(a.Name, a.Replicas) {
				rds = append(rds, remoteReader(a.Node, unit))
			}
			record(a.Name, rds...)
			continue
		}
		record(a.Name, unitReaders(systemd.ReplicaUnits(a.Name, a.Replicas)...)...)
	}
	for _, d := range dbs { // databases are stored under "db:<name>"
		if d.Runtime == store.RuntimeDocker {
			record(DBKey(d.Name), groups[DBKey(d.Name)]...)
			continue
		}
		if d.Node != "" { // its unit runs on that server: read through the agent, like remote apps
			record(DBKey(d.Name), remoteReader(d.Node, systemd.DBUnitName(d.Name)))
			continue
		}
		record(DBKey(d.Name), unitReaders(systemd.DBUnitName(d.Name))...)
	}
	for name := range sm.prev {
		if !seen[name] {
			delete(sm.prev, name)
		}
	}
}

// remoteDeadline bounds the readings of one server in a tick.
const remoteDeadline = 8 * time.Second

// fetchRemote reads, in parallel and one request per server, the units of the systemd apps that
// run on other servers. A server that fails is simply absent from the result.
func (sm *sampler) fetchRemote(apps []store.App, dbs []store.Database) map[string]map[string]node.CgroupSample {
	units := map[string][]string{}
	nodes := map[string]node.Sampler{}
	if sm.remote == nil {
		return nil
	}
	add := func(a store.App, list ...string) {
		if _, seen := nodes[a.Node]; !seen {
			sampler, _ := sm.remote(a).(node.Sampler)
			nodes[a.Node] = sampler
		}
		units[a.Node] = append(units[a.Node], list...)
	}
	for _, a := range apps {
		if a.Remote() && !a.IsDocker() {
			add(a, systemd.ReplicaUnits(a.Name, a.Replicas)...)
		}
	}
	for _, d := range dbs { // systemd databases on another server (docker ones stay on this server)
		if d.Node != "" && d.Runtime != store.RuntimeDocker {
			add(store.App{Name: d.Name, Node: d.Node}, systemd.DBUnitName(d.Name))
		}
	}
	out := map[string]map[string]node.CgroupSample{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for name, list := range units {
		sampler := nodes[name]
		if sampler == nil {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(context.Background(), remoteDeadline)
			defer cancel()
			got, err := sampler.Cgroups(ctx, list)
			if err != nil {
				return
			}
			m := map[string]node.CgroupSample{}
			for _, s := range got {
				m[s.Unit] = s
			}
			mu.Lock()
			out[name] = m
			mu.Unlock()
		}()
	}
	wg.Wait()
	return out
}

// DBKey is the metrics key of a database (app names cannot contain a colon, so keys never collide).
func DBKey(name string) string { return "db:" + name }

func round1(f float64) float64 { return float64(int64(f*10+0.5)) / 10 }

// Bucket picks a bucket size so a range has at most MaxChartPoints points.
func Bucket(d time.Duration) int64 {
	b := int64(d.Seconds()) / MaxChartPoints
	if b < int64(SampleEvery.Seconds()) {
		b = int64(SampleEvery.Seconds())
	}
	return b
}
