package sysinfo

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// CgStats is everything the panel reads from one cgroup v2 directory. Counters are cumulative.
type CgStats struct {
	CPUUsec       uint64
	ThrottledUsec uint64
	Mem           uint64 // memory.current minus inactive_file (the working set)
	MemLimit      uint64 // memory.max; only meaningful when HasLimit
	HasLimit      bool
	IORead        uint64 // bytes, summed over devices
	IOWrite       uint64
	HasIO         bool
	Pids          uint64
	HasPids       bool
}

// ParseCPUStat reads cpu.stat: usage_usec and throttled_usec.
func ParseCPUStat(b []byte) (usage, throttled uint64, hasUsage bool) {
	for _, line := range strings.Split(string(b), "\n") {
		k, v, ok := strings.Cut(line, " ")
		if !ok {
			continue
		}
		n, err := strconv.ParseUint(strings.TrimSpace(v), 10, 64)
		if err != nil {
			continue
		}
		switch k {
		case "usage_usec":
			usage, hasUsage = n, true
		case "throttled_usec":
			throttled = n
		}
	}
	return usage, throttled, hasUsage
}

// ParseIOStat reads io.stat ("8:0 rbytes=1 wbytes=2 ..." per device) and sums the devices.
func ParseIOStat(b []byte) (read, write uint64) {
	for _, line := range strings.Split(string(b), "\n") {
		for _, kv := range strings.Fields(line) {
			k, v, ok := strings.Cut(kv, "=")
			if !ok {
				continue
			}
			n, err := strconv.ParseUint(v, 10, 64)
			if err != nil {
				continue
			}
			switch k {
			case "rbytes":
				read += n
			case "wbytes":
				write += n
			}
		}
	}
	return read, write
}

// ParseMemoryMax reads memory.max or pids.max style files: "max" means no limit.
func ParseMemoryMax(b []byte) (limit uint64, has bool) {
	s := strings.TrimSpace(string(b))
	if s == "" || s == "max" {
		return 0, false
	}
	n, err := strconv.ParseUint(s, 10, 64)
	return n, err == nil
}

func statValue(b []byte, key string) (uint64, bool) {
	for _, line := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(line, key+" "); ok {
			n, err := strconv.ParseUint(strings.TrimSpace(v), 10, 64)
			return n, err == nil
		}
	}
	return 0, false
}

// ReadCgroupV2 reads a cgroup v2 directory; ok is false when the unit or container has no
// cgroup (stopped), which is a gap, never a zero. Files a controller does not provide only leave
// their fields unset.
func ReadCgroupV2(dir string) (CgStats, bool) {
	var s CgStats
	b, err := os.ReadFile(filepath.Join(dir, "cpu.stat"))
	if err != nil {
		return s, false
	}
	usage, thr, ok := ParseCPUStat(b)
	if !ok {
		return s, false
	}
	s.CPUUsec, s.ThrottledUsec = usage, thr
	cur, err := os.ReadFile(filepath.Join(dir, "memory.current"))
	if err != nil {
		return s, false
	}
	s.Mem, _ = strconv.ParseUint(strings.TrimSpace(string(cur)), 10, 64)
	if st, err := os.ReadFile(filepath.Join(dir, "memory.stat")); err == nil {
		if in, ok := statValue(st, "inactive_file"); ok && in < s.Mem {
			s.Mem -= in
		}
	}
	if mx, err := os.ReadFile(filepath.Join(dir, "memory.max")); err == nil {
		s.MemLimit, s.HasLimit = ParseMemoryMax(mx)
	}
	if io, err := os.ReadFile(filepath.Join(dir, "io.stat")); err == nil {
		s.IORead, s.IOWrite = ParseIOStat(io)
		s.HasIO = true
	}
	if p, err := os.ReadFile(filepath.Join(dir, "pids.current")); err == nil {
		n, err := strconv.ParseUint(strings.TrimSpace(string(p)), 10, 64)
		s.Pids, s.HasPids = n, err == nil
	}
	return s, true
}
