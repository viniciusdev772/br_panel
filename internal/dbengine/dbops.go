package dbengine

import (
	"context"
	"errors"
	"io"

	"github.com/viniciusdev772/br_panel/internal/store"
)

// dbOps is what the manager does with a running database whatever the runtime: back it up, read
// its data, change its password. hostOps runs the host's client programs, dockerOps runs them
// inside the container.
type dbOps interface {
	backup(ctx context.Context, inst Instance, dst string, log io.Writer) error
	restore(ctx context.Context, inst Instance, src string, log io.Writer) error
	// restoreOffline engines need the database stopped while the backup is put in place.
	restoreOffline() bool
	setPassword(ctx context.Context, inst Instance, newPassword string) error
	tables(ctx context.Context, inst Instance) ([]string, error)
	preview(ctx context.Context, inst Instance, name string) (Preview, error)
	create(ctx context.Context, inst Instance, item, value string) error
	backupExt() string
}

// hostOps drives a database that systemd runs on the host.
type hostOps struct {
	e    engine
	bins any
	r    runner
}

func (o hostOps) backup(ctx context.Context, inst Instance, dst string, log io.Writer) error {
	return o.e.backup(ctx, o.r, inst, o.bins, dst, log)
}

func (o hostOps) restore(ctx context.Context, inst Instance, src string, log io.Writer) error {
	return o.e.restore(ctx, o.r, inst, o.bins, src, log)
}

func (o hostOps) restoreOffline() bool { return o.e.restoreOffline() }
func (o hostOps) backupExt() string    { return o.e.backupExt() }

func (o hostOps) setPassword(ctx context.Context, inst Instance, pw string) error {
	return o.e.setPassword(ctx, o.r, inst, o.bins, pw)
}

func (o hostOps) tables(ctx context.Context, inst Instance) ([]string, error) {
	return o.e.tables(ctx, o.r, inst, o.bins)
}

func (o hostOps) preview(ctx context.Context, inst Instance, name string) (Preview, error) {
	return o.e.preview(ctx, o.r, inst, o.bins, name)
}

func (o hostOps) create(ctx context.Context, inst Instance, item, value string) error {
	return o.e.create(ctx, o.r, inst, o.bins, item, value)
}

// opsFor loads a database and the operations that fit its runtime.
func (m *Manager) opsFor(name string) (Instance, dbOps, error) {
	d, ok := m.Store.GetDatabase(name)
	if !ok {
		return Instance{}, nil, errors.New("banco não encontrado")
	}
	inst := m.Instance(d)
	if d.Runtime == store.RuntimeDocker {
		ops, err := m.dockerOpsFor(inst)
		return inst, ops, err
	}
	inst, e, bins, err := m.get(name)
	if err != nil {
		return Instance{}, nil, err
	}
	ops := hostOps{e: e, bins: bins, r: m.runnerFor(inst)}
	if inst.Remote() {
		return inst, remoteOps{ops}, nil
	}
	return inst, ops, nil
}
