package deploy

import (
	"context"
	"time"

	"github.com/viniciusdev772/br_panel/internal/node"
)

// remoteListening is the set of TCP ports that already listen on the server called srv, read
// through its agent, so automatic ports on another server skip what is in use there the way the
// local check does. For this server ("") or when the agent cannot answer it is nil: the choice
// then only knows the panel's own records, as before.
func (d *Deployer) remoteListening(srv string) map[int]bool {
	if srv == "" || d.Servers == nil {
		return nil
	}
	n := d.Servers(srv)
	pl, ok := n.(node.PortLister)
	if !ok || n == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	ports, err := pl.ListeningPorts(ctx)
	if err != nil {
		return nil
	}
	set := make(map[int]bool, len(ports))
	for _, p := range ports {
		set[p] = true
	}
	return set
}
