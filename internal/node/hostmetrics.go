package node

import (
	"context"
	"sync"
	"time"

	"github.com/viniciusdev772/br_panel/internal/sysinfo"
)

// PathHostMetrics asks the agent for one reading of the host:* metrics of its machine (CPU,
// memory, load, pressure, network, disks, mounts). The request has no fields: what is read is
// fixed by the agent, never chosen by the request.
const PathHostMetrics = "/v1/hostmetrics"

// HostMetricsReply is the answer of PathHostMetrics. Rates (CPU shares, bytes/s) are computed by
// the agent from the previous request, so the first answer after the agent starts has none.
type HostMetricsReply struct {
	Samples []sysinfo.Sample `json:"samples"`
}

// HostSampler is implemented by the nodes that can read the host metrics (Local and Remote);
// separate from Node so that fakes of Node keep compiling.
type HostSampler interface {
	HostMetrics(ctx context.Context) ([]sysinfo.Sample, error)
}

var (
	localHost   sysinfo.HostCollector
	localHostMu sync.Mutex
)

// HostMetrics implements HostSampler on this machine. The deltas live in one collector per
// process, so every caller (the agent's route) shares the same previous reading.
func (Local) HostMetrics(context.Context) ([]sysinfo.Sample, error) {
	localHostMu.Lock()
	defer localHostMu.Unlock()
	return localHost.Collect(time.Now()), nil
}

// HostMetrics implements HostSampler: an unreachable server returns an error, never empty
// readings (the panel records nothing for it, never a false zero).
func (r *Remote) HostMetrics(ctx context.Context) ([]sysinfo.Sample, error) {
	var rep HostMetricsReply
	if err := r.call(ctx, PathHostMetrics, struct{}{}, &rep); err != nil {
		return nil, err
	}
	return rep.Samples, nil
}
