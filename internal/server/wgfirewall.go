package server

import (
	"context"
	"encoding/json"
	"log"
	"slices"
	"time"

	"github.com/viniciusdev772/br_panel/internal/node"
)

// The panel's firewall policy for the servers of the private network (docs/adr/0010): on every
// server, the WireGuard port plus the ports of that server's apps and databases on the brpanel
// interface. It is recomputed every fwEvery and sent again when it changed, when the server's
// tunnel was reopened (a reboot loses the rules) or after a failure. Nothing here ever runs while
// no other server exists: a single-server panel keeps its firewall to itself.
const (
	fwEvery = 30 * time.Second
	fwRetry = 5 * time.Minute
)

// fwRecord is the last attempt for one server.
type fwRecord struct {
	hash  string
	at    time.Time
	reply node.FWReply
	err   string
}

// firewallPolicy is what server name ("" = this one) should have open.
func (s *Server) firewallPolicy(name string) node.FWPolicy {
	var p node.FWPolicy
	set := s.settings()
	switch {
	case name == "":
		p.WGPort = set.WGPortN()
	case set.WGModeN() == "mesh":
		p.WGPort = set.WGPortN() // spokes only listen in a mesh
	}
	for _, a := range s.store.List() {
		if a.Node != name || a.Port <= 0 {
			continue
		}
		for _, r := range a.ReservedRanges() {
			for port := r[0]; port <= r[1] && port <= 65535; port++ {
				if a.IsDocker() {
					p.DockerPorts = append(p.DockerPorts, port)
				} else {
					p.Ports = append(p.Ports, port)
				}
			}
		}
	}
	for _, d := range s.store.ListDatabases() {
		if d.Node != name || d.Port <= 0 {
			continue
		}
		if d.Runtime == "docker" {
			p.DockerPorts = append(p.DockerPorts, d.Port)
		} else {
			p.Ports = append(p.Ports, d.Port)
		}
	}
	return p.Normalize()
}

// applyFirewall sends the policy to one server when it differs from the last one that worked.
// force repeats it regardless (a reconnection).
func (s *Server) applyFirewall(ctx context.Context, name string, force bool) {
	if !s.settings().WGFirewallOn() {
		return
	}
	var n node.Node
	if name == "" {
		n = s.wgSelf
	} else {
		n = s.onlineNode(name)
	}
	fw, ok := n.(node.Firewaller)
	if !ok {
		return
	}
	pol := s.firewallPolicy(name)
	b, _ := json.Marshal(pol)
	hash := string(b)
	s.netst.fwMu.Lock()
	rec := s.netst.fw[name]
	s.netst.fwMu.Unlock()
	if !force && rec.hash == hash && (rec.err == "" || time.Since(rec.at) < fwRetry) {
		return
	}
	cctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	reply, err := fw.Firewall(cctx, pol)
	rec = fwRecord{hash: hash, at: time.Now(), reply: reply}
	if err != nil {
		rec.err = err.Error()
		log.Printf("servidores: firewall de %q: %v", name, err)
	}
	if reply.Warning != "" && rec.err == "" && (name == "" || force) {
		s.store.AddEventT("", "warn", "app", name, reply.Warning)
	}
	s.netst.fwMu.Lock()
	if s.netst.fw == nil {
		s.netst.fw = map[string]fwRecord{}
	}
	s.netst.fw[name] = rec
	s.netst.fwMu.Unlock()
}

// forgetFirewall drops what is remembered about a server (it reconnected or was removed).
func (s *Server) forgetFirewall(name string) {
	s.netst.fwMu.Lock()
	delete(s.netst.fw, name)
	s.netst.fwMu.Unlock()
}

// runFirewall keeps the policy of every server current.
func (s *Server) runFirewall(ctx context.Context) {
	t := time.NewTicker(fwEvery)
	defer t.Stop()
	for {
		if s.wgSelf != nil && s.currentHub() != nil {
			nodes := s.store.ListNodes()
			if len(nodes) > 0 {
				s.applyFirewall(ctx, "", false)
				for _, n := range nodes {
					if n.WGIP != "" && n.WGPubKey != "" {
						s.applyFirewall(ctx, n.Name, false)
					}
				}
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// fwView is the firewall as the Servidores screen shows it.
type fwView struct {
	Applied bool      `json:"applied"`
	Backend string    `json:"backend,omitempty"` // nft, iptables or none
	UFW     bool      `json:"ufw,omitempty"`
	Ports   int       `json:"ports"` // how many ports are open on the private network
	At      time.Time `json:"at,omitzero"`
	Warning string    `json:"warning,omitempty"`
	Error   string    `json:"error,omitempty"`
	Off     bool      `json:"off,omitempty"` // the admin turned the panel's firewall off
}

func (s *Server) firewallView(name string) *fwView {
	if !s.settings().WGFirewallOn() {
		return &fwView{Off: true}
	}
	s.netst.fwMu.Lock()
	rec, ok := s.netst.fw[name]
	s.netst.fwMu.Unlock()
	if !ok {
		return nil
	}
	pol := s.firewallPolicy(name)
	return &fwView{Applied: rec.err == "", Backend: rec.reply.Backend, UFW: rec.reply.UFW, Ports: len(slices.Concat(pol.Ports, pol.DockerPorts)),
		At: rec.at, Warning: rec.reply.Warning, Error: rec.err}
}
