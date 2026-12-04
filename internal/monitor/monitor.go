// Package monitor samples the host, every app's service cgroup (or containers) and the other
// servers into the database, every SampleEvery.
package monitor

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/viniciusdev772/br_panel/internal/docker"
	"github.com/viniciusdev772/br_panel/internal/node"
	"github.com/viniciusdev772/br_panel/internal/store"
	"github.com/viniciusdev772/br_panel/internal/sysinfo"
	"github.com/viniciusdev772/br_panel/internal/systemd"
)

const (
	// SampleEvery is the sampling interval.
	SampleEvery = 15 * time.Second
	// Retention is how long samples of the old `metrics` table (autoscale, app charts) are kept.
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
	// compactEvery is how often closed buckets are rolled into the coarser tiers.
	compactEvery = time.Minute
	// LocalHost is the target of the machine the panel runs on.
	LocalHost = "host:local"
)

// cpuPrev is the previous reading of a key: cumulative counters of its cgroups.
type cpuPrev struct {
	usec uint64
	at   time.Time
	thr  uint64
	ioR  uint64
	ioW  uint64
	rx   uint64
	tx   uint64
}

// reading is what one unit or container reports; sums over the instances of an app.
type reading struct {
	usec, thr, mem, memLimit, ioR, ioW, pids, rx, tx uint64
	hasLimit, hasIO, hasPids, hasNet                 bool
}

func (r *reading) add(o reading) {
	r.usec += o.usec
	r.thr += o.thr
	r.mem += o.mem
	r.memLimit += o.memLimit
	r.ioR += o.ioR
	r.ioW += o.ioW
	r.pids += o.pids
	r.rx += o.rx
	r.tx += o.tx
	r.hasLimit = r.hasLimit || o.hasLimit
	r.hasIO = r.hasIO || o.hasIO
	r.hasPids = r.hasPids || o.hasPids
	r.hasNet = r.hasNet || o.hasNet
}

func fromCg(s sysinfo.CgStats) reading {
	return reading{usec: s.CPUUsec, thr: s.ThrottledUsec, mem: s.Mem, memLimit: s.MemLimit, hasLimit: s.HasLimit,
		ioR: s.IORead, ioW: s.IOWrite, hasIO: s.HasIO, pids: s.Pids, hasPids: s.HasPids}
}

// reader returns the cumulative readings of one unit or container; ok is false when it cannot be
// read (stopped: a gap in the chart).
type reader func() (reading, bool)

// sampler periodically records the host, every app and every other server.
type sampler struct {
	store  *store.Store
	cgRoot string // /sys/fs/cgroup/system.slice
	prev   map[string]cpuPrev
	// remote yields the node of an app that runs on another server (nil for local apps and when
	// the server cannot be reached). The monitor never imports cluster: server injects it.
	remote func(store.App) node.Node
	// servers yields the node of a server by name (nil when it has no tunnel now).
	servers func(name string) node.Node

	// host reads this machine's /proc (nil = not recorded: tests of apps only).
	host *sysinfo.HostCollector
	// nrestarts asks systemd for the NRestarts of units (nil = systemd.Restarts).
	nrestarts func(units []string) map[string]uint64
	// withCounts makes the tick also count the containers of the daemon (host:local).
	withCounts bool

	// Containers. dk is nil when the panel has no Docker client; the daemon is only asked when an
	// app or database runs in a container.
	dk       func() *docker.Client
	procRoot string // procfs of the host (a fake tree in tests)
	cgMount  string // cgroup filesystem of the host

	mu         sync.Mutex
	cgByID     map[string]docker.Cgroup // cgroup of each container, resolved once from its PID
	viaAPI     map[string]int           // containers read through Stats: ticks since the last cgroup attempt
	rcByID     map[string]rcInfo        // RestartCount of each container, refreshed every few reads
	ctRestarts map[string]uint64        // restarts of this tick, by metrics key (containers)
	restartLog map[string][]time.Time   // container ID -> when its RestartCount last grew (last hour)

	lastRestarts map[string]uint64 // by key, to turn an increase into an event
}

// Run samples until ctx is cancelled. dk yields the Docker client (nil or a daemon that does not
// answer simply leave container apps without points). servers yields the node of another
// server by name (nil disables the readings of other servers).
func Run(ctx context.Context, st *store.Store, dk func() *docker.Client, remote func(store.App) node.Node, servers func(string) node.Node) {
	sm := &sampler{store: st, remote: remote, servers: servers, cgRoot: CgroupRoot, prev: map[string]cpuPrev{}, dk: dk,
		procRoot: sysinfo.ProcRoot, cgMount: cgroupMount, host: &sysinfo.HostCollector{}, withCounts: true,
		cgByID: map[string]docker.Cgroup{}, viaAPI: map[string]int{}}
	tick := time.NewTicker(SampleEvery)
	defer tick.Stop()
	lastPrune, lastCompact := time.Time{}, time.Time{}
	for {
		now := time.Now()
		sm.sample(now)
		if time.Since(lastCompact) >= compactEvery {
			_ = st.CompactPoints(now)
			lastCompact = now
		}
		if time.Since(lastPrune) > time.Hour {
			st.PruneMetrics(now.Add(-Retention))
			lastPrune = now
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// TargetOf is the metrics target of a store key: "db:<name>" stays, an app name becomes "app:<name>".
func TargetOf(key string) string {
	if strings.HasPrefix(key, "db:") {
		return key
	}
	return "app:" + key
}

func (sm *sampler) sample(now time.Time) {
	seen := map[string]bool{}
	var out []store.Sample
	emit := func(target, name, label string, v float64) {
		out = append(out, store.Sample{Target: target, Name: name, Label: label, Value: v})
	}
	// record stores one point for key, summing the readings of all its readers (the instances of
	// an app).
	record := func(key string, readers ...reader) {
		var sum reading
		ok := false
		for _, rd := range readers {
			if r, found := rd(); found {
				sum.add(r)
				ok = true
			}
		}
		if !ok { // stopped: leave a gap in the chart
			return
		}
		seen[key] = true
		cpu := 0.0
		p, had := sm.prev[key]
		target := TargetOf(key)
		if had {
			if dt := now.Sub(p.at).Microseconds(); dt > 0 {
				if sum.usec >= p.usec {
					cpu = float64(sum.usec-p.usec) / float64(dt) * 100
					emit(target, "cpu", "", round2(cpu))
				}
				if sum.thr >= p.thr {
					emit(target, "cpu.throttled", "", round2(min(float64(sum.thr-p.thr)/float64(dt)*100, 100)))
				}
				secs := float64(dt) / 1e6
				if sum.hasIO && sum.ioR >= p.ioR && sum.ioW >= p.ioW {
					emit(target, "io.read", "", round2(float64(sum.ioR-p.ioR)/secs))
					emit(target, "io.write", "", round2(float64(sum.ioW-p.ioW)/secs))
				}
				if sum.hasNet && sum.rx >= p.rx && sum.tx >= p.tx {
					emit(target, "net.rx", "", round2(float64(sum.rx-p.rx)/secs))
					emit(target, "net.tx", "", round2(float64(sum.tx-p.tx)/secs))
				}
			}
		}
		sm.prev[key] = cpuPrev{usec: sum.usec, at: now, thr: sum.thr, ioR: sum.ioR, ioW: sum.ioW, rx: sum.rx, tx: sum.tx}
		emit(target, "mem.used", "", float64(sum.mem))
		if sum.hasLimit {
			emit(target, "mem.limit", "", float64(sum.memLimit))
		}
		if sum.hasPids {
			emit(target, "pids", "", float64(sum.pids))
		}
		// The autoscaler and the old app charts keep reading the `metrics` table.
		_ = sm.store.InsertMetrics(key, []store.Point{{TS: now.Unix(), CPU: round1(cpu), Mem: int64(sum.mem)}})
	}
	unitReaders := func(units ...string) []reader {
		var rs []reader
		for _, unit := range units {
			dir := filepath.Join(sm.cgRoot, unit)
			rs = append(rs, func() (reading, bool) {
				s, ok := sysinfo.ReadCgroupV2(dir)
				return fromCg(s), ok
			})
		}
		return rs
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
		return func() (reading, bool) {
			s, ok := remoteReadings[nodeName][unit]
			return reading{usec: s.CPUUsec, mem: s.MemBytes}, ok && s.OK
		}
	}
	unitsOfKey := map[string][]string{} // local systemd units, to ask systemd for their restarts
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
		units := systemd.ReplicaUnits(a.Name, a.Replicas)
		unitsOfKey[a.Name] = units
		record(a.Name, unitReaders(units...)...)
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
		unitsOfKey[DBKey(d.Name)] = []string{systemd.DBUnitName(d.Name)}
		record(DBKey(d.Name), unitReaders(systemd.DBUnitName(d.Name))...)
	}
	for key, n := range sm.restartCounts(unitsOfKey, seen) {
		emit(TargetOf(key), "restarts", "", float64(n))
	}
	for name := range sm.prev {
		if !seen[name] {
			delete(sm.prev, name)
		}
	}

	if sm.host != nil {
		for _, s := range sm.host.Collect(now) {
			emit(LocalHost, s.Name, s.Label, s.Value)
		}
		if sm.withCounts {
			for name, v := range sm.containerCounts(now) {
				emit(LocalHost, name, "", v)
			}
		}
	}
	out = append(out, sm.fetchHosts(now)...)
	_ = sm.store.InsertSamples(now.Unix(), out)
}

// restartCounts returns the restarts of the keys that were read in this tick, from systemd (one
// `systemctl show` for all units) and from the containers, and records an event when a count grew.
// A key is left out unless every unit answered: a missing reading is never a zero.
func (sm *sampler) restartCounts(units map[string][]string, seen map[string]bool) map[string]uint64 {
	out := map[string]uint64{}
	var all []string
	for key, us := range units {
		if seen[key] {
			all = append(all, us...)
		}
	}
	fetch := sm.nrestarts
	if fetch == nil {
		fetch = systemd.Restarts
	}
	if len(all) > 0 {
		got := fetch(all)
		for key, us := range units {
			if !seen[key] {
				continue
			}
			var total uint64
			complete := true
			for _, u := range us {
				n, ok := got[u]
				complete = complete && ok
				total += n
			}
			if complete {
				out[key] = total
			}
		}
	}
	sm.mu.Lock()
	for key, n := range sm.ctRestarts {
		if seen[key] {
			out[key] = n
		}
	}
	sm.mu.Unlock()
	if sm.lastRestarts == nil {
		sm.lastRestarts = map[string]uint64{}
	}
	for key, n := range out {
		if last, had := sm.lastRestarts[key]; had && n > last {
			name := strings.TrimPrefix(key, "db:")
			kind := "app"
			if strings.HasPrefix(key, "db:") {
				kind = "database"
			}
			sm.store.AddEventT("", "warn", kind, name, fmt.Sprintf("Reiniciou sozinho (%d vez(es) desde a última leitura).", n-last))
		}
		sm.lastRestarts[key] = n
	}
	for key := range sm.lastRestarts {
		if _, ok := out[key]; !ok {
			delete(sm.lastRestarts, key)
		}
	}
	return out
}

// remoteDeadline bounds the readings of one server in a tick.
const remoteDeadline = 8 * time.Second

// fetchHosts asks every connected server for its host metrics, in parallel. A server with no
// tunnel or that fails to answer records nothing: a gap, never a zero.
func (sm *sampler) fetchHosts(now time.Time) []store.Sample {
	if sm.servers == nil {
		return nil
	}
	var mu sync.Mutex
	var wg sync.WaitGroup
	var out []store.Sample
	for _, n := range sm.store.ListNodes() {
		hs, _ := sm.servers(n.Name).(node.HostSampler)
		if hs == nil {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(context.Background(), remoteDeadline)
			defer cancel()
			got, err := hs.HostMetrics(ctx)
			if err != nil {
				return
			}
			target := "host:" + n.Name
			kept := 0
			mu.Lock()
			for _, s := range got {
				if kept >= maxRemoteSamples {
					break
				}
				if validRemoteSample(s) {
					out = append(out, store.Sample{Target: target, Name: s.Name, Label: s.Label, Value: s.Value})
					kept++
				}
			}
			mu.Unlock()
		}()
	}
	wg.Wait()
	return out
}

// maxRemoteSamples bounds what one server's answer adds to a tick. A real host sends a few dozen
// (one series per interface, disk and mount besides the fixed ones); a compromised agent could
// otherwise send a million distinct labels every tick and fill the panel's database.
const maxRemoteSamples = 1024

// validRemoteSample accepts only the host metrics the panel knows, with finite values and a
// short, printable label: what a remote server sends is never trusted to name a series, and the
// label reaches alert messages and the notification channels.
func validRemoteSample(s sysinfo.Sample) bool {
	return KnownHostMetric(s.Name) && len(s.Label) <= 128 && printableLabel(s.Label) && s.Value == s.Value && s.Value < 1e18 && s.Value > -1e18
}

// printableLabel refuses control characters and invalid UTF-8 (a mount point or an interface name
// never has them).
func printableLabel(l string) bool {
	if !utf8.ValidString(l) {
		return false
	}
	for _, r := range l {
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0) {
			return false
		}
	}
	return true
}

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
func round2(f float64) float64 { return float64(int64(f*100+0.5)) / 100 }

// Bucket picks a bucket size so a range has at most MaxChartPoints points.
func Bucket(d time.Duration) int64 {
	b := int64(d.Seconds()) / MaxChartPoints
	if b < int64(SampleEvery.Seconds()) {
		b = int64(SampleEvery.Seconds())
	}
	return b
}
