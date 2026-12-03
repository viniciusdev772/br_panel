package server

import (
	"context"
	"time"
)

// wgRetryEvery is how often a connected server that is still outside the private network is tried
// again. Setting it up happens when the agent's tunnel opens; a failure there (a package that could
// not be installed yet, apt busy on a fresh server) would otherwise wait for the next reconnection.
const wgRetryEvery = 2 * time.Minute

// retryWireGuard sets up again the private network of the connected servers that have no key in it
// yet. Events are written only when the outcome changes, so a server that keeps failing the same
// way does not fill "Últimas ações".
func (s *Server) retryWireGuard(ctx context.Context) {
	t := time.NewTicker(wgRetryEvery)
	defer t.Stop()
	last := map[string]string{}
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if s.wgSelf == nil || s.currentHub() == nil {
			continue
		}
		for _, n := range s.store.ListNodes() {
			if n.WGPubKey != "" {
				delete(last, n.Name)
				continue
			}
			remote := s.onlineNode(n.Name)
			if remote == nil {
				continue
			}
			cctx, cancel := context.WithTimeout(ctx, wgSyncTimeout)
			err := s.syncWireGuard(cctx, n.Name, s.wgSelf, remote)
			if err == nil {
				s.forgetFirewall(n.Name)
				s.applyFirewall(cctx, n.Name, true)
			}
			cancel()
			switch {
			case err == nil:
				if _, failed := last[n.Name]; failed {
					s.store.AddEventT("", "info", "app", n.Name, "Rede privada (WireGuard) com o servidor pronta")
				}
				delete(last, n.Name)
			case last[n.Name] != err.Error():
				last[n.Name] = err.Error()
				s.store.AddEventT("", "warn", "app", n.Name, "Rede privada (WireGuard) com o servidor falhou de novo: "+err.Error())
			}
		}
	}
}
