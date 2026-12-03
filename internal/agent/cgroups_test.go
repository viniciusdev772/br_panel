package agent

import (
	"context"
	"testing"

	"github.com/viniciusdev772/br_panel/internal/node"
)

// cgNode answers PathCgroups from a fixed table.
type cgNode struct{ node.Local }

func (cgNode) Cgroups(_ context.Context, units []string) ([]node.CgroupSample, error) {
	var out []node.CgroupSample
	for _, u := range units {
		out = append(out, node.CgroupSample{Unit: u, CPUUsec: 7, MemBytes: 9, OK: true})
	}
	return out, nil
}

func TestCgroupsRoute(t *testing.T) {
	r := pipeRemote(t, Handler(cgNode{}, Policy{Roots: []string{t.TempDir()}}))
	got, err := r.Cgroups(context.Background(), []string{"brpanel-web.service", "brpanelr1-web.service"})
	if err != nil || len(got) != 2 || got[1].Unit != "brpanelr1-web.service" || got[0].CPUUsec != 7 || !got[0].OK {
		t.Fatalf("%+v %v", got, err)
	}
	// Units outside BR Panel (or a hostile path) are refused by the policy.
	for _, u := range []string{"sshd.service", "../../etc", "brpanel-web.service/../x", ""} {
		if _, err := r.Cgroups(context.Background(), []string{u}); err == nil {
			t.Errorf("unit %q deveria ser recusada", u)
		}
	}
	if _, err := r.Cgroups(context.Background(), nil); err == nil {
		t.Error("lista vazia deveria ser recusada")
	}
}
