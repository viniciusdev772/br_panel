package monitor

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/viniciusdev772/br_panel/internal/store"
	"github.com/viniciusdev772/br_panel/internal/sysinfo"
)

// BenchmarkSampleCycle is one whole 15 s tick: the real /proc of this machine, ten systemd apps
// with all cgroup files and the writes to SQLite.
func BenchmarkSampleCycle(b *testing.B) {
	s, err := store.Open(filepath.Join(b.TempDir(), "t.db"))
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { s.Close() })
	root := b.TempDir()
	units := map[string][]string{}
	for i := 0; i < 10; i++ {
		name := "app" + strconv.Itoa(i)
		_ = s.Create(store.App{Name: name, Repo: "r", Branch: "main", StartCmd: "x"})
		dir := filepath.Join(root, "brpanel-"+name+".service")
		wr := func(n, body string) {
			if err := writeBench(dir, n, body); err != nil {
				b.Fatal(err)
			}
		}
		wr("cpu.stat", "usage_usec 1000000\nthrottled_usec 0\n")
		wr("memory.current", "104857600\n")
		wr("memory.stat", "inactive_file 4857600\n")
		wr("memory.max", "209715200\n")
		wr("io.stat", "8:0 rbytes=1 wbytes=2\n")
		wr("pids.current", "12\n")
		units[name] = []string{"brpanel-" + name + ".service"}
	}
	sm := &sampler{store: s, cgRoot: root, prev: map[string]cpuPrev{}, host: &sysinfo.HostCollector{},
		nrestarts: func([]string) map[string]uint64 { return map[string]uint64{} }}
	now := time.Unix(1_800_000_000, 0)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		now = now.Add(15 * time.Second)
		sm.sample(now)
		if i%4 == 3 {
			_ = s.CompactPoints(now)
		}
	}
}

func writeBench(dir, name, body string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644)
}
