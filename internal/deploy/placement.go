package deploy

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/viniciusdev772/br_panel/internal/node"
	"github.com/viniciusdev772/br_panel/internal/sysinfo"
)

// AutoNode is the value of the form field "node" that asks the panel to choose the server.
const AutoNode = "auto"

// hostWait bounds how long picking a server waits for each one to report its memory.
const hostWait = 4 * time.Second

// Placement is the server chosen for a new app.
type Placement struct {
	Node   string // store.App.Node: "" for the panel's own server
	Name   string // node.LocalName or the server's name
	FreeMB int64
}

// Message is what the user is told after the choice.
func (p Placement) Message() string {
	where := "servidor " + p.Name
	if p.Node == "" {
		where = "este servidor"
	}
	return fmt.Sprintf("Vai rodar em %s, o que tem mais memória livre agora (%d MB).", where, p.FreeMB)
}

// PickServer chooses, among this server and the other servers that answer, the one with the most
// free memory. A server that does not answer is never chosen; a tie goes to this server. With
// remotes false (no application user configured, or a Docker app) only this server is considered.
// With needWG (the app has a domain, so nginx here must reach it over the private network) a server
// that has not joined the WireGuard network yet is never chosen: its deploy would fail.
func (d *Deployer) PickServer(ctx context.Context, remotes, needWG bool) Placement {
	type cand struct {
		node, name string
		free       int64
		ok         bool
	}
	var cands []cand
	local := d.Server.Host(d.DataDir)
	cands = append(cands, cand{"", node.LocalName, freeMem(local), true})
	if remotes && d.Servers != nil {
		var list []cand
		for _, n := range d.Store.ListNodes() {
			if needWG && (n.WGIP == "" || n.WGPubKey == "") { // the address is reserved at join, the key only once WireGuard is up
				continue
			}
			list = append(list, cand{node: n.Name, name: n.Name})
		}
		var wg sync.WaitGroup
		for i := range list {
			srv := d.Servers(list[i].node)
			if srv == nil {
				continue
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				ch := make(chan sysinfo.HostStats, 1)
				go func() { ch <- srv.Host(d.DataDir) }()
				select {
				case h := <-ch:
					if h.MemTotal > 0 { // zero means the server did not answer
						list[i].free, list[i].ok = freeMem(h), true
					}
				case <-time.After(hostWait):
				case <-ctx.Done():
				}
			}()
		}
		wg.Wait()
		cands = append(cands, list...)
	}
	best := cands[0]
	for _, c := range cands[1:] {
		if c.ok && c.free > best.free {
			best = c
		}
	}
	return Placement{Node: best.node, Name: best.name, FreeMB: best.free >> 20}
}

func freeMem(h sysinfo.HostStats) int64 { return max(h.MemTotal-h.MemUsed, 0) }
