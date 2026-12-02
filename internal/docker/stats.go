package docker

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Stats is one resource sample of a container.
type Stats struct {
	Read time.Time
	// CPUNanos is the cumulative CPU time used (cpu_usage.total_usage); the sampler turns two
	// samples into a rate.
	CPUNanos uint64
	// MemUsage is the working set: usage minus the page cache that can be dropped
	// (inactive_file on cgroup v2, total_inactive_file or cache on v1). MemLimit is the cap
	// (the host's RAM when the container has no limit).
	MemUsage, MemLimit uint64
	PIDs               uint64
	NetRx, NetTx       uint64
}

// CPUMicros is CPUNanos in microseconds (the unit of the cgroup v2 usage_usec the monitor stores).
func (s Stats) CPUMicros() uint64 { return s.CPUNanos / 1000 }

type rawStats struct {
	Read     time.Time `json:"read"`
	CPUStats struct {
		CPUUsage struct {
			Total uint64 `json:"total_usage"`
		} `json:"cpu_usage"`
	} `json:"cpu_stats"`
	MemoryStats struct {
		Usage uint64            `json:"usage"`
		Limit uint64            `json:"limit"`
		Stats map[string]uint64 `json:"stats"`
	} `json:"memory_stats"`
	PidsStats struct {
		Current uint64 `json:"current"`
	} `json:"pids_stats"`
	Networks map[string]struct {
		RxBytes uint64 `json:"rx_bytes"`
		TxBytes uint64 `json:"tx_bytes"`
	} `json:"networks"`
}

// Stats returns one sample of a running container (one-shot: the daemon does not wait a second
// sample as `docker stats` does). It is the fallback for hosts where the cgroup files cannot be
// read directly (cgroup v1); the monitor calls it only for containers whose cgroup read failed.
func (c *Client) Stats(ctx context.Context, id string) (Stats, error) {
	p, err := containerPath(id, "/stats")
	if err != nil {
		return Stats{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	q := url.Values{"stream": {"false"}, "one-shot": {"true"}}
	var r rawStats
	if err := c.do(ctx, request{method: http.MethodGet, path: p, query: q}, &r); err != nil {
		return Stats{}, err
	}
	s := Stats{Read: r.Read, CPUNanos: r.CPUStats.CPUUsage.Total, MemUsage: r.MemoryStats.Usage, MemLimit: r.MemoryStats.Limit, PIDs: r.PidsStats.Current}
	for _, k := range []string{"inactive_file", "total_inactive_file", "cache"} {
		if v, ok := r.MemoryStats.Stats[k]; ok {
			if v < s.MemUsage {
				s.MemUsage -= v
			}
			break
		}
	}
	for _, n := range r.Networks {
		s.NetRx += n.RxBytes
		s.NetTx += n.TxBytes
	}
	return s, nil
}

// ---- reading the container cgroup directly ----

// Cgroup locates the cgroup files of one container.
type Cgroup struct {
	// Version is 2 (unified: Dir) or 1 (CPUDir and MemDir are separate controller trees).
	Version int
	Dir     string // v2
	CPUDir  string // v1 cpuacct
	MemDir  string // v1 memory
}

// ErrNoCgroup means the process has no readable cgroup (it exited, or procfs is not the host's).
var ErrNoCgroup = errors.New("cgroup do contêiner não encontrado")

// CgroupDir resolves the cgroup of the host process pid from <procRoot>/<pid>/cgroup, joined with
// cgRoot (/sys/fs/cgroup). Resolving through the PID is the one method that works for both
// cgroup drivers (systemd: system.slice/docker-<id>.scope, cgroupfs: docker/<id>) and both
// versions. Cache the result by container ID and call again when a read fails (the PID changes
// when the container restarts). On a v1 host the unified `0::` line may also be present, so the
// memory and cpuacct controller lines win when they exist; tests pass fake trees for both.
func CgroupDir(procRoot, cgRoot string, pid int) (Cgroup, error) {
	if pid <= 0 {
		return Cgroup{}, ErrNoCgroup
	}
	f, err := os.Open(filepath.Join(procRoot, strconv.Itoa(pid), "cgroup"))
	if err != nil {
		return Cgroup{}, fmt.Errorf("%w: %v", ErrNoCgroup, err)
	}
	defer f.Close()
	var unified, memPath, cpuPath string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		parts := strings.SplitN(sc.Text(), ":", 3)
		if len(parts) != 3 {
			continue
		}
		hier, controllers, p := parts[0], parts[1], parts[2]
		switch {
		case hier == "0" && controllers == "":
			unified = p
		case containsController(controllers, "memory"):
			memPath = p
		case containsController(controllers, "cpuacct"):
			cpuPath = p
		}
	}
	if err := sc.Err(); err != nil {
		return Cgroup{}, err
	}
	if memPath != "" && cpuPath != "" {
		cg := Cgroup{Version: 1,
			MemDir: filepath.Join(cgRoot, "memory", memPath),
			CPUDir: firstExisting(cgRoot, cpuPath, "cpu,cpuacct", "cpuacct,cpu", "cpuacct"),
		}
		return cg, nil
	}
	if unified != "" && unified != "/" {
		return Cgroup{Version: 2, Dir: filepath.Join(cgRoot, unified)}, nil
	}
	return Cgroup{}, ErrNoCgroup
}

func containsController(list, name string) bool {
	for _, c := range strings.Split(list, ",") {
		if c == name {
			return true
		}
	}
	return false
}

// firstExisting returns cgRoot/<controller>/<path> for the first controller directory that
// exists (the mount is named "cpu,cpuacct" on most distributions), else the first candidate.
func firstExisting(cgRoot, path string, controllers ...string) string {
	for _, c := range controllers {
		d := filepath.Join(cgRoot, c, path)
		if _, err := os.Stat(d); err == nil {
			return d
		}
	}
	return filepath.Join(cgRoot, controllers[0], path)
}

// Read returns the cumulative CPU time in microseconds and the memory working set in bytes.
func (g Cgroup) Read() (cpuUsec, mem uint64, err error) {
	if g.Version == 1 {
		ns, err := readUint(filepath.Join(g.CPUDir, "cpuacct.usage"))
		if err != nil {
			return 0, 0, err
		}
		mem, err := readUint(filepath.Join(g.MemDir, "memory.usage_in_bytes"))
		if err != nil {
			return 0, 0, err
		}
		return ns / 1000, minusStat(mem, filepath.Join(g.MemDir, "memory.stat"), "total_inactive_file", "inactive_file"), nil
	}
	b, err := os.ReadFile(filepath.Join(g.Dir, "cpu.stat"))
	if err != nil {
		return 0, 0, err
	}
	found := false
	for _, line := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(line, "usage_usec "); ok {
			cpuUsec, _ = strconv.ParseUint(strings.TrimSpace(v), 10, 64)
			found = true
		}
	}
	if !found {
		return 0, 0, fmt.Errorf("cpu.stat sem usage_usec em %s", g.Dir)
	}
	mem, err = readUint(filepath.Join(g.Dir, "memory.current"))
	if err != nil {
		return 0, 0, err
	}
	return cpuUsec, minusStat(mem, filepath.Join(g.Dir, "memory.stat"), "inactive_file"), nil
}

func readUint(p string) (uint64, error) {
	b, err := os.ReadFile(p)
	if err != nil {
		return 0, err
	}
	return strconv.ParseUint(strings.TrimSpace(string(b)), 10, 64)
}

// minusStat subtracts the first present key of a memory.stat file (reclaimable page cache).
func minusStat(mem uint64, file string, keys ...string) uint64 {
	b, err := os.ReadFile(file)
	if err != nil {
		return mem
	}
	for _, k := range keys {
		for _, line := range strings.Split(string(b), "\n") {
			if v, ok := strings.CutPrefix(line, k+" "); ok {
				if n, _ := strconv.ParseUint(strings.TrimSpace(v), 10, 64); n < mem {
					return mem - n
				}
				return mem
			}
		}
	}
	return mem
}
