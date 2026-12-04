package monitor

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/viniciusdev772/br_panel/internal/docker"
	"github.com/viniciusdev772/br_panel/internal/node"
	"github.com/viniciusdev772/br_panel/internal/store"
	"github.com/viniciusdev772/br_panel/internal/sysinfo"
)

func openStore(t *testing.T) *store.Store {
	t.Helper()
	s, err := store.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

// last returns the newest average of a series of a target (and whether it exists).
func last(s *store.Store, target, name, label string, at time.Time) (float64, bool) {
	w := s.WindowAt(at, target, name, label, time.Hour)
	if len(w) == 0 {
		return 0, false
	}
	return w[len(w)-1].Avg, true
}

func writeFile(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestSamplerRecordsAppSeries(t *testing.T) {
	s := openStore(t)
	_ = s.Create(store.App{Name: "web", Repo: "r", Branch: "main", StartCmd: "x"})
	root := t.TempDir()
	dir := filepath.Join(root, "brpanel-web.service")
	lay := func(usec, thr, rd, wr, restartsIgnored int) {
		writeFile(t, dir, "cpu.stat", "usage_usec "+strconv.Itoa(usec)+"\nthrottled_usec "+strconv.Itoa(thr)+"\n")
		writeFile(t, dir, "memory.current", "104857600\n")
		writeFile(t, dir, "memory.stat", "inactive_file 4857600\n")
		writeFile(t, dir, "memory.max", "209715200\n")
		writeFile(t, dir, "io.stat", "8:0 rbytes="+strconv.Itoa(rd)+" wbytes="+strconv.Itoa(wr)+"\n")
		writeFile(t, dir, "pids.current", "12\n")
	}
	restarts := uint64(1)
	sm := &sampler{store: s, cgRoot: root, prev: map[string]cpuPrev{},
		nrestarts: func(units []string) map[string]uint64 {
			return map[string]uint64{"brpanel-web.service": restarts}
		}}
	t0 := time.Unix(1_800_000_000, 0)
	lay(1_000_000, 0, 0, 0, 0)
	sm.sample(t0)
	if _, ok := last(s, "app:web", "cpu", "", t0); ok {
		t.Error("a primeira leitura não tem taxa: nada de zero falso")
	}
	if v, ok := last(s, "app:web", "mem.used", "", t0); !ok || v != 100_000_000 {
		t.Errorf("mem.used = %v %v", v, ok)
	}
	lay(8_500_000, 3_000_000, 15<<20, 30<<20, 0) // 15 s: 7.5 s CPU, 3 s throttled
	restarts = 3
	t1 := t0.Add(15 * time.Second)
	sm.sample(t1)
	for name, want := range map[string]float64{"cpu": 50, "cpu.throttled": 20, "mem.limit": 200 << 20, "io.read": 1 << 20,
		"io.write": 2 << 20, "pids": 12, "restarts": 3} {
		if v, ok := last(s, "app:web", name, "", t1); !ok || v != want {
			t.Errorf("%s = %v (%v), quero %v", name, v, ok, want)
		}
	}
	if _, ok := last(s, "app:web", "net.rx", "", t1); ok {
		t.Error("app systemd não tem net.rx")
	}
	evs := s.Events(10)
	found := false
	for _, e := range evs {
		found = found || strings.Contains(e.Message, "Reiniciou")
	}
	if !found {
		t.Errorf("o aumento de reinícios deveria virar evento: %+v", evs)
	}
	// The old table still gets its point (autoscaler).
	if pts := s.Metrics("web", t0.Add(-time.Minute), 1); len(pts) != 2 || pts[1].CPU != 50 {
		t.Errorf("tabela metrics: %+v", pts)
	}
	// Stopped: nothing is written, not even restarts.
	_ = os.RemoveAll(dir)
	sm.sample(t1.Add(15 * time.Second))
	if v, _ := last(s, "app:web", "restarts", "", t1.Add(15*time.Second)); v != 3 || len(s.WindowAt(t1.Add(15*time.Second), "app:web", "restarts", "", time.Hour)) != 2 {
		t.Error("parado não grava ponto")
	}
}

func TestSamplerRecordsLocalHost(t *testing.T) {
	s := openStore(t)
	proc := t.TempDir()
	set := func(user, idle, steal int) {
		writeFile(t, proc, "stat", "cpu  "+strconv.Itoa(user)+" 0 0 "+strconv.Itoa(idle)+" 0 0 0 "+strconv.Itoa(steal)+"\ncpu0 1 0 0 0 0 0 0 0\n")
	}
	writeFile(t, proc, "meminfo", "MemTotal: 1000 kB\nMemAvailable: 250 kB\n")
	set(0, 0, 0)
	sm := &sampler{store: s, cgRoot: t.TempDir(), prev: map[string]cpuPrev{},
		host: &sysinfo.HostCollector{Root: proc, Statfs: func(string) (uint64, uint64, bool) { return 0, 0, false }}}
	t0 := time.Unix(1_800_000_000, 0)
	sm.sample(t0)
	set(10, 80, 10)
	sm.sample(t0.Add(15 * time.Second))
	t1 := t0.Add(15 * time.Second)
	if v, ok := last(s, LocalHost, "cpu.steal", "", t1); !ok || v != 10 {
		t.Errorf("cpu.steal = %v %v", v, ok)
	}
	if v, ok := last(s, LocalHost, "cpu.used", "", t1); !ok || v != 10 {
		t.Errorf("cpu.used = %v %v", v, ok)
	}
	if v, _ := last(s, LocalHost, "mem.used", "", t1); v != 750*1024 {
		t.Errorf("mem.used = %v", v)
	}
}

// fakeHost is another server that answers its host metrics.
type fakeHost struct {
	node.Local
	samples []sysinfo.Sample
	down    bool
}

func (f *fakeHost) HostMetrics(context.Context) ([]sysinfo.Sample, error) {
	if f.down {
		return nil, errors.New("sem contato")
	}
	return f.samples, nil
}

func TestSamplerRecordsOtherServers(t *testing.T) {
	s := openStore(t)
	if err := s.AddNode(store.Node{Name: "srv2", CertFP: "ab"}); err != nil {
		t.Fatal(err)
	}
	fh := &fakeHost{samples: []sysinfo.Sample{
		{Name: "cpu.used", Value: 42}, {Name: "fs.used", Label: "/", Value: 7},
		{Name: "../../etc/passwd", Value: 1}, {Name: "cpu.steal", Label: strings.Repeat("x", 500), Value: 1},
	}}
	sm := &sampler{store: s, cgRoot: t.TempDir(), prev: map[string]cpuPrev{},
		servers: func(name string) node.Node {
			if name == "srv2" {
				return fh
			}
			return nil
		}}
	t0 := time.Unix(1_800_000_000, 0)
	sm.sample(t0)
	if v, ok := last(s, "host:srv2", "cpu.used", "", t0); !ok || v != 42 {
		t.Errorf("cpu.used = %v %v", v, ok)
	}
	if _, ok := last(s, "host:srv2", "fs.used", "/", t0); !ok {
		t.Error("fs.used com label")
	}
	for _, tg := range s.SeriesTargets() {
		for _, l := range s.LatestSamples(0) {
			if l.Target == tg && (strings.Contains(l.Name, "..") || len(l.Label) > 128) {
				t.Errorf("série hostil gravada: %+v", l)
			}
		}
	}
	// No contact (or no tunnel): nothing is recorded, never a zero.
	fh.down = true
	sm.sample(t0.Add(15 * time.Second))
	if n := len(s.WindowAt(t0.Add(15*time.Second), "host:srv2", "cpu.used", "", time.Hour)); n != 1 {
		t.Errorf("servidor sem contato gravou: %d pontos", n)
	}
	sm.servers = func(string) node.Node { return nil }
	sm.sample(t0.Add(30 * time.Second))
	if n := len(s.WindowAt(t0.Add(30*time.Second), "host:srv2", "cpu.used", "", time.Hour)); n != 1 {
		t.Errorf("sem túnel gravou: %d pontos", n)
	}
}

func TestContainerV2NetIOAndRestarts(t *testing.T) {
	r := newCRig(t)
	id, pid := r.start("web", "brp-web-r1-0")
	path := "/system.slice/docker-" + id + ".scope"
	cgDir := filepath.Join(r.cg, path)
	lay := func(usec int, rx, tx int, ioR int) {
		r.v2(pid, path, usec, 50<<20, 0)
		write(t, filepath.Join(cgDir, "io.stat"), "8:0 rbytes="+strconv.Itoa(ioR)+" wbytes=0\n")
		write(t, filepath.Join(cgDir, "pids.current"), "3\n")
		write(t, filepath.Join(cgDir, "memory.max"), "max\n")
		write(t, filepath.Join(cgDir, "cgroup.procs"), "777\n")
		write(t, filepath.Join(r.proc, "777", "net", "dev"), "h\nh\n lo: 9 1 0 0 0 0 0 0 9 1 0 0 0 0 0 0\n eth0: "+strconv.Itoa(rx)+" 1 0 0 0 0 0 0 "+strconv.Itoa(tx)+" 1 0 0 0 0 0 0\n")
	}
	lay(1_000_000, 1000, 2000, 0)
	t0 := time.Unix(1_800_000_000, 0)
	r.sm.sample(t0)
	lay(2_000_000, 1000+15*500, 2000+15*100, 15*4096)
	t1 := t0.Add(15 * time.Second)
	r.sm.sample(t1)
	for name, want := range map[string]float64{"net.rx": 500, "net.tx": 100, "io.read": 4096, "pids": 3} {
		if v, ok := last(r.st, "app:web", name, "", t1); !ok || v != want {
			t.Errorf("%s = %v (%v), quero %v", name, v, ok, want)
		}
	}
	if _, ok := last(r.st, "app:web", "mem.limit", "", t1); ok {
		t.Error("memory.max=max é sem limite: a série não existe")
	}
	if v, ok := last(r.st, "app:web", "restarts", "", t1); !ok || v != 0 {
		t.Errorf("restarts de contêiner = %v %v", v, ok)
	}
}

func TestContainerCountsOnlyWhenAsked(t *testing.T) {
	r := newCRig(t)
	r.start("web", "brp-web-r1-0")
	if c := r.sm.containerCounts(time.Now()); c["containers.total"] != 1 {
		t.Errorf("%v", c)
	}
	r.sm.dk = func() *docker.Client { return nil }
	if c := r.sm.containerCounts(time.Now()); c != nil {
		t.Errorf("sem daemon não há contagem: %v", c)
	}
}
