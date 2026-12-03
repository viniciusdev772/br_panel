package node

import (
	"slices"
	"strings"
	"testing"
)

func meshMembers() []MeshMember {
	return []MeshMember{
		{Name: "a", IP: "10.77.0.2", PubKey: key(2), Host: "192.0.2.2"},
		{Name: "b", IP: "10.77.0.3", PubKey: key(3), Host: "192.0.2.3"},
		{Name: "c", IP: "10.77.0.4", PubKey: key(4)}, // behind NAT
	}
}

func peerOf(c WGConfig, k string) (WGPeer, bool) {
	for _, p := range c.Peers {
		if p.PublicKey == k {
			return p, true
		}
	}
	return WGPeer{}, false
}

func TestPlanMeshThreeServers(t *testing.T) {
	plan := PlanNetwork(true, "10.77.0.1", key(1), 51820, meshMembers(), nil)
	for name, cfg := range plan.Spokes {
		if err := cfg.Validate(); err != nil { // includes "no two peers claim the same address"
			t.Fatalf("%s: %v", name, err)
		}
		if cfg.ListenPort != 51820 {
			t.Errorf("%s não escuta na porta da malha", name)
		}
		if len(cfg.Peers) != 3 {
			t.Errorf("%s: %d pares, quero 3 (centro e os outros dois)", name, len(cfg.Peers))
		}
		hub, ok := peerOf(cfg, key(1))
		if !ok || !slices.Equal(hub.AllowedIPs, []string{"10.77.0.1/32"}) || hub.Endpoint != ":51820" || hub.Keepalive == 0 {
			t.Errorf("%s: par do centro errado: %+v", name, hub)
		}
	}
	if err := plan.Hub.Validate(); err != nil {
		t.Fatal(err)
	}
	if plan.Hub.Forward {
		t.Error("sem par pelo centro, o centro não precisa encaminhar")
	}
	// a -> b direct, with b's endpoint; a -> c direct without an endpoint (c dials a).
	b, _ := peerOf(plan.Spokes["a"], key(3))
	if b.Endpoint != "192.0.2.3:51820" || !slices.Equal(b.AllowedIPs, []string{"10.77.0.3/32"}) {
		t.Errorf("a->b: %+v", b)
	}
	c, ok := peerOf(plan.Spokes["a"], key(4))
	if !ok || c.Endpoint != "" {
		t.Errorf("a->c: %+v", c)
	}
	// c -> a with a's endpoint and keepalive, so its NAT keeps the mapping open.
	a, _ := peerOf(plan.Spokes["c"], key(2))
	if a.Endpoint != "192.0.2.2:51820" || a.Keepalive == 0 {
		t.Errorf("c->a: %+v", a)
	}
}

func TestPlanMeshFallbackThroughHub(t *testing.T) {
	ms := append(meshMembers(), MeshMember{Name: "d", IP: "10.77.0.5", PubKey: key(5)}) // second NAT
	plan := PlanNetwork(true, "10.77.0.1", key(1), 51820, ms, nil)
	if !plan.Hub.Forward {
		t.Error("c e d (ambos atrás de NAT) passam pelo centro: ele precisa encaminhar")
	}
	if _, ok := peerOf(plan.Spokes["c"], key(5)); ok {
		t.Error("c não deveria ter d como par direto")
	}
	hub, _ := peerOf(plan.Spokes["c"], key(1))
	if !slices.Contains(hub.AllowedIPs, "10.77.0.5/32") || !slices.Contains(hub.AllowedIPs, "10.77.0.1/32") {
		t.Errorf("o centro de c deveria levar o tráfego de d: %v", hub.AllowedIPs)
	}
	for n, cfg := range plan.Spokes {
		if err := cfg.Validate(); err != nil {
			t.Fatalf("%s: %v", n, err)
		}
	}
	// A pair marked as failed goes through the hub too, although a has an endpoint.
	plan = PlanNetwork(true, "10.77.0.1", key(1), 51820, meshMembers(), func(x, y string) bool { return x == "a" && y == "b" || x == "b" && y == "a" })
	if _, ok := peerOf(plan.Spokes["a"], key(3)); ok {
		t.Error("a e b caíram para o centro")
	}
	if h, _ := peerOf(plan.Spokes["b"], key(1)); !slices.Contains(h.AllowedIPs, "10.77.0.2/32") {
		t.Errorf("b deveria alcançar a pelo centro: %v", h.AllowedIPs)
	}
}

func TestPlanStarUnchanged(t *testing.T) {
	plan := PlanNetwork(false, "10.77.0.1", key(1), 51820, meshMembers(), nil)
	cfg := plan.Spokes["a"]
	if cfg.ListenPort != 0 || len(cfg.Peers) != 1 || cfg.Peers[0].AllowedIPs[0] != "10.77.0.0/24" || cfg.Peers[0].Endpoint != ":51820" {
		t.Errorf("estrela mudou: %+v", cfg)
	}
	if !plan.Hub.Forward || len(plan.Hub.Peers) != 3 {
		t.Errorf("centro da estrela: %+v", plan.Hub)
	}
	one := PlanNetwork(false, "10.77.0.1", key(1), 51820, meshMembers()[:1], nil)
	if one.Hub.Forward {
		t.Error("com um servidor o centro não encaminha")
	}
}

func TestValidateRejectsOverlap(t *testing.T) {
	c := WGConfig{Address: "10.77.0.2/24", Peers: []WGPeer{
		{PublicKey: key(1), AllowedIPs: []string{"10.77.0.0/24"}},
		{PublicKey: key(2), AllowedIPs: []string{"10.77.0.3/32"}},
	}}
	if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "repetido") {
		t.Errorf("sobreposição aceita: %v", err)
	}
}

func TestEndpointHost(t *testing.T) {
	for in, want := range map[string]string{"192.0.2.5": "192.0.2.5", "": "", "127.0.0.1": "", "0.0.0.0": "", "169.254.1.1": "", "x\nPostUp=id": "", "example.com": ""} {
		if got := EndpointHost(in); got != want {
			t.Errorf("EndpointHost(%q) = %q, quero %q", in, got, want)
		}
	}
}
