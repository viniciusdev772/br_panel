package deploy

import (
	"fmt"

	"github.com/viniciusdev772/br_panel/internal/dbengine"
	"github.com/viniciusdev772/br_panel/internal/store"
)

// exposeRefs opens, for an app on another server, every database of the panel's own server that its
// variables mention: those listen on loopback, so the panel's address of the private network
// (10.77.0.1) gets a forwarder to the same port before ${{banco.VAR}} is resolved to it (see
// dbengine.ExposeOnHub). Databases on other servers already listen on the private network.
func (d *Deployer) exposeRefs(a store.App) error {
	if !a.Remote() || d.DBs == nil {
		return nil
	}
	for _, name := range dbengine.References(a.Env) {
		db, ok := d.Store.GetDatabase(name)
		if !ok || db.Node != "" {
			continue
		}
		if err := d.DBs.ExposeOnHub(name); err != nil {
			return fmt.Errorf("o banco %s (deste servidor) não alcança o servidor %s: %w", name, a.Node, err)
		}
	}
	return nil
}
