package sysinfo

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Sample is one reading of one metric (see the names in docs/monitoramento): Label tells apart
// the series of one name (a mount point, a network interface).
type Sample struct {
	Name  string  `json:"n"`
	Label string  `json:"l,omitempty"`
	Value float64 `json:"v"`
}

// WGInterface is the WireGuard interface of the panel's private network; its traffic is reported
// under the label "brpanel" and is not counted in the physical total.
const WGInterface = "brpanel"

// ---- pure parsers (one per /proc file) ----

// CPUTimes are the cumulative jiffies of the "cpu" line of /proc/stat.
type CPUTimes struct {
	User, Nice, System, Idle, Iowait, Irq, Softirq, Steal uint64
}

// Total is every state a CPU can be in (guest time is already inside user).
func (c CPUTimes) Total() uint64 {
	return c.User + c.Nice + c.System + c.Idle + c.Iowait + c.Irq + c.Softirq + c.Steal
}

// Stat is what the panel reads from /proc/stat.
type Stat struct {
	CPU          CPUTimes
	Cores        int
	ProcsRunning int
}

// ParseStat reads /proc/stat; ok is false when there is no aggregate "cpu" line.
func ParseStat(b []byte) (Stat, bool) {
	var st Stat
	found := false
	for _, line := range strings.Split(string(b), "\n") {
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		switch {
		case f[0] == "cpu":
			v := make([]uint64, 8)
			for i := 0; i < 8 && i+1 < len(f); i++ { // old kernels have fewer columns
				v[i], _ = strconv.ParseUint(f[i+1], 10, 64)
			}
			st.CPU = CPUTimes{User: v[0], Nice: v[1], System: v[2], Idle: v[3], Iowait: v[4], Irq: v[5], Softirq: v[6], Steal: v[7]}
			found = true
		case strings.HasPrefix(f[0], "cpu") && len(f[0]) > 3 && f[0][3] >= '0' && f[0][3] <= '9':
			st.Cores++
		case f[0] == "procs_running":
			st.ProcsRunning, _ = strconv.Atoi(f[1])
		}
	}
	return st, found
}

// ParseLoadavg reads /proc/loadavg.
func ParseLoadavg(b []byte) (l1, l5, l15 float64, ok bool) {
	f := strings.Fields(string(b))
	if len(f) < 3 {
		return 0, 0, 0, false
	}
	var err1, err5, err15 error
	l1, err1 = strconv.ParseFloat(f[0], 64)
	l5, err5 = strconv.ParseFloat(f[1], 64)
	l15, err15 = strconv.ParseFloat(f[2], 64)
	return l1, l5, l15, err1 == nil && err5 == nil && err15 == nil
}

// Meminfo holds the /proc/meminfo fields the panel uses, in bytes.
type Meminfo struct {
	Total, Available, Free, Buffers, Cached, SReclaimable, SwapTotal, SwapFree uint64
}

// ParseMeminfo reads /proc/meminfo; ok is false without MemTotal. Kernels older than 3.14 have no
// MemAvailable: free + buffers + cache stands in for it.
func ParseMeminfo(b []byte) (Meminfo, bool) {
	var m Meminfo
	haveAvail := false
	for _, line := range strings.Split(string(b), "\n") {
		key, rest, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		f := strings.Fields(rest)
		if len(f) == 0 {
			continue
		}
		kb, err := strconv.ParseUint(f[0], 10, 64)
		if err != nil {
			continue
		}
		v := kb * 1024
		switch key {
		case "MemTotal":
			m.Total = v
		case "MemAvailable":
			m.Available, haveAvail = v, true
		case "MemFree":
			m.Free = v
		case "Buffers":
			m.Buffers = v
		case "Cached":
			m.Cached = v
		case "SReclaimable":
			m.SReclaimable = v
		case "SwapTotal":
			m.SwapTotal = v
		case "SwapFree":
			m.SwapFree = v
		}
	}
	if !haveAvail {
		m.Available = m.Free + m.Buffers + m.Cached
	}
	if m.Available > m.Total {
		m.Available = m.Total
	}
	return m, m.Total > 0
}

// ParsePSI reads a /proc/pressure/<x> file: the avg10 of the "some" and "full" lines (percent).
// hasFull is false for files without a "full" line (cpu on older kernels).
func ParsePSI(b []byte) (some, full float64, hasFull, ok bool) {
	for _, line := range strings.Split(string(b), "\n") {
		f := strings.Fields(line)
		if len(f) < 2 || (f[0] != "some" && f[0] != "full") {
			continue
		}
		for _, kv := range f[1:] {
			if v, isAvg := strings.CutPrefix(kv, "avg10="); isAvg {
				x, err := strconv.ParseFloat(v, 64)
				if err != nil {
					continue
				}
				if f[0] == "some" {
					some, ok = x, true
				} else {
					full, hasFull = x, true
				}
			}
		}
	}
	return some, full, hasFull, ok
}

// NetCounters are the cumulative bytes of one interface.
type NetCounters struct{ Rx, Tx uint64 }

// ParseNetDev reads /proc/net/dev (also /proc/<pid>/net/dev) into counters by interface name.
func ParseNetDev(b []byte) map[string]NetCounters {
	out := map[string]NetCounters{}
	for _, line := range strings.Split(string(b), "\n") {
		name, rest, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		f := strings.Fields(rest)
		if len(f) < 9 {
			continue
		}
		rx, err1 := strconv.ParseUint(f[0], 10, 64)
		tx, err2 := strconv.ParseUint(f[8], 10, 64)
		if err1 != nil || err2 != nil {
			continue
		}
		out[strings.TrimSpace(name)] = NetCounters{rx, tx}
	}
	return out
}

// virtualIface is an interface that is not a physical NIC: loopback, containers, bridges.
func virtualIface(name string) bool {
	if name == "lo" {
		return true
	}
	for _, p := range []string{"veth", "docker", "br-", "virbr", "ifb", "cni", "flannel", "tun", "tap"} {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}

// DiskCounters are the cumulative counters of one block device.
type DiskCounters struct {
	ReadSectors, WriteSectors uint64
	IOTicksMs                 uint64 // time the device had I/O in flight
}

// wholeDisk matches the names of whole disks; partitions, loop, ram, zram, device-mapper and md
// devices are left out (their traffic is already counted on the disk below them).
var wholeDisk = regexp.MustCompile(`^(sd[a-z]+|vd[a-z]+|xvd[a-z]+|hd[a-z]+|nvme[0-9]+n[0-9]+|mmcblk[0-9]+)$`)

// ParseDiskstats reads /proc/diskstats into the counters of whole disks, by device name.
func ParseDiskstats(b []byte) map[string]DiskCounters {
	out := map[string]DiskCounters{}
	for _, line := range strings.Split(string(b), "\n") {
		f := strings.Fields(line)
		if len(f) < 13 || !wholeDisk.MatchString(f[2]) {
			continue
		}
		rd, e1 := strconv.ParseUint(f[5], 10, 64)
		wr, e2 := strconv.ParseUint(f[9], 10, 64)
		ticks, e3 := strconv.ParseUint(f[12], 10, 64)
		if e1 != nil || e2 != nil || e3 != nil {
			continue
		}
		out[f[2]] = DiskCounters{ReadSectors: rd, WriteSectors: wr, IOTicksMs: ticks}
	}
	return out
}

// Mount is one line of /proc/mounts.
type Mount struct{ Dev, Point, Type string }

// realFS are the file systems that live on a disk; tmpfs, overlay, squashfs, proc and the like
// are not disk usage.
var realFS = map[string]bool{"ext2": true, "ext3": true, "ext4": true, "xfs": true, "btrfs": true,
	"zfs": true, "f2fs": true, "jfs": true, "reiserfs": true, "vfat": true, "exfat": true}

// ParseMounts reads /proc/mounts and returns the real file systems, one mount per device (bind
// mounts and btrfs subvolumes repeat a device: the first one, usually the shortest path, wins),
// sorted by mount point. Octal escapes (\040 for a space) are decoded.
func ParseMounts(b []byte) []Mount {
	seen := map[string]bool{}
	var out []Mount
	for _, line := range strings.Split(string(b), "\n") {
		f := strings.Fields(line)
		if len(f) < 3 || !realFS[f[2]] {
			continue
		}
		dev, point := f[0], unescapeMount(f[1])
		if seen[dev] || !strings.HasPrefix(point, "/") {
			continue
		}
		seen[dev] = true
		out = append(out, Mount{Dev: dev, Point: point, Type: f[2]})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Point < out[j].Point })
	return out
}

func unescapeMount(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var sb strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+4 <= len(s) {
			if n, err := strconv.ParseUint(s[i+1:i+4], 8, 8); err == nil {
				sb.WriteByte(byte(n))
				i += 3
				continue
			}
		}
		sb.WriteByte(s[i])
	}
	return sb.String()
}

// ---- the collector ----

// HostCollector turns the /proc files into the host:* metrics. It keeps the previous counters, so
// rates (CPU shares, bytes/s) appear from the second Collect on; a counter that went backwards
// (reboot, wrap) skips that metric for one reading instead of inventing a value.
type HostCollector struct {
	// Root is the procfs ("" = ProcRoot at the time of the call); Statfs measures a mount point
	// (nil = the real statfs). Both are hooks for tests.
	Root   string
	Statfs func(path string) (total, used uint64, ok bool)

	mu       sync.Mutex
	prevAt   time.Time
	prevStat Stat
	hasStat  bool
	prevNet  map[string]NetCounters
	prevDisk map[string]DiskCounters
}

func (c *HostCollector) root() string {
	if c.Root == "" {
		return ProcRoot
	}
	return c.Root
}

func (c *HostCollector) read(name string) []byte {
	b, err := os.ReadFile(filepath.Join(c.root(), name))
	if err != nil {
		return nil
	}
	return b
}

// Collect reads everything once. A file that cannot be read leaves its metrics out.
func (c *HostCollector) Collect(now time.Time) []Sample {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []Sample
	add := func(name, label string, v float64) { out = append(out, Sample{name, label, v}) }
	dt := now.Sub(c.prevAt).Seconds()
	rates := !c.prevAt.IsZero() && dt > 0.5

	if st, ok := ParseStat(c.read("stat")); ok {
		if st.Cores > 0 {
			add("cpu.cores", "", float64(st.Cores))
		}
		add("procs", "", float64(st.ProcsRunning))
		if c.hasStat && rates {
			p, n := c.prevStat.CPU, st.CPU
			total := float64(n.Total()) - float64(p.Total())
			if total > 0 && n.Total() >= p.Total() && n.Idle >= p.Idle && n.User >= p.User && n.System >= p.System &&
				n.Iowait >= p.Iowait && n.Steal >= p.Steal && n.Nice >= p.Nice && n.Irq >= p.Irq && n.Softirq >= p.Softirq {
				pct := func(a, b uint64) float64 { return round2(float64(a-b) / total * 100) }
				idle, io, steal := pct(n.Idle, p.Idle), pct(n.Iowait, p.Iowait), pct(n.Steal, p.Steal)
				add("cpu.user", "", pct(n.User, p.User))
				add("cpu.system", "", pct(n.System, p.System))
				add("cpu.nice", "", pct(n.Nice, p.Nice))
				add("cpu.iowait", "", io)
				add("cpu.irq", "", pct(n.Irq, p.Irq))
				add("cpu.softirq", "", pct(n.Softirq, p.Softirq))
				add("cpu.steal", "", steal)
				add("cpu.idle", "", idle)
				add("cpu.used", "", max(0, round2(100-idle-io-steal)))
			}
		}
		c.prevStat, c.hasStat = st, true
	}
	if l1, l5, l15, ok := ParseLoadavg(c.read("loadavg")); ok {
		add("load.1", "", l1)
		add("load.5", "", l5)
		add("load.15", "", l15)
	}
	if up := uptimeAt(c.root()); up > 0 {
		add("uptime", "", up)
	}
	if m, ok := ParseMeminfo(c.read("meminfo")); ok {
		add("mem.total", "", float64(m.Total))
		add("mem.available", "", float64(m.Available))
		add("mem.used", "", float64(m.Total-m.Available))
		add("mem.cache", "", float64(m.Buffers+m.Cached+m.SReclaimable))
		add("swap.total", "", float64(m.SwapTotal))
		add("swap.used", "", float64(m.SwapTotal-min(m.SwapFree, m.SwapTotal)))
	}
	for _, p := range []struct{ file, some, full string }{
		{"pressure/cpu", "psi.cpu", ""}, {"pressure/memory", "psi.mem", "psi.mem.full"}, {"pressure/io", "psi.io", "psi.io.full"}} {
		b := c.read(p.file)
		if b == nil {
			continue // kernel without PSI: the series is absent
		}
		if some, full, hasFull, ok := ParsePSI(b); ok {
			add(p.some, "", some)
			if p.full != "" && hasFull {
				add(p.full, "", full)
			}
		}
	}

	// Network: physical interfaces summed, the private WireGuard network on its own label.
	if cur := ParseNetDev(c.read("net/dev")); len(cur) > 0 {
		if rates && c.prevNet != nil {
			var rx, tx, wrx, wtx float64
			hasPhys, hasWG := false, false
			for name, n := range cur {
				p, had := c.prevNet[name]
				if !had || n.Rx < p.Rx || n.Tx < p.Tx {
					continue
				}
				switch {
				case name == WGInterface:
					wrx, wtx, hasWG = float64(n.Rx-p.Rx)/dt, float64(n.Tx-p.Tx)/dt, true
				case !virtualIface(name):
					r, x := float64(n.Rx-p.Rx)/dt, float64(n.Tx-p.Tx)/dt
					rx, tx, hasPhys = rx+r, tx+x, true
					add("net.rx", name, round2(r)) // one series per interface, besides the total
					add("net.tx", name, round2(x))
				}
			}
			if hasPhys {
				add("net.rx", "", round2(rx))
				add("net.tx", "", round2(tx))
			}
			if hasWG {
				add("net.rx", WGInterface, round2(wrx))
				add("net.tx", WGInterface, round2(wtx))
			}
		}
		c.prevNet = cur
	}

	// Disk: bytes/s of every whole disk, and how busy the busiest one was.
	if cur := ParseDiskstats(c.read("diskstats")); len(cur) > 0 {
		if rates && c.prevDisk != nil {
			var rd, wr, busy float64
			has := false
			for name, d := range cur {
				p, had := c.prevDisk[name]
				if !had || d.ReadSectors < p.ReadSectors || d.WriteSectors < p.WriteSectors || d.IOTicksMs < p.IOTicksMs {
					continue
				}
				has = true
				rd += float64(d.ReadSectors-p.ReadSectors) * 512 / dt
				wr += float64(d.WriteSectors-p.WriteSectors) * 512 / dt
				b := min(float64(d.IOTicksMs-p.IOTicksMs)/(dt*1000)*100, 100)
				busy = max(busy, b)
				// one series per device, besides the totals
				add("disk.read", name, round2(float64(d.ReadSectors-p.ReadSectors)*512/dt))
				add("disk.write", name, round2(float64(d.WriteSectors-p.WriteSectors)*512/dt))
				add("disk.busy", name, round2(b))
			}
			if has {
				add("disk.read", "", round2(rd))
				add("disk.write", "", round2(wr))
				add("disk.busy", "", round2(min(busy, 100)))
			}
		}
		c.prevDisk = cur
	}

	statfs := c.Statfs
	if statfs == nil {
		statfs = statfsOf
	}
	for _, m := range ParseMounts(c.read("mounts")) {
		if total, used, ok := statfs(m.Point); ok && total > 0 {
			add("fs.used", m.Point, float64(used))
			add("fs.total", m.Point, float64(total))
		}
	}
	c.prevAt = now
	return out
}

// ContainerNet sums the traffic of the interfaces a process sees (its network namespace,
// <procRoot>/<pid>/net/dev), without loopback: the traffic of a container. ok is false when the
// process is gone.
func ContainerNet(procRoot string, pid int) (rx, tx uint64, ok bool) {
	b, err := os.ReadFile(filepath.Join(procRoot, strconv.Itoa(pid), "net", "dev"))
	if err != nil || len(bytes.TrimSpace(b)) == 0 {
		return 0, 0, false
	}
	for name, n := range ParseNetDev(b) {
		if name == "lo" {
			continue
		}
		rx, tx = rx+n.Rx, tx+n.Tx
	}
	return rx, tx, true
}

func round2(f float64) float64 { return float64(int64(f*100+0.5)) / 100 }
