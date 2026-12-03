package server

import (
	"sync"
	"time"

	"github.com/viniciusdev772/br_panel/internal/node"
	"github.com/viniciusdev772/br_panel/internal/store"
	"github.com/viniciusdev772/br_panel/internal/sysinfo"
)

// remoteNodeOf is the node of an app that runs on another server (the monitor's injected function).
func (s *Server) remoteNodeOf(a store.App) node.Node {
	if !a.Remote() {
		return nil
	}
	return s.serverNode(a.Node)
}

const (
	remoteStateWait  = 2 * time.Second  // how long the overview waits for one server
	remoteStateFresh = 4 * time.Second  // an answer this young is reused
	remoteStateStale = 30 * time.Second // older than this, "unknown" is more honest than the last answer
)

// remoteCache keeps the last state of each app on another server, so the overview (one loop for
// every open tab) never waits long for a slow server: it answers from the cache or "unknown".
type remoteCache struct {
	mu       sync.Mutex
	state    map[string]cachedState
	inflight map[string]bool
}

type cachedState struct {
	val string
	at  time.Time
}

// get returns fetch's answer, waiting at most wait. While a previous query for key is still
// running no second one is started.
func (c *remoteCache) get(key string, wait time.Duration, fetch func() string) string {
	c.mu.Lock()
	if c.state == nil {
		c.state, c.inflight = map[string]cachedState{}, map[string]bool{}
	}
	cur, have := c.state[key]
	if have && time.Since(cur.at) < remoteStateFresh {
		c.mu.Unlock()
		return cur.val
	}
	stale := func() string {
		if have && time.Since(cur.at) < remoteStateStale {
			return cur.val
		}
		return "unknown"
	}
	if c.inflight[key] {
		c.mu.Unlock()
		return stale()
	}
	c.inflight[key] = true
	c.mu.Unlock()

	done := make(chan string, 1)
	go func() {
		v := fetch()
		c.mu.Lock()
		delete(c.inflight, key)
		c.state[key] = cachedState{v, time.Now()}
		c.mu.Unlock()
		done <- v
	}()
	select {
	case v := <-done:
		return v
	case <-time.After(wait):
		c.mu.Lock()
		cur, have = c.state[key]
		c.mu.Unlock()
		return stale()
	}
}

// appState is the systemd state of an app. An app on another server goes through the cache, and a
// server without a tunnel is "unknown" without trying.
func (s *Server) appState(a store.App) string {
	if !a.Remote() {
		return s.dep.State(a)
	}
	if hub := s.currentHub(); hub == nil || !hub.Online(a.Node) {
		return "unknown"
	}
	return s.remote.get(a.Name, remoteStateWait, func() string { return s.dep.State(a) })
}

// hostWithin reads the host stats of n, giving up (zero stats) after wait.
func hostWithin(n node.Node, dataDir string, wait time.Duration) sysinfo.HostStats {
	ch := make(chan sysinfo.HostStats, 1)
	go func() { ch <- n.Host(dataDir) }()
	select {
	case h := <-ch:
		return h
	case <-time.After(wait):
		return sysinfo.HostStats{}
	}
}
