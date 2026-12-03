package monitor

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/viniciusdev772/br_panel/internal/node"
	"github.com/viniciusdev772/br_panel/internal/store"
	"github.com/viniciusdev772/br_panel/internal/systemd"
)

// fakeRemote answers PathCgroups-style readings from a table.
type fakeRemote struct {
	node.Local
	usec, mem uint64
	down      bool
	asked     [][]string
}

func (f *fakeRemote) Cgroups(_ context.Context, units []string) ([]node.CgroupSample, error) {
	f.asked = append(f.asked, units)
	if f.down {
		return nil, errors.New("sem contato")
	}
	var out []node.CgroupSample
	for _, u := range units {
		out = append(out, node.CgroupSample{Unit: u, CPUUsec: f.usec, MemBytes: f.mem, OK: true})
	}
	return out, nil
}

func TestRemoteAppsAreSampled(t *testing.T) {
	s, err := store.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	_ = s.Create(store.App{Name: "web", Repo: "r", Branch: "main", StartCmd: "x", Node: "srv2"})
	fr := &fakeRemote{usec: 1_000_000, mem: 40 << 20}
	sm := &sampler{store: s, cgRoot: t.TempDir(), prev: map[string]cpuPrev{},
		remote: func(a store.App) node.Node { return fr }}

	t0 := time.Unix(1_800_000_000, 0)
	sm.sample(t0)
	fr.usec = 8_500_000 // 7.5 s of CPU in 15 s: 50 %
	sm.sample(t0.Add(15 * time.Second))
	pts := s.Metrics("web", t0.Add(-time.Minute), 1)
	if len(pts) != 2 || pts[1].CPU != 50 || pts[1].Mem != 40<<20 {
		t.Fatalf("%+v", pts)
	}
	if len(fr.asked) != 2 || len(fr.asked[0]) != 1 || fr.asked[0][0] != systemd.UnitName("web") {
		t.Errorf("units pedidas: %v", fr.asked)
	}

	// No contact: nothing is written (never a zero) and the baseline is dropped.
	fr.down = true
	sm.sample(t0.Add(30 * time.Second))
	if got := len(s.Metrics("web", t0.Add(-time.Minute), 1)); got != 2 {
		t.Errorf("servidor sem contato gravou ponto: %d pontos", got)
	}
}

func TestRemoteWithoutNodeFunc(t *testing.T) {
	s, err := store.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	_ = s.Create(store.App{Name: "web", Repo: "r", Branch: "main", StartCmd: "x", Node: "srv2"})
	sm := &sampler{store: s, cgRoot: t.TempDir(), prev: map[string]cpuPrev{}}
	sm.sample(time.Unix(1_800_000_000, 0))
	if len(s.Metrics("web", time.Unix(0, 0), 1)) != 0 {
		t.Error("app remota sem nó não deve gravar")
	}
}
