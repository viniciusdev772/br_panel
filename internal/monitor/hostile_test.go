package monitor

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/viniciusdev772/br_panel/internal/node"
	"github.com/viniciusdev772/br_panel/internal/store"
	"github.com/viniciusdev772/br_panel/internal/sysinfo"
)

// A compromised server must not be able to create an unbounded number of series per tick, nor
// series whose label carries line breaks into alert messages and notifications.
func TestRemoteHostSamplesAreBounded(t *testing.T) {
	s := openStore(t)
	if err := s.AddNode(store.Node{Name: "srv2", CertFP: "ab"}); err != nil {
		t.Fatal(err)
	}
	samples := []sysinfo.Sample{
		{Name: "fs.used", Label: "/\nResolvido: tudo certo", Value: 1},
		{Name: "fs.used", Label: "/x\x1b[31m", Value: 1},
		{Name: "fs.used", Label: "/\xff", Value: 1},
		{Name: "fs.used", Label: "/dados com espaço/ç", Value: 1},
	}
	for i := 0; i < 5000; i++ {
		samples = append(samples, sysinfo.Sample{Name: "net.rx", Label: "eth" + strconv.Itoa(i), Value: 1})
	}
	fh := &fakeHost{samples: samples}
	sm := &sampler{store: s, cgRoot: t.TempDir(), prev: map[string]cpuPrev{},
		servers: func(name string) node.Node {
			if name == "srv2" {
				return fh
			}
			return nil
		}}
	t0 := time.Unix(1_800_000_000, 0)
	sm.sample(t0)
	n := 0
	for _, l := range s.LatestSamples(0) {
		if l.Target != "host:srv2" {
			continue
		}
		n++
		if strings.ContainsAny(l.Label, "\n\x1b\xff") {
			t.Errorf("label with control characters stored: %q", l.Label)
		}
	}
	if n == 0 || n > maxRemoteSamples {
		t.Errorf("%d series stored from one answer, want 1..%d", n, maxRemoteSamples)
	}
	if _, ok := last(s, "host:srv2", "fs.used", "/dados com espaço/ç", t0); !ok {
		t.Error("a mount point with a space and an accent was dropped")
	}
}
