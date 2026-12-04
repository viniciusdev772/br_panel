package server

import (
	"context"
	"sort"
	"time"

	"github.com/viniciusdev772/br_panel/internal/alerts"
	"github.com/viniciusdev772/br_panel/internal/monitor"
	"github.com/viniciusdev772/br_panel/internal/node"
)

// mountWindow is how far back a filesystem sample may be and still make its mount point count.
const mountWindow = 10 * time.Minute

// alertSource gives the alert evaluator the series the monitor stored and the list of servers,
// apps and databases to judge. The derived percentages are computed by the evaluator itself.
type alertSource struct{ s *Server }

// Window returns the raw points of one series of the last d (the store picks the finest tier
// that covers it, so 24 h of disk usage for the forecast comes at 15 s resolution).
func (a alertSource) Window(_ context.Context, target, name, label string, d time.Duration) ([]alerts.Point, error) {
	pts := a.s.store.Window(target, name, label, d)
	out := make([]alerts.Point, len(pts))
	for i, p := range pts {
		out[i] = alerts.Point{TS: p.TS, Avg: p.Avg, Max: p.Max}
	}
	return out, nil
}

// Targets lists this server and the others (with contact state), the apps and the databases.
func (a alertSource) Targets(context.Context) ([]alerts.Target, error) {
	mounts := map[string][]string{}
	for _, l := range a.s.store.LatestSamples(time.Now().Add(-mountWindow).Unix()) {
		if l.Name == "fs.used" && l.Label != "" {
			mounts[l.Target] = append(mounts[l.Target], l.Label)
		}
	}
	for _, m := range mounts {
		sort.Strings(m)
	}
	hub := a.s.currentHub()
	out := []alerts.Target{{ID: monitor.LocalHost, Kind: "host", Name: node.LocalName, Server: "local", Online: true, Mounts: mounts[monitor.LocalHost]}}
	for _, n := range a.s.store.ListNodes() {
		id := "host:" + n.Name
		out = append(out, alerts.Target{ID: id, Kind: "host", Name: n.Name, Server: n.Name,
			Online: hub != nil && hub.Online(n.Name), LastSeen: n.LastSeen, Mounts: mounts[id]})
	}
	where := func(nodeName string) string {
		if nodeName == "" {
			return "local"
		}
		return nodeName
	}
	for _, ap := range a.s.store.List() {
		out = append(out, alerts.Target{ID: "app:" + ap.Name, Kind: "app", Name: ap.Name, Server: where(ap.Node), Online: true})
	}
	for _, d := range a.s.store.ListDatabases() {
		out = append(out, alerts.Target{ID: "db:" + d.Name, Kind: "db", Name: d.Name, Server: where(d.Node), Online: true})
	}
	return out, nil
}
