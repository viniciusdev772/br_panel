package monitor

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/viniciusdev772/br_panel/internal/docker"
	"github.com/viniciusdev772/br_panel/internal/sysinfo"
)

// Labels of panel containers that decide which metrics key they belong to (the deploy package
// writes them; a compose service carries them too).
const (
	labelManaged = "brpanel.managed"
	labelApp     = "brpanel.app"
	labelDB      = "brpanel.db"
)

// sample is the answer of one container reader.
type sample = reading

// containerGroups lists the running panel containers once and returns a reader per container,
// grouped by the metrics key of their app (or "db:<name>"). A daemon that is down yields no
// readers: the charts get a gap, never an error.
func (sm *sampler) containerGroups() map[string][]reader {
	groups := map[string][]reader{}
	if sm.dk == nil {
		return groups
	}
	dk := sm.dk()
	if dk == nil {
		return groups
	}
	ctx, cancel := context.WithTimeout(context.Background(), statsDeadline)
	defer cancel()
	list, err := dk.ListContainers(ctx, docker.ListOpts{Filters: map[string][]string{
		"label": {labelManaged + "=1"}, "status": {"running"}}})
	if err != nil {
		return groups
	}
	sm.mu.Lock()
	defer sm.mu.Unlock()
	live := map[string]bool{}
	type target struct{ id, key string }
	var all []target
	for _, c := range list {
		key := ""
		switch {
		case c.Labels[labelApp] != "":
			key = c.Labels[labelApp]
		case c.Labels[labelDB] != "":
			key = DBKey(c.Labels[labelDB])
		default:
			continue
		}
		live[c.ID] = true
		all = append(all, target{c.ID, key})
	}
	for id := range sm.cgByID {
		if !live[id] {
			delete(sm.cgByID, id)
		}
	}
	for id := range sm.viaAPI {
		if !live[id] {
			delete(sm.viaAPI, id)
		}
	}
	for id := range sm.rcByID {
		if !live[id] {
			delete(sm.rcByID, id)
		}
	}
	// First pass: the cgroup files (cached by container ID; resolved again when a read fails, as
	// the PID changes when a container restarts). The rest goes through the Stats API at once.
	results := map[string]sample{}
	var needAPI []string
	for _, t := range all {
		if s, ok := sm.readCgroup(ctx, dk, t.id); ok {
			results[t.id] = s
			continue
		}
		needAPI = append(needAPI, t.id)
	}
	for id, s := range sm.statsOf(ctx, dk, needAPI) {
		results[id] = s
	}
	sm.ctRestarts = map[string]uint64{}
	for _, t := range all {
		s, ok := results[t.id]
		groups[t.key] = append(groups[t.key], func() (reading, bool) { return s, ok })
		if rc, known := sm.rcByID[t.id]; known && ok {
			sm.ctRestarts[t.key] += rc.n
		}
	}
	return groups
}

// rcInfo is the RestartCount last read from the daemon and how many reads ago.
type rcInfo struct {
	n   uint64
	age int
}

// refreshEvery is how many cached reads pass between two inspects of a container, to follow its
// RestartCount without calling the daemon on every tick.
const refreshEvery = 4

// noteRestarts stores the RestartCount of a container and remembers when it grew (the last hour
// feeds containers.restarted1h).
func (sm *sampler) noteRestarts(id string, n uint64) {
	if sm.rcByID == nil {
		sm.rcByID = map[string]rcInfo{}
	}
	if old, had := sm.rcByID[id]; had && n > old.n {
		if sm.restartLog == nil {
			sm.restartLog = map[string][]time.Time{}
		}
		sm.restartLog[id] = append(sm.restartLog[id], time.Now())
	}
	sm.rcByID[id] = rcInfo{n: n}
}

// refreshRestarts ages the cached RestartCount of a container and asks the daemon again every
// refreshEvery reads. Called with sm.mu held.
func (sm *sampler) refreshRestarts(ctx context.Context, dk *docker.Client, id string) {
	rc, ok := sm.rcByID[id]
	if !ok {
		return
	}
	rc.age++
	sm.rcByID[id] = rc
	if rc.age < refreshEvery {
		return
	}
	if info, err := dk.InspectContainer(ctx, id); err == nil {
		sm.noteRestarts(id, uint64(info.RestartCount))
	}
}

// readCg reads one container cgroup: v2 gives everything (I/O, pids, limit, the network of the
// container's first process); v1 only CPU and memory.
func (sm *sampler) readCg(cg docker.Cgroup) (sample, error) {
	if cg.Version == 2 {
		st, ok := sysinfo.ReadCgroupV2(cg.Dir)
		if !ok {
			return sample{}, docker.ErrNoCgroup
		}
		s := fromCg(st)
		if pid := firstPID(cg.Dir); pid > 0 {
			if rx, tx, ok := sysinfo.ContainerNet(sm.procRoot, pid); ok {
				s.rx, s.tx, s.hasNet = rx, tx, true
			}
		}
		return s, nil
	}
	u, m, err := cg.Read()
	return sample{usec: u, mem: m}, err
}

// firstPID is the first process of a cgroup (cgroup.procs): it shares the container's network
// namespace, so its /proc/<pid>/net/dev is the container's traffic. 0 when there is none.
func firstPID(dir string) int {
	b, err := os.ReadFile(filepath.Join(dir, "cgroup.procs"))
	if err != nil {
		return 0
	}
	f := strings.Fields(string(b))
	if len(f) == 0 {
		return 0
	}
	pid, _ := strconv.Atoi(f[0])
	return pid
}

// containerCounts counts the running containers of the daemon for the host:local overview:
// total, unhealthy, without a healthcheck, and restarted in the last hour (containers the panel
// manages). Nil when the daemon does not answer: no zeros are invented.
func (sm *sampler) containerCounts(now time.Time) map[string]float64 {
	if sm.dk == nil {
		return nil
	}
	dk := sm.dk()
	if dk == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), statsDeadline)
	defer cancel()
	list, err := dk.ListContainers(ctx, docker.ListOpts{Filters: map[string][]string{"status": {"running"}}})
	if err != nil {
		return nil
	}
	var unhealthy, nohealth float64
	for _, c := range list {
		switch {
		case strings.Contains(c.Status, "(unhealthy)"):
			unhealthy++
		case strings.Contains(c.Status, "(healthy)"), strings.Contains(c.Status, "(health: starting)"):
		default:
			nohealth++
		}
	}
	sm.mu.Lock()
	defer sm.mu.Unlock()
	restarted := 0.0
	for id, log := range sm.restartLog {
		keep := log[:0]
		for _, at := range log {
			if now.Sub(at) < time.Hour {
				keep = append(keep, at)
			}
		}
		if len(keep) == 0 {
			delete(sm.restartLog, id)
			continue
		}
		sm.restartLog[id] = keep
		restarted++
	}
	return map[string]float64{"containers.total": float64(len(list)), "containers.unhealthy": unhealthy,
		"containers.nohealth": nohealth, "containers.restarted1h": restarted}
}

// readCgroup reads a container through its cgroup files, resolving them from the PID when they
// are not cached. Containers already known to need the API are retried only every retryEvery ticks.
func (sm *sampler) readCgroup(ctx context.Context, dk *docker.Client, id string) (sample, bool) {
	if n, via := sm.viaAPI[id]; via {
		sm.viaAPI[id] = n + 1
		if (n+1)%retryEvery != 0 {
			return sample{}, false
		}
	}
	if cg, ok := sm.cgByID[id]; ok {
		if s, err := sm.readCg(cg); err == nil {
			sm.refreshRestarts(ctx, dk, id)
			delete(sm.viaAPI, id)
			return s, true
		}
		delete(sm.cgByID, id)
	}
	info, err := dk.InspectContainer(ctx, id)
	if err != nil {
		return sample{}, false
	}
	cg, err := docker.CgroupDir(sm.procRoot, sm.cgMount, info.State.Pid)
	if err != nil {
		sm.viaAPI[id] = 0
		return sample{}, false
	}
	s, err := sm.readCg(cg)
	if err != nil {
		sm.viaAPI[id] = 0
		return sample{}, false
	}
	sm.cgByID[id] = cg
	delete(sm.viaAPI, id)
	sm.noteRestarts(id, uint64(info.RestartCount))
	return s, true
}

// statsOf asks the daemon for one sample of each container, in parallel, bounded by the tick's
// deadline. It is the fallback for hosts whose cgroup files the panel cannot read.
func (sm *sampler) statsOf(ctx context.Context, dk *docker.Client, ids []string) map[string]sample {
	out := map[string]sample{}
	if len(ids) == 0 {
		return out
	}
	ctx, cancel := context.WithTimeout(ctx, statsDeadline-time.Second)
	defer cancel()
	var wg sync.WaitGroup
	var mu sync.Mutex
	sem := make(chan struct{}, 8)
	for _, id := range ids {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			st, err := dk.Stats(ctx, id)
			if err != nil {
				return
			}
			mu.Lock()
			out[id] = sample{usec: st.CPUMicros(), mem: st.MemUsage}
			mu.Unlock()
		}()
	}
	wg.Wait()
	return out
}
