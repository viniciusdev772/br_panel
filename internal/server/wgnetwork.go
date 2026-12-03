package server

import (
	"context"
	"fmt"
	"log"
	"sort"
	"sync"
	"time"

	"github.com/viniciusdev772/br_panel/internal/node"
	"github.com/viniciusdev772/br_panel/internal/settings"
	"github.com/viniciusdev772/br_panel/internal/store"
)

// The shape of the private network (docs/adr/0010): a star (default) or a mesh, where every server
// also gets the others as peers. In a mesh a pair falls back to passing through this server (the
// hub) when neither side can be dialed (both behind NAT) or when the direct handshake never
// happened within meshGrace of the configuration being applied.

// meshGrace is how long a freshly applied mesh gets to complete its handshakes before a pair
// without one is sent through the hub.
const meshGrace = 100 * time.Second

// netState is what the network code remembers between calls.
type netState struct {
	mu     sync.Mutex
	failed map[string]bool // "a|b" (sorted) pairs that fell back to the hub
	meshAt time.Time       // when a mesh configuration was last applied

	fwMu sync.Mutex
	fw   map[string]fwRecord // firewall result per server ("" = this one)
}

func pairKey(a, b string) string {
	if a > b {
		a, b = b, a
	}
	return a + "|" + b
}

func (n *netState) viaHub(a, b string) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.failed[pairKey(a, b)]
}

func (n *netState) setFailed(pairs [][2]string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.failed == nil {
		n.failed = map[string]bool{}
	}
	for _, p := range pairs {
		n.failed[pairKey(p[0], p[1])] = true
	}
}

func (n *netState) reset() {
	n.mu.Lock()
	n.failed = nil
	n.mu.Unlock()
}

// onlineNode is the server called name when its tunnel is open, nil otherwise.
func (s *Server) onlineNode(name string) node.Node {
	h := s.currentHub()
	if h == nil || !h.Online(name) {
		return nil
	}
	return h.Node(name)
}

// meshMembers lists the servers that have an address and a key. Host is only set for a public
// address, which is where a peer may dial (a server behind NAT is still listed, without one).
func (s *Server) meshMembers() []node.MeshMember {
	var ms []node.MeshMember
	for _, n := range s.store.ListNodes() {
		if n.WGIP == "" || !node.WGKeyOK(n.WGPubKey) {
			continue
		}
		ms = append(ms, node.MeshMember{Name: n.Name, IP: n.WGIP, PubKey: n.WGPubKey, Host: node.EndpointHost(n.PublicIP)})
	}
	return ms
}

// applyNetwork writes the network configuration of this server and, in a mesh or with full, of
// every server whose tunnel is open (remotes names them; nil = offline, which keeps its last
// configuration and gets the new one when it reconnects). The star without full only rewrites the
// hub, as a server joining or leaving needs nothing else. The caller holds wgMu.
func (s *Server) applyNetwork(ctx context.Context, self node.Node, full bool, remotes func(string) node.Node) error {
	mesh := s.settings().WGModeN() == settings.WGModeMesh
	if !mesh && !full {
		return s.applyHubWG(ctx, self)
	}
	hubKey, err := self.WireGuard(ctx, node.WGConfig{})
	if err != nil {
		return err
	}
	port := s.settings().WGPortN()
	members := s.meshMembers()
	plan := node.PlanNetwork(mesh, store.WGHub, hubKey, port, members, s.netst.viaHub)
	var failed []string
	for _, m := range members {
		r := remotes(m.Name)
		if r == nil {
			continue
		}
		if _, err := r.WireGuard(ctx, plan.Spokes[m.Name]); err != nil {
			failed = append(failed, fmt.Sprintf("%s: %v", m.Name, err))
		}
	}
	if _, err := self.WireGuard(ctx, plan.Hub); err != nil {
		return err
	}
	if mesh {
		s.netst.mu.Lock()
		s.netst.meshAt = time.Now()
		s.netst.mu.Unlock()
		time.AfterFunc(meshGrace, s.checkMesh)
	}
	if len(failed) > 0 {
		return fmt.Errorf("rede privada: %v", failed)
	}
	return nil
}

// resyncNetwork reapplies the whole network in the background (the mode or the port changed).
func (s *Server) resyncNetwork() {
	if s.wgSelf == nil {
		return
	}
	s.netst.reset()
	go func() {
		s.wgMu.Lock()
		defer s.wgMu.Unlock()
		ctx, cancel := context.WithTimeout(s.hubCtx(), wgSyncTimeout)
		defer cancel()
		if err := s.applyNetwork(ctx, s.wgSelf, true, s.onlineNode); err != nil {
			log.Printf("servidores: rede privada: %v", err)
			s.store.AddEventT("", "warn", "app", "", "Rede privada: "+err.Error())
		}
	}()
}

// checkMesh looks at the handshakes of a mesh that was applied meshGrace ago and sends the pairs
// that never completed one through the hub.
func (s *Server) checkMesh() {
	if s.wgSelf == nil || s.settings().WGModeN() != settings.WGModeMesh {
		return
	}
	s.wgMu.Lock()
	defer s.wgMu.Unlock()
	s.netst.mu.Lock()
	age := time.Since(s.netst.meshAt)
	s.netst.mu.Unlock()
	if age < meshGrace-time.Second {
		return // a newer configuration is still settling; its own timer will look
	}
	ctx, cancel := context.WithTimeout(s.hubCtx(), time.Minute)
	defer cancel()
	members := s.meshMembers()
	status := map[string]node.WGStatus{}
	for _, m := range members {
		if st, ok := s.onlineNode(m.Name).(node.WGStatuser); ok {
			if v, err := st.WGStatus(ctx); err == nil && v.Up {
				status[m.Name] = v
			}
		}
	}
	bad := meshFailures(members, status, s.netst.viaHub)
	if len(bad) == 0 {
		return
	}
	s.netst.setFailed(bad)
	for _, p := range bad {
		s.store.AddEventT("", "warn", "app", p[0], "Sem conexão direta com "+p[1]+" na rede privada: o tráfego passa por este servidor.")
	}
	if err := s.applyNetwork(ctx, s.wgSelf, true, s.onlineNode); err != nil {
		log.Printf("servidores: rede privada (malha): %v", err)
	}
}

// meshFailures returns the pairs planned as direct whose two ends both report no handshake with
// each other. Only pairs with both statuses known are judged: an unreachable server proves nothing.
func meshFailures(members []node.MeshMember, status map[string]node.WGStatus, viaHub func(a, b string) bool) [][2]string {
	shook := func(from node.MeshMember, to node.MeshMember) bool {
		for _, p := range status[from.Name].Peers {
			if p.PublicKey == to.PubKey && !p.Handshake.IsZero() {
				return true
			}
		}
		return false
	}
	var bad [][2]string
	for i, a := range members {
		for _, b := range members[i+1:] {
			_, okA := status[a.Name]
			_, okB := status[b.Name]
			if !okA || !okB || (a.Host == "" && b.Host == "") || viaHub(a.Name, b.Name) {
				continue
			}
			if !shook(a, b) && !shook(b, a) {
				p := [2]string{a.Name, b.Name}
				sort.Strings(p[:])
				bad = append(bad, p)
			}
		}
	}
	return bad
}
