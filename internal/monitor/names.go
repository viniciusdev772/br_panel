package monitor

import "strings"

// Units of the metrics (the API and the charts use these exact strings).
const (
	UnitPercent     = "%"
	UnitBytes       = "bytes"
	UnitBytesPerSec = "bytes/s"
	UnitCount       = "count"
	UnitSeconds     = "seconds"
)

// hostUnits are the fixed names of the host:* metrics and their units. Everything else a server
// sends is dropped, so a remote agent cannot make the panel create arbitrary series.
var hostUnits = map[string]string{
	"cpu.user": UnitPercent, "cpu.system": UnitPercent, "cpu.nice": UnitPercent, "cpu.iowait": UnitPercent,
	"cpu.irq": UnitPercent, "cpu.softirq": UnitPercent, "cpu.steal": UnitPercent, "cpu.idle": UnitPercent,
	"cpu.used": UnitPercent, "cpu.cores": UnitCount,
	"load.1": UnitCount, "load.5": UnitCount, "load.15": UnitCount,
	"mem.used": UnitBytes, "mem.cache": UnitBytes, "mem.available": UnitBytes, "mem.total": UnitBytes,
	"swap.used": UnitBytes, "swap.total": UnitBytes,
	"psi.cpu": UnitPercent, "psi.mem": UnitPercent, "psi.io": UnitPercent, "psi.mem.full": UnitPercent, "psi.io.full": UnitPercent,
	"net.rx": UnitBytesPerSec, "net.tx": UnitBytesPerSec,
	"disk.read": UnitBytesPerSec, "disk.write": UnitBytesPerSec, "disk.busy": UnitPercent,
	"fs.used": UnitBytes, "fs.total": UnitBytes,
	"procs": UnitCount, "uptime": UnitSeconds,
	"containers.total": UnitCount, "containers.unhealthy": UnitCount, "containers.nohealth": UnitCount,
	"containers.restarted1h": UnitCount,
}

// appUnits are the app:* and db:* metrics.
var appUnits = map[string]string{
	"cpu": UnitPercent, "cpu.throttled": UnitPercent,
	"mem.used": UnitBytes, "mem.limit": UnitBytes,
	"io.read": UnitBytesPerSec, "io.write": UnitBytesPerSec,
	"net.rx": UnitBytesPerSec, "net.tx": UnitBytesPerSec,
	"pids": UnitCount, "restarts": UnitCount,
}

// KnownHostMetric reports whether name is a host:* metric.
func KnownHostMetric(name string) bool { _, ok := hostUnits[name]; return ok }

// UnitOf is the unit of a metric of a target ("" for an unknown name). target is "host:…",
// "app:…" or "db:…".
func UnitOf(target, name string) string {
	if strings.HasPrefix(target, "host:") {
		return hostUnits[name]
	}
	return appUnits[name]
}

// HostMetricNames and AppMetricNames list the names (for documentation and tests).
func HostMetricNames() []string { return keys(hostUnits) }

// AppMetricNames lists the app:* and db:* metric names.
func AppMetricNames() []string { return keys(appUnits) }

func keys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}
