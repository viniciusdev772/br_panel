package server

import (
	"context"
	"encoding/base64"
	"testing"
)

// With two or more servers the hub forwards between its peers (an app on one reaching a database
// on another); with one it has nothing to forward.
func TestHubForwardsOnlyWithTwoPeers(t *testing.T) {
	s, _ := newTestServer(t)
	hub := &wgFake{key: 1}
	join := func(name string, k byte) {
		addTestNode(t, s, name)
		if _, err := s.store.AssignWGIP(name); err != nil {
			t.Fatal(err)
		}
		if err := s.store.SetNodeWGKey(name, base64.StdEncoding.EncodeToString([]byte(string(make([]byte, 31))+string(rune(k))))); err != nil {
			t.Fatal(err)
		}
	}
	join("srv2", 2)
	if err := s.applyHubWG(context.Background(), hub); err != nil {
		t.Fatal(err)
	}
	if c := hub.last(); c.Forward || len(c.Peers) != 1 {
		t.Errorf("com um servidor não há o que encaminhar: %+v", c)
	}
	join("srv3", 3)
	if err := s.applyHubWG(context.Background(), hub); err != nil {
		t.Fatal(err)
	}
	c := hub.last()
	if !c.Forward || len(c.Peers) != 2 {
		t.Fatalf("com dois servidores o centro encaminha entre eles: %+v", c)
	}
	if err := c.Validate(); err != nil {
		t.Errorf("a configuração precisa ser válida: %v", err)
	}
	// Each peer may still only use its own address: the centre forwards, it does not widen them.
	for _, p := range c.Peers {
		if len(p.AllowedIPs) != 1 || p.AllowedIPs[0][len(p.AllowedIPs[0])-3:] != "/32" {
			t.Errorf("AllowedIPs do peer deve ser só o endereço dele: %v", p.AllowedIPs)
		}
	}
}
