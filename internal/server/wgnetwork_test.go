package server

import (
	"context"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/viniciusdev772/br_panel/internal/node"
	"github.com/viniciusdev772/br_panel/internal/settings"
	"github.com/viniciusdev772/br_panel/internal/store"
)

func wgKey(b byte) string { return (&wgFake{key: b}).keyText() }

func (f *wgFake) keyText() string {
	k, _ := f.WireGuard(context.Background(), node.WGConfig{})
	return k
}

// addMeshNode registers a server with an address, a key and the public IP the panel saw.
func addMeshNode(t *testing.T, s *Server, name, ip string, key byte) {
	t.Helper()
	now := time.Now()
	if err := s.store.AddNode(store.Node{Name: name, CertFP: "fp-" + name, PublicIP: ip, Created: now, LastSeen: now}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.store.AssignWGIP(name); err != nil {
		t.Fatal(err)
	}
	if err := s.store.SetNodeWGKey(name, wgKey(key)); err != nil {
		t.Fatal(err)
	}
}

func peerKeys(c node.WGConfig) []string {
	var k []string
	for _, p := range c.Peers {
		k = append(k, p.PublicKey)
	}
	return k
}

func TestApplyNetworkMesh(t *testing.T) {
	s, _ := newTestServer(t)
	set := s.settings()
	set.WGMode = settings.WGModeMesh
	if err := s.applySettings(set); err != nil {
		t.Fatal(err)
	}
	s.wgSelf = &wgFake{key: 'h'}
	// a and b are public, c is behind NAT (the panel saw no usable address).
	addMeshNode(t, s, "a", "192.0.2.10", 'a')
	addMeshNode(t, s, "b", "192.0.2.11", 'b')
	addMeshNode(t, s, "c", "", 'c')
	fakes := map[string]*wgFake{"a": {key: 'a'}, "b": {key: 'b'}, "c": {key: 'c'}}
	remotes := func(n string) node.Node {
		if f := fakes[n]; f != nil {
			return f
		}
		return nil
	}
	if err := s.applyNetwork(context.Background(), s.wgSelf, true, remotes); err != nil {
		t.Fatal(err)
	}
	for name, f := range fakes {
		cfg := f.last()
		if err := cfg.Validate(); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if len(cfg.Peers) != 3 || cfg.ListenPort != 51820 {
			t.Errorf("%s: %+v", name, cfg)
		}
	}
	// a reaches b at its public address and c by waiting for c to dial.
	for _, p := range fakes["a"].last().Peers {
		switch p.PublicKey {
		case wgKey('b'):
			if p.Endpoint != "192.0.2.11:51820" {
				t.Errorf("a->b: %+v", p)
			}
		case wgKey('c'):
			if p.Endpoint != "" {
				t.Errorf("a->c não tem endereço para discar: %+v", p)
			}
		}
	}
	if hc := s.wgSelf.(*wgFake).last(); len(hc.Peers) != 3 || hc.Forward {
		t.Errorf("centro: %+v", hc)
	}

	// A server that went offline keeps its configuration and is skipped without failing the rest.
	before := len(fakes["b"].cfgs)
	offline := func(n string) node.Node {
		if n == "b" {
			return nil
		}
		return remotes(n)
	}
	if err := s.applyNetwork(context.Background(), s.wgSelf, true, offline); err != nil {
		t.Fatal(err)
	}
	if len(fakes["b"].cfgs) != before {
		t.Error("configurou um servidor sem túnel")
	}
	// A server leaving is no longer a peer of anyone.
	if err := s.store.DeleteNode("c"); err != nil {
		t.Fatal(err)
	}
	if err := s.applyNetwork(context.Background(), s.wgSelf, false, remotes); err != nil {
		t.Fatal(err)
	}
	if k := peerKeys(fakes["a"].last()); slices.Contains(k, wgKey('c')) || len(k) != 2 {
		t.Errorf("a ainda tem c: %v", k)
	}
}

func TestMeshFailuresFallsBackToHub(t *testing.T) {
	ms := []node.MeshMember{
		{Name: "a", PubKey: wgKey('a'), Host: "192.0.2.10"},
		{Name: "b", PubKey: wgKey('b'), Host: "192.0.2.11"},
		{Name: "c", PubKey: wgKey('c')},
	}
	up := func(keys ...string) node.WGStatus {
		st := node.WGStatus{Up: true}
		for _, k := range keys {
			st.Peers = append(st.Peers, node.WGPeerStatus{PublicKey: k, Handshake: time.Now()})
		}
		return st
	}
	never := func(a, b string) bool { return false }
	// a<->b shook hands (seen by one side is enough); a<->c and b<->c did not.
	status := map[string]node.WGStatus{"a": up(wgKey('b')), "b": {Up: true}, "c": {Up: true}}
	bad := meshFailures(ms, status, never)
	if len(bad) != 2 || bad[0] != [2]string{"a", "c"} || bad[1] != [2]string{"b", "c"} {
		t.Fatalf("pares sem handshake: %v", bad)
	}
	// An unreachable server (no status) proves nothing.
	delete(status, "c")
	if bad := meshFailures(ms, status, never); len(bad) != 0 {
		t.Errorf("servidor sem resposta marcado: %v", bad)
	}
	// Pairs already sent through the hub are not judged again.
	status["c"] = node.WGStatus{Up: true}
	if bad := meshFailures(ms, status, func(a, b string) bool { return a == "a" && b == "c" || a == "c" && b == "a" }); len(bad) != 1 {
		t.Errorf("par já pelo centro: %v", bad)
	}

	// The failing pair is planned through the hub on the next apply.
	s, _ := newTestServer(t)
	set := s.settings()
	set.WGMode = settings.WGModeMesh
	if err := s.applySettings(set); err != nil {
		t.Fatal(err)
	}
	s.wgSelf = &wgFake{key: 'h'}
	addMeshNode(t, s, "a", "192.0.2.10", 'a')
	addMeshNode(t, s, "b", "192.0.2.11", 'b')
	s.netst.setFailed([][2]string{{"b", "a"}})
	fa, fb := &wgFake{key: 'a'}, &wgFake{key: 'b'}
	remotes := func(n string) node.Node {
		if n == "a" {
			return fa
		}
		return fb
	}
	if err := s.applyNetwork(context.Background(), s.wgSelf, true, remotes); err != nil {
		t.Fatal(err)
	}
	if k := peerKeys(fa.last()); len(k) != 1 || k[0] != wgKey('h') {
		t.Errorf("a deveria ter só o centro: %v", k)
	}
	if hc := s.wgSelf.(*wgFake).last(); !hc.Forward {
		t.Error("o centro precisa encaminhar entre a e b")
	}
}

func TestFirewallPolicyPerServer(t *testing.T) {
	s, _ := newTestServer(t)
	addTestNode(t, s, "srv2")
	mk := func(a store.App) {
		t.Helper()
		if err := s.store.Create(a); err != nil {
			t.Fatal(err)
		}
	}
	mk(store.App{Name: "aqui", Repo: "r", Branch: "main", Port: 3001, Replicas: 1})
	mk(store.App{Name: "la", Repo: "r", Branch: "main", Port: 3001, Replicas: 2, Node: "srv2"})
	local, other := s.firewallPolicy(""), s.firewallPolicy("srv2")
	if local.WGPort != 51820 || !slices.Contains(local.Ports, 3001) || slices.Contains(local.Ports, 3002) {
		t.Errorf("neste servidor: %+v", local)
	}
	if other.WGPort != 0 || !slices.Contains(other.Ports, 3001) || !slices.Contains(other.Ports, 3002) {
		t.Errorf("no srv2 (estrela, sem escuta UDP): %+v", other)
	}
	if err := other.Validate(); err != nil {
		t.Error(err)
	}
	set := s.settings()
	set.WGMode = settings.WGModeMesh
	if err := s.applySettings(set); err != nil {
		t.Fatal(err)
	}
	if p := s.firewallPolicy("srv2"); p.WGPort != 51820 {
		t.Errorf("na malha o servidor escuta a UDP: %+v", p)
	}
}

func TestSettingsWGModeAndFirewall(t *testing.T) {
	s, h := newTestServer(t)
	c := setup(t, s, h, nil)
	csrf := sessionOf(t, h, c).CSRF
	form := func(v url.Values) int {
		v.Set("csrf", csrf)
		v.Set("app_user", "brapp")
		return do(h, "POST", "/settings", v, c).Code
	}
	if code := form(url.Values{"wg_mode": {"mesh"}, "wg_firewall": {"off"}}); code >= 400 {
		t.Fatalf("salvar: %d", code)
	}
	if set := s.settings(); set.WGModeN() != "mesh" || set.WGFirewallOn() {
		t.Fatalf("não gravou: %+v", set)
	}
	w := doJSON(h, "GET", "/api/v1/settings", nil, "", c)
	if !strings.Contains(w.Body.String(), `"wg_mode":"mesh"`) || !strings.Contains(w.Body.String(), `"wg_firewall":"off"`) {
		t.Errorf("a API não mostra: %s", w.Body.String())
	}
	if code := form(url.Values{"wg_mode": {"anel; reboot"}}); code < 400 {
		t.Errorf("modo inválido aceito: %d", code)
	}
	if s.settings().WGModeN() != "mesh" {
		t.Error("modo inválido gravado")
	}
	if code := form(url.Values{"wg_firewall": {"talvez"}}); code < 400 {
		t.Errorf("firewall inválido aceito: %d", code)
	}
	if code := do(h, "POST", "/settings", url.Values{"wg_mode": {"star"}}, c).Code; code < 400 {
		t.Errorf("sem CSRF: %d", code)
	}
}
