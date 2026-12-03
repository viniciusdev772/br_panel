package server

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"strconv"
	"time"

	"github.com/viniciusdev772/br_panel/internal/cluster"
	"github.com/viniciusdev772/br_panel/internal/node"
	"github.com/viniciusdev772/br_panel/internal/store"
)

// (With wg_mode = mesh the servers also get each other as peers: see wgnetwork.go.)
// The private network between the servers (docs/adr/0010) is a star: this server is the hub at
// 10.77.0.1 and listens on the wg_port UDP port; every other server is a spoke at 10.77.0.N that
// knows only the hub, dials it and keeps the tunnel open with a keepalive (it may be behind NAT,
// like its agent). Nginx here reaches the apps of a spoke at 10.77.0.N:port. A spoke routes the
// whole 10.77.0.0/24 through the hub, so traffic between spokes (an app reaching a database on another
// server) goes up to the hub and down again; the hub forwards it between the peers of its interface only.

// wgSyncTimeout bounds one setup: installing wireguard-tools on a fresh server takes a while.
const wgSyncTimeout = 10 * time.Minute

// currentHub is the agents' hub, or nil before the first invitation. startHub sets it from a request
// while overview loops and other requests read it, so it is always read under hubMu.
func (s *Server) currentHub() *cluster.Hub {
	s.hubMu.Lock()
	defer s.hubMu.Unlock()
	return s.hub
}

// serverNode is the other server called name, for the deployer: nil while no agent was ever
// invited (no hub), which deploy reports as "sem contato".
func (s *Server) serverNode(name string) node.Node {
	h := s.currentHub()
	if h == nil {
		return nil
	}
	return h.Node(name)
}

// onAgentConnect is the hub's OnConnect: every time a server's tunnel opens, its place in the
// private network is (re)applied. It is idempotent, so a reconnection costs two quick calls.
func (s *Server) onAgentConnect(name string) {
	if s.wgSelf == nil {
		return
	}
	remote := s.serverNode(name)
	if remote == nil {
		return
	}
	ctx, cancel := context.WithTimeout(s.hubCtx(), wgSyncTimeout)
	defer cancel()
	if err := s.syncWireGuard(ctx, name, s.wgSelf, remote); err != nil {
		log.Printf("servidores: rede privada com %s: %v", name, err)
		s.store.AddEventT("", "warn", "app", name, "Rede privada (WireGuard) com o servidor falhou: "+err.Error())
		return
	}
	s.forgetFirewall(name) // it may have rebooted: its rules are gone
	s.applyFirewall(ctx, name, true)
}

// syncWireGuard gives the server called name its address, configures it as a spoke of self and
// then adds it to self's list of peers.
func (s *Server) syncWireGuard(ctx context.Context, name string, self, remote node.Node) error {
	s.wgMu.Lock()
	defer s.wgMu.Unlock()
	ip, err := s.store.AssignWGIP(name)
	if err != nil {
		return err
	}
	hubKey, err := self.WireGuard(ctx, node.WGConfig{})
	if err != nil {
		return fmt.Errorf("neste servidor: %w", err)
	}
	port := s.settings().WGPortN()
	pub, err := remote.WireGuard(ctx, node.WGConfig{
		Address: ip + "/24",
		Peers: []node.WGPeer{{
			PublicKey:  hubKey,
			AllowedIPs: []string{store.WGNet},
			// The agent completes ":port" with the host it reaches the panel at.
			Endpoint:  net.JoinHostPort("", strconv.Itoa(port)),
			Keepalive: 25,
		}},
	})
	if err != nil {
		return fmt.Errorf("no servidor %s: %w", name, err)
	}
	if !node.WGKeyOK(pub) {
		return errors.New("o servidor devolveu uma chave WireGuard inválida")
	}
	if err := s.store.SetNodeWGKey(name, pub); err != nil {
		return err
	}
	online := func(n string) node.Node {
		if n == name {
			return remote
		}
		return s.onlineNode(n)
	}
	if err := s.applyNetwork(ctx, self, false, online); err != nil {
		return fmt.Errorf("neste servidor: %w", err)
	}
	s.store.AddEvent("app", name, "Servidor na rede privada como "+ip)
	return nil
}

// applyHubWG writes this server's side of the network: every server with an address and a key is
// a peer that may only use its own address.
func (s *Server) applyHubWG(ctx context.Context, self node.Node) error {
	var peers []node.WGPeer
	for _, n := range s.store.ListNodes() {
		if n.WGIP == "" || !node.WGKeyOK(n.WGPubKey) {
			continue
		}
		peers = append(peers, node.WGPeer{PublicKey: n.WGPubKey, AllowedIPs: []string{n.WGIP + "/32"}})
	}
	// With two or more servers the hub also passes traffic between them (an app on one reaching a
	// database on another), only between peers of this interface (docs/adr/0010).
	_, err := self.WireGuard(ctx, node.WGConfig{Address: store.WGHub + "/24", ListenPort: s.settings().WGPortN(), Peers: peers, Forward: len(peers) >= 2})
	return err
}

// forgetWireGuard drops a removed server from this server's peers (when it ever had a key: a
// panel that never set up the network keeps it that way).
func (s *Server) forgetWireGuard(removed store.Node) {
	if s.wgSelf == nil || removed.WGPubKey == "" {
		return
	}
	go func() {
		s.wgMu.Lock()
		defer s.wgMu.Unlock()
		ctx, cancel := context.WithTimeout(s.hubCtx(), wgSyncTimeout)
		defer cancel()
		s.netst.reset()
		if err := s.applyNetwork(ctx, s.wgSelf, false, s.onlineNode); err != nil {
			log.Printf("servidores: rede privada depois de remover %s: %v", removed.Name, err)
		}
	}()
}
