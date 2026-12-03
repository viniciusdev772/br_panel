package deploy

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/viniciusdev772/br_panel/internal/dbengine"
	"github.com/viniciusdev772/br_panel/internal/store"
)

// dbContext is what a container app needs from the databases it references: the extra networks
// to join and how ${{db.VAR}} resolves for it.
type dbContext struct {
	// Networks lists the Docker networks of the referenced databases, in order of first reference
	// (brpanel-db-<name> for a container database, brpanel-hostdb-<db> for a systemd one). The app
	// joins only these, so it reaches only the databases it names.
	Networks []string
	Target   dbengine.Target
	DBs      []store.Database
}

// Resolve substitutes ${{db.VAR}} in value for this app's runtime.
func (c dbContext) Resolve(value string) (string, []string) {
	return dbengine.ResolveFor(value, c.DBs, c.Target)
}

// dockerDBContext prepares the database side of a container app before its environment is built:
// for every referenced systemd database it ensures the host network and forwarder (3.12 of the
// design) and records the gateway; for a container database it only names the network, which the
// docker database packages create. Unknown references are skipped here; the deploy reports them
// when it resolves the environment.
func (d *Deployer) dockerDBContext(ctx context.Context, a store.App, log io.Writer) (dbContext, error) {
	dbs := d.Store.ListDatabases()
	byName := map[string]store.Database{}
	for _, db := range dbs {
		byName[db.Name] = db
	}
	out := dbContext{DBs: dbs, Target: dbengine.TargetForNode(a.Node, d.Store.ListNodes())}
	out.Target.Docker, out.Target.Gateways = true, map[string]string{}
	for _, name := range dbengine.References(a.Env) {
		db, ok := byName[name]
		if !ok {
			continue
		}
		if db.Node != "" { // a database on another server is reached at its private address
			continue
		}
		if db.Runtime == store.RuntimeDocker {
			// The network is the database's own: make sure it exists and the database is on it.
			if d.DBs != nil {
				if err := d.DBs.EnsureDBNetwork(ctx, name); err != nil {
					return out, fmt.Errorf("banco %s não alcançável pelo contêiner: %w", name, err)
				}
			}
			out.Networks = append(out.Networks, dbengine.DBNetName(name))
			continue
		}
		if d.DBs == nil {
			return out, errors.New("o gerenciador de bancos não está disponível")
		}
		hn, err := d.DBs.EnsureHostForward(ctx, db)
		if err != nil {
			return out, fmt.Errorf("banco %s não alcançável pelo contêiner: %w", name, err)
		}
		out.Target.Gateways[name] = hn.Gateway
		out.Networks = append(out.Networks, hn.Name)
		if log != nil {
			fmt.Fprintf(log, "Banco %s: o contêiner o alcança em %s:%d (rede %s)\n", name, hn.Gateway, db.Port, hn.Name)
		}
	}
	return out, nil
}
