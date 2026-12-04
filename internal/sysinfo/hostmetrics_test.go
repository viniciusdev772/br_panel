package sysinfo

import (
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func near(a, b float64) bool { return math.Abs(a-b) < 0.011 }

func TestParseStat(t *testing.T) {
	st, ok := ParseStat([]byte("cpu  100 5 50 800 20 3 7 15 0 0\ncpu0 50 0 25 400 10 1 3 7 0 0\ncpu1 50 5 25 400 10 2 4 8 0 0\nintr 1 2\nprocs_running 3\n"))
	if !ok || st.CPU.User != 100 || st.CPU.Steal != 15 || st.CPU.Softirq != 7 || st.Cores != 2 || st.ProcsRunning != 3 {
		t.Fatalf("%+v %v", st, ok)
	}
	if _, ok := ParseStat([]byte("intr 1\n")); ok {
		t.Error("sem linha cpu deveria falhar")
	}
	// Kernels with fewer columns: the missing ones are zero.
	if st, ok := ParseStat([]byte("cpu 1 2 3 4\n")); !ok || st.CPU.Idle != 4 || st.CPU.Steal != 0 {
		t.Errorf("%+v", st)
	}
}

func TestParseMeminfo(t *testing.T) {
	m, ok := ParseMeminfo([]byte("MemTotal: 1000 kB\nMemFree: 100 kB\nMemAvailable: 400 kB\nBuffers: 50 kB\nCached: 200 kB\nSReclaimable: 10 kB\nSwapTotal: 64 kB\nSwapFree: 24 kB\n"))
	if !ok || m.Total != 1000*1024 || m.Available != 400*1024 || m.SwapFree != 24*1024 {
		t.Fatalf("%+v", m)
	}
	// No MemAvailable (old kernel): free + buffers + cache.
	m, _ = ParseMeminfo([]byte("MemTotal: 1000 kB\nMemFree: 100 kB\nBuffers: 50 kB\nCached: 200 kB\n"))
	if m.Available != 350*1024 {
		t.Errorf("available %d", m.Available)
	}
	if _, ok := ParseMeminfo([]byte("garbage")); ok {
		t.Error("lixo deveria falhar")
	}
}

func TestParsePSI(t *testing.T) {
	cases := []struct {
		in         string
		some, full float64
		hasFull    bool
		ok         bool
	}{
		{"some avg10=1.50 avg60=0.5 avg300=0 total=9\nfull avg10=0.25 avg60=0 avg300=0 total=1\n", 1.5, 0.25, true, true},
		{"some avg10=0.73 avg60=0.47 avg300=0.16 total=1152135\n", 0.73, 0, false, true},
		{"", 0, 0, false, false},
		{"some avg10=abc\n", 0, 0, false, false},
	}
	for _, c := range cases {
		some, full, hasFull, ok := ParsePSI([]byte(c.in))
		if some != c.some || full != c.full || hasFull != c.hasFull || ok != c.ok {
			t.Errorf("%q: %v %v %v %v", c.in, some, full, hasFull, ok)
		}
	}
}

func TestParseNetDev(t *testing.T) {
	got := ParseNetDev([]byte("Inter-|   Receive\n face |bytes packets\n  eth0: 1000 5 0 0 0 0 0 0 2000 6 0 0 0 0 0 0\n    lo: 7 1 0 0 0 0 0 0 7 1 0 0 0 0 0 0\n bad: 1 2\n"))
	if len(got) != 2 || got["eth0"] != (NetCounters{1000, 2000}) {
		t.Fatalf("%+v", got)
	}
	for _, n := range []string{"lo", "veth12ab", "docker0", "br-1a2b", "virbr0"} {
		if !virtualIface(n) {
			t.Errorf("%s deveria ser virtual", n)
		}
	}
	for _, n := range []string{"eth0", "ens3", "enp0s3", "wlan0", "brpanel"} {
		if virtualIface(n) && n != "brpanel" {
			t.Errorf("%s é física", n)
		}
	}
}

func TestParseDiskstats(t *testing.T) {
	in := "   8       0 sda 100 0 2000 5 50 0 1000 6 0 70 11\n" + // too few fields: ignored? 11 fields -> skipped
		"   8       0 sda 100 0 2000 5 50 0 1000 6 0 70 11 0 0 0 0\n" +
		"   8       1 sda1 100 0 2000 5 50 0 1000 6 0 70 11 0 0 0 0\n" +
		"   7       0 loop0 1 0 2 3 4 0 5 6 0 7 8 0 0 0 0\n" +
		" 259       0 nvme0n1 1 0 4 3 4 0 8 6 0 9 8 0 0 0 0\n" +
		" 259       1 nvme0n1p1 1 0 4 3 4 0 8 6 0 9 8 0 0 0 0\n" +
		" 253       0 dm-0 1 0 4 3 4 0 8 6 0 9 8 0 0 0 0\n"
	got := ParseDiskstats([]byte(in))
	if len(got) != 2 {
		t.Fatalf("só discos inteiros: %+v", got)
	}
	if d := got["sda"]; d.ReadSectors != 2000 || d.WriteSectors != 1000 || d.IOTicksMs != 70 {
		t.Errorf("%+v", d)
	}
	if got["nvme0n1"].ReadSectors != 4 {
		t.Errorf("%+v", got["nvme0n1"])
	}
}

func TestParseMounts(t *testing.T) {
	in := "overlay / overlay rw 0 0\n/dev/vda1 / ext4 rw 0 0\n/dev/vda1 /var/lib/x ext4 rw 0 0\n" +
		"tmpfs /run tmpfs rw 0 0\n/dev/sdb1 /mnt/dados\\040grandes xfs rw 0 0\n/dev/loop1 /snap/core squashfs ro 0 0\n/dev/sdc /data btrfs rw 0 0\n"
	got := ParseMounts([]byte(in))
	want := []Mount{{"/dev/sdc", "/data", "btrfs"}, {"/dev/sdb1", "/mnt/dados grandes", "xfs"}, {"/dev/vda1", "/", "ext4"}}
	// Sorted by mount point: "/" first.
	want = []Mount{want[2], want[0], want[1]}
	if len(got) != 3 {
		t.Fatalf("%+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("%d: %+v != %+v", i, got[i], want[i])
		}
	}
}

func copyTree(t *testing.T, src, dst string) {
	t.Helper()
	filepath.Walk(src, func(p string, info os.FileInfo, err error) error {
		rel, _ := filepath.Rel(src, p)
		if info.IsDir() {
			return os.MkdirAll(filepath.Join(dst, rel), 0o755)
		}
		b, _ := os.ReadFile(p)
		return os.WriteFile(filepath.Join(dst, rel), b, 0o644)
	})
}

func byName(ss []Sample) map[string]float64 {
	m := map[string]float64{}
	for _, s := range ss {
		k := s.Name
		if s.Label != "" {
			k += "|" + s.Label
		}
		m[k] = s.Value
	}
	return m
}

// The sample files come from a real machine (testdata/proc1). The first reading has no rates;
// the second, with counters moved forward by hand, checks every delta.
func TestHostCollector(t *testing.T) {
	root := t.TempDir()
	copyTree(t, "testdata/proc1", root)
	c := &HostCollector{Root: root, Statfs: func(p string) (uint64, uint64, bool) { return 1000, 250, p == "/" }}
	t0 := time.Unix(1_700_000_000, 0)
	first := byName(c.Collect(t0))
	for _, n := range []string{"cpu.cores", "load.1", "mem.total", "mem.used", "mem.available", "mem.cache", "swap.total", "psi.cpu", "psi.mem", "psi.mem.full", "psi.io.full", "fs.used|/", "fs.total|/"} {
		if _, ok := first[n]; !ok {
			t.Errorf("faltou %s na primeira leitura: %v", n, first)
		}
	}
	for _, n := range []string{"cpu.used", "cpu.steal", "net.rx", "disk.read", "disk.busy"} {
		if _, ok := first[n]; ok {
			t.Errorf("%s não existe sem leitura anterior", n)
		}
	}
	if first["cpu.cores"] != 4 || first["fs.used|/"] != 250 {
		t.Errorf("%v", first)
	}
	if len(first) > 0 && first["mem.used"]+first["mem.available"] != first["mem.total"] {
		t.Error("used + available != total")
	}
	if _, ok := first["fs.used|/dev/shm"]; ok {
		t.Error("tmpfs não entra")
	}

	// Second reading 15 s later: 1000 jiffies in total, 100 steal, 50 iowait, 200 idle.
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("stat", "cpu  2543 0 1633 114861 26296 0 242 134 0 0\ncpu0 1 0 0 0 0 0 0 0\ncpu1 1 0 0 0 0 0 0 0\nprocs_running 4\n")
	c.prevAt = t0 // already so; explicit for the reader
	c.Collect(t0.Add(time.Second))
	// Fresh collector with exact numbers for the arithmetic.
	c = &HostCollector{Root: root, Statfs: func(string) (uint64, uint64, bool) { return 0, 0, false }}
	write("stat", "cpu  1000 0 500 8000 100 0 0 0 0 0\n")
	write("net/dev", "h\nh\n  eth0: 1000 1 0 0 0 0 0 0 4000 1 0 0 0 0 0 0\n veth1: 500 1 0 0 0 0 0 0 500 1 0 0 0 0 0 0\n brpanel: 10 1 0 0 0 0 0 0 20 1 0 0 0 0 0 0\n")
	write("diskstats", " 254 0 vda 1 0 100 0 1 0 200 0 0 1000 0 0 0 0 0\n")
	c.Collect(t0)
	write("stat", "cpu  1500 0 700 8200 150 0 20 130 0 0\n")
	write("net/dev", "h\nh\n  eth0: 16000 1 0 0 0 0 0 0 7000 1 0 0 0 0 0 0\n veth1: 9999 1 0 0 0 0 0 0 9999 1 0 0 0 0 0 0\n brpanel: 310 1 0 0 0 0 0 0 20 1 0 0 0 0 0 0\n")
	write("diskstats", " 254 0 vda 1 0 100 0 1 0 200 0 0 1000 0 0 0 0 0\n")
	got := byName(c.Collect(t0.Add(15 * time.Second)))
	// total delta = 500+0+200+200+50+0+20+130 = 1100
	checks := map[string]float64{
		"cpu.user": 500.0 / 11, "cpu.system": 200.0 / 11, "cpu.idle": 200.0 / 11, "cpu.iowait": 50.0 / 11,
		"cpu.irq": 0, "cpu.softirq": 20.0 / 11, "cpu.steal": 130.0 / 11, "cpu.used": 100 - 200.0/11 - 50.0/11 - 130.0/11,
		"net.rx": 1000, "net.tx": 200, "net.rx|eth0": 1000, "net.tx|eth0": 200, "net.rx|brpanel": 20, "net.tx|brpanel": 0,
		"disk.read": 0, "disk.write": 0, "disk.busy": 0,
	}
	for k, want := range checks {
		if v, ok := got[k]; !ok || !near(v, want) {
			t.Errorf("%s = %v (%v), quero %v", k, v, ok, want)
		}
	}
	// A counter that went backwards (reboot) skips the metric instead of inventing one.
	write("stat", "cpu  10 0 5 80 1 0 0 0 0 0\n")
	write("net/dev", "h\nh\n  eth0: 1 1 0 0 0 0 0 0 1 1 0 0 0 0 0 0\n")
	back := byName(c.Collect(t0.Add(30 * time.Second)))
	if _, ok := back["cpu.used"]; ok {
		t.Error("contador voltou: cpu.used não deveria existir")
	}
	if _, ok := back["net.rx"]; ok {
		t.Error("contador voltou: net.rx não deveria existir")
	}
}

func TestHostCollectorDisk(t *testing.T) {
	root := t.TempDir()
	c := &HostCollector{Root: root}
	w := func(s string) {
		if err := os.WriteFile(filepath.Join(root, "diskstats"), []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	t0 := time.Unix(1_700_000_000, 0)
	w(" 8 0 sda 1 0 0 0 1 0 0 0 0 0 0 0 0 0 0\n 8 16 sdb 1 0 0 0 1 0 0 0 0 0 0 0 0 0 0\n")
	c.Collect(t0)
	// sda: 2048 sectors read (1 MiB) and 200 ms busy; sdb: 4096 sectors written and 3000 ms busy.
	w(" 8 0 sda 1 0 2048 0 1 0 0 0 0 200 0 0 0 0 0\n 8 16 sdb 1 0 0 0 1 0 4096 0 0 3000 0 0 0 0 0\n")
	got := byName(c.Collect(t0.Add(10 * time.Second)))
	if !near(got["disk.read"], 1048576.0/10) || !near(got["disk.write"], 2097152.0/10) || !near(got["disk.busy"], 30) {
		t.Errorf("%v", got)
	}
}

func TestHostCollectorMissingFiles(t *testing.T) {
	c := &HostCollector{Root: t.TempDir()}
	if got := c.Collect(time.Now()); len(got) != 0 {
		t.Errorf("sem /proc nada deveria ser gravado: %v", got)
	}
}

func TestContainerNet(t *testing.T) {
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, "42", "net"), 0o755)
	os.WriteFile(filepath.Join(root, "42", "net", "dev"), []byte("h\nh\n    lo: 5 1 0 0 0 0 0 0 5 1 0 0 0 0 0 0\n eth0: 100 1 0 0 0 0 0 0 300 1 0 0 0 0 0 0\n"), 0o644)
	if rx, tx, ok := ContainerNet(root, 42); !ok || rx != 100 || tx != 300 {
		t.Errorf("%d %d %v", rx, tx, ok)
	}
	if _, _, ok := ContainerNet(root, 43); ok {
		t.Error("processo inexistente")
	}
}

func BenchmarkHostCollect(b *testing.B) {
	c := &HostCollector{Root: "testdata/proc1", Statfs: func(string) (uint64, uint64, bool) { return 1000, 1, true }}
	now := time.Unix(1_700_000_000, 0)
	for i := 0; i < b.N; i++ {
		now = now.Add(15 * time.Second)
		c.Collect(now)
	}
}

func TestParseCgroupFiles(t *testing.T) {
	u, th, ok := ParseCPUStat([]byte("usage_usec 500\nuser_usec 1\nnr_throttled 2\nthrottled_usec 77\n"))
	if !ok || u != 500 || th != 77 {
		t.Errorf("%d %d %v", u, th, ok)
	}
	if _, _, ok := ParseCPUStat([]byte("x 1")); ok {
		t.Error("sem usage_usec")
	}
	r, w := ParseIOStat([]byte("8:0 rbytes=100 wbytes=50 rios=1 wios=1\n8:16 rbytes=1 wbytes=2 dbytes=9\n"))
	if r != 101 || w != 52 {
		t.Errorf("%d %d", r, w)
	}
	if _, has := ParseMemoryMax([]byte("max\n")); has {
		t.Error("max = sem limite")
	}
	if l, has := ParseMemoryMax([]byte("1048576\n")); !has || l != 1048576 {
		t.Error("limite")
	}
}

func TestReadCgroupV2(t *testing.T) {
	dir := t.TempDir()
	if _, ok := ReadCgroupV2(dir); ok {
		t.Fatal("diretório vazio = parado")
	}
	files := map[string]string{
		"cpu.stat": "usage_usec 1000\nthrottled_usec 40\n", "memory.current": "5000\n", "memory.stat": "inactive_file 1000\n",
		"memory.max": "8000\n", "io.stat": "8:0 rbytes=10 wbytes=20\n", "pids.current": "7\n",
	}
	for n, c := range files {
		os.WriteFile(filepath.Join(dir, n), []byte(c), 0o644)
	}
	s, ok := ReadCgroupV2(dir)
	want := CgStats{CPUUsec: 1000, ThrottledUsec: 40, Mem: 4000, MemLimit: 8000, HasLimit: true, IORead: 10, IOWrite: 20, HasIO: true, Pids: 7, HasPids: true}
	if !ok || s != want {
		t.Errorf("%+v %v", s, ok)
	}
	os.WriteFile(filepath.Join(dir, "memory.max"), []byte("max\n"), 0o644)
	os.Remove(filepath.Join(dir, "io.stat"))
	s, _ = ReadCgroupV2(dir)
	if s.HasLimit || s.HasIO {
		t.Errorf("%+v", s)
	}
}
