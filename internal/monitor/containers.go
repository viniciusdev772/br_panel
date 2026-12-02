package monitor

import (
	"context"
	"sync"
	"time"

	"github.com/viniciusdev772/br_panel/internal/docker"
)

// Labels of panel containers that decide which metrics key they belong to (the deploy package
// writes them; a compose service carries them too).
const (
	labelManaged = "brpanel.managed"
	labelApp     = "brpanel.app"
	labelDB      = "brpanel.db"
)

// sample is the answer of one container reader.
type sample struct{ usec, mem uint64 }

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
	for _, t := range all {
		s, ok := results[t.id]
		groups[t.key] = append(groups[t.key], func() (uint64, uint64, bool) { return s.usec, s.mem, ok })
	}
	return groups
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
		if u, m, err := cg.Read(); err == nil {
			delete(sm.viaAPI, id)
			return sample{u, m}, true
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
	u, m, err := cg.Read()
	if err != nil {
		sm.viaAPI[id] = 0
		return sample{}, false
	}
	sm.cgByID[id] = cg
	delete(sm.viaAPI, id)
	return sample{u, m}, true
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
			out[id] = sample{st.CPUMicros(), st.MemUsage}
			mu.Unlock()
		}()
	}
	wg.Wait()
	return out
}
