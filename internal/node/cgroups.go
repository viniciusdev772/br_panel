package node

import (
	"context"
	"path/filepath"

	"github.com/viniciusdev772/br_panel/internal/sysinfo"
)

// ReadCgroups reads units under root (CgroupRoot on a real server).
func ReadCgroups(root string, units []string) []CgroupSample {
	out := make([]CgroupSample, 0, len(units))
	for _, u := range units {
		cpu, mem, ok := sysinfo.ReadCgroup(filepath.Join(root, u))
		out = append(out, CgroupSample{Unit: u, CPUUsec: cpu, MemBytes: mem, OK: ok})
	}
	return out
}

// Cgroups implements Sampler.
func (Local) Cgroups(_ context.Context, units []string) ([]CgroupSample, error) {
	return ReadCgroups(CgroupRoot, units), nil
}

// UpdateAgent asks the agent to download the panel's program, check its SHA-256 and restart.
// The answer arrives before the restart.
func (r *Remote) UpdateAgent(ctx context.Context, sha256 string) error {
	var rep Reply
	if err := r.call(ctx, PathUpdate, UpdateReq{SHA256: sha256}, &rep); err != nil {
		return err
	}
	return replyErr(rep)
}

// Cgroups implements Sampler: an unreachable server returns an error, never empty readings.
func (r *Remote) Cgroups(ctx context.Context, units []string) ([]CgroupSample, error) {
	var rep CgroupReply
	if err := r.call(ctx, PathCgroups, Units{Units: units}, &rep); err != nil {
		return nil, err
	}
	return rep.Samples, nil
}
