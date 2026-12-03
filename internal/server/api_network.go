package server

import (
	"context"
	"slices"
	"time"

	"github.com/viniciusdev772/br_panel/internal/node"
	"github.com/viniciusdev772/br_panel/internal/settings"
)

// Health of the private network for GET /api/v1/servers: the heartbeat's round trip, the state of
// the WireGuard tunnels and the firewall result of each server. Read-only, no key in any field.

// wgStaleAfter is how old a handshake may be before the tunnel is called "stale": WireGuard
// renews one about every two minutes while the keepalive flows.
const wgStaleAfter = 5 * time.Minute

type wgPeerView struct {
	Name      string    `json:"name"` // "local" for this server
	Via       string    `json:"via"`  // direct, or hub when the traffic passes through this server
	Handshake time.Time `json:"handshake,omitzero"`
	State     string    `json:"state"` // ok, stale, never
}

type wgView struct {
	Mode string `json:"mode"` // star or mesh
	// State is the tunnel to this server (the hub's view): ok, stale, never or down (interface off).
	State     string       `json:"state"`
	Handshake time.Time    `json:"handshake,omitzero"`
	Peers     []wgPeerView `json:"peers,omitempty"` // mesh only: the other servers as this one sees them
}

func hsState(t time.Time, now time.Time) string {
	switch {
	case t.IsZero():
		return "never"
	case now.Sub(t) > wgStaleAfter:
		return "stale"
	}
	return "ok"
}

func statusByKey(st node.WGStatus) map[string]time.Time {
	m := map[string]time.Time{}
	for _, p := range st.Peers {
		m[p.PublicKey] = p.Handshake
	}
	return m
}

// wgViews computes the WireGuard view of every online server, keyed by name. hubStatus is read
// once; in a mesh each server is asked for its own peers (3 seconds at most each).
func (s *Server) wgViews(online []string) map[string]*wgView {
	out := map[string]*wgView{}
	if s.wgSelf == nil || len(online) == 0 {
		return out
	}
	mode := s.settings().WGModeN()
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	var hub node.WGStatus
	if st, ok := s.wgSelf.(node.WGStatuser); ok {
		hub, _ = st.WGStatus(ctx)
	}
	hubHS := statusByKey(hub)
	now := time.Now()
	members := s.meshMembers()
	for _, m := range members {
		if !slices.Contains(online, m.Name) {
			continue
		}
		v := &wgView{Mode: mode, State: "down"}
		if hub.Up {
			v.Handshake = hubHS[m.PubKey]
			v.State = hsState(v.Handshake, now)
		}
		if mode == settings.WGModeMesh {
			if st, ok := s.onlineNode(m.Name).(node.WGStatuser); ok {
				cctx, c2 := context.WithTimeout(ctx, 3*time.Second)
				own, err := st.WGStatus(cctx)
				c2()
				if err == nil {
					hs := statusByKey(own)
					for _, o := range members {
						if o.Name == m.Name {
							continue
						}
						via := "direct"
						if (m.Host == "" && o.Host == "") || s.netst.viaHub(m.Name, o.Name) {
							via = "hub"
						}
						pv := wgPeerView{Name: o.Name, Via: via}
						if via == "direct" {
							pv.Handshake = hs[o.PubKey]
						}
						pv.State = hsState(pv.Handshake, now)
						if via == "hub" {
							pv.State = "ok" // passes through the hub: its health is the tunnel to the hub
						}
						v.Peers = append(v.Peers, pv)
					}
				}
			}
		}
		out[m.Name] = v
	}
	return out
}

// latencyMS is the last heartbeat's round trip in milliseconds (at least 1 once there is one).
func (s *Server) latencyMS(name string) int {
	h := s.currentHub()
	if h == nil {
		return 0
	}
	d := h.RTT(name)
	if d <= 0 {
		return 0
	}
	return max(int(d/time.Millisecond), 1)
}
