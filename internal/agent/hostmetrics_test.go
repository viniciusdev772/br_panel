package agent

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/viniciusdev772/br_panel/internal/node"
	"github.com/viniciusdev772/br_panel/internal/sysinfo"
)

type hostNode struct{ node.Local }

func (hostNode) HostMetrics(context.Context) ([]sysinfo.Sample, error) {
	return []sysinfo.Sample{{Name: "cpu.used", Value: 12.5}, {Name: "fs.used", Label: "/", Value: 7}}, nil
}

type bareNode struct{ node.Node } // a Node without HostMetrics

type floodNode struct{ node.Local }

func (floodNode) HostMetrics(context.Context) ([]sysinfo.Sample, error) {
	return make([]sysinfo.Sample, maxHostSamples+500), nil
}

func TestHostMetricsRoute(t *testing.T) {
	r := pipeRemote(t, Handler(hostNode{}, Policy{Roots: []string{t.TempDir()}}))
	got, err := r.HostMetrics(context.Background())
	if err != nil || len(got) != 2 || got[0].Name != "cpu.used" || got[1].Label != "/" {
		t.Fatalf("%+v %v", got, err)
	}
	// The answer is bounded however much the machine reports.
	r = pipeRemote(t, Handler(floodNode{}, Policy{Roots: []string{t.TempDir()}}))
	if got, err := r.HostMetrics(context.Background()); err != nil || len(got) != maxHostSamples {
		t.Errorf("%d %v", len(got), err)
	}
}

// A request cannot steer what is read: junk or hostile bodies change nothing, other methods are
// refused and a node that cannot sample refuses the call.
func TestHostMetricsRouteHostile(t *testing.T) {
	h := Handler(hostNode{}, Policy{Roots: []string{t.TempDir()}})
	for _, body := range []string{`{"path":"/etc/shadow"}`, `{"units":["../../x"]}`, `not json`, strings.Repeat("A", 4<<20)} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("POST", node.PathHostMetrics, strings.NewReader(body)))
		if rec.Code == http.StatusOK && strings.Contains(rec.Body.String(), "shadow") {
			t.Errorf("corpo hostil vazou: %s", rec.Body.String())
		}
	}
	for _, m := range []string{"GET", "PUT", "DELETE"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(m, node.PathHostMetrics, nil))
		if rec.Code == http.StatusOK {
			t.Errorf("%s deveria ser recusado", m)
		}
	}
	r := pipeRemote(t, Handler(node.Local{}, Policy{Roots: []string{t.TempDir()}}))
	// node.Local does implement it (real /proc); a node without it must be refused.
	if _, err := r.HostMetrics(context.Background()); err != nil {
		t.Errorf("Local lê o /proc real: %v", err)
	}
	r = pipeRemote(t, Handler(bareNode{}, Policy{Roots: []string{t.TempDir()}}))
	if _, err := r.HostMetrics(context.Background()); err == nil {
		t.Error("nó sem leitura de métricas deveria ser recusado")
	}
}
