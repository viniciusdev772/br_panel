package node

import (
	"net"
	"net/netip"
	"sort"
	"strconv"
)

// The private network is a star by default (every spoke knows only the hub) or, when the admin
// asks for it, a mesh: every server also gets the others as peers, so traffic between two servers
// does not pass through the hub. A pair that cannot talk directly (both behind NAT, or a direct
// handshake that never happened) falls back to the hub, which forwards it (docs/adr/0010).

// MeshMember is one spoke as the planner sees it.
type MeshMember struct {
	Name   string
	IP     string // 10.77.0.N, no prefix
	PubKey string
	// Host is where the others can reach this server's WireGuard UDP port (its public IP); "" when
	// it has none they can dial (behind NAT: it can only dial out).
	Host string
}

// NetworkPlan is every server's configuration: Hub is this server's, Spokes the others' by name.
type NetworkPlan struct {
	Hub    WGConfig
	Spokes map[string]WGConfig
}

// EndpointHost returns host when it may be written as a peer endpoint: a real unicast address
// (not loopback, unspecified, link-local or multicast). Anything else is "no endpoint".
func EndpointHost(host string) string {
	a, err := netip.ParseAddr(host)
	if err != nil || a.IsLoopback() || a.IsUnspecified() || a.IsLinkLocalUnicast() || a.IsMulticast() {
		return ""
	}
	return a.String()
}

// PlanNetwork builds the configuration of every server. mesh selects the shape; port is the UDP
// port every server listens on in mesh (the hub always does). viaHub reports a pair that must
// not be direct even though one side has an endpoint (a handshake that never happened); it may be
// nil. Members without a key or an address must be left out by the caller.
func PlanNetwork(mesh bool, hubIP, hubKey string, port int, members []MeshMember, viaHub func(a, b string) bool) NetworkPlan {
	ms := append([]MeshMember(nil), members...)
	sort.Slice(ms, func(i, j int) bool { return ms[i].Name < ms[j].Name })
	plan := NetworkPlan{Spokes: map[string]WGConfig{}}

	hub := WGConfig{Address: hubIP + "/24", ListenPort: port}
	for _, m := range ms {
		hub.Peers = append(hub.Peers, WGPeer{PublicKey: m.PubKey, AllowedIPs: []string{m.IP + "/32"}})
	}

	if !mesh {
		hub.Forward = len(ms) >= 2
		plan.Hub = hub
		for _, m := range ms {
			plan.Spokes[m.Name] = WGConfig{Address: m.IP + "/24", Peers: []WGPeer{{
				PublicKey:  hubKey,
				AllowedIPs: []string{"10.77.0.0/24"},
				// The agent completes ":port" with the host it reaches the panel at.
				Endpoint:  net.JoinHostPort("", strconv.Itoa(port)),
				Keepalive: 25,
			}}}
		}
		return plan
	}

	direct := func(a, b MeshMember) bool {
		if a.Host == "" && b.Host == "" {
			return false // nobody can dial: both are behind NAT
		}
		return viaHub == nil || !viaHub(a.Name, b.Name)
	}
	forward := false
	for _, a := range ms {
		cfg := WGConfig{Address: a.IP + "/24", ListenPort: port}
		hubAllowed := []string{hubIP + "/32"}
		var direct4 []WGPeer
		for _, b := range ms {
			if a.Name == b.Name {
				continue
			}
			if !direct(a, b) {
				hubAllowed = append(hubAllowed, b.IP+"/32")
				forward = true
				continue
			}
			p := WGPeer{PublicKey: b.PubKey, AllowedIPs: []string{b.IP + "/32"}}
			if b.Host != "" {
				p.Endpoint = net.JoinHostPort(b.Host, strconv.Itoa(port))
				p.Keepalive = 25
			}
			direct4 = append(direct4, p)
		}
		cfg.Peers = append([]WGPeer{{PublicKey: hubKey, AllowedIPs: hubAllowed, Endpoint: net.JoinHostPort("", strconv.Itoa(port)), Keepalive: 25}}, direct4...)
		plan.Spokes[a.Name] = cfg
	}
	hub.Forward = forward
	plan.Hub = hub
	return plan
}
