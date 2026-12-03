package dbengine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/viniciusdev772/br_panel/internal/store"
	"github.com/viniciusdev772/br_panel/internal/systemd"
	"github.com/viniciusdev772/br_panel/internal/validate"
)

// Memory and CPU limits of a database use the same fields and the same checks as an app's
// (validate.Scale): 0 means no limit. Native databases get MemoryMax/MemoryHigh and CPUQuota in
// their unit, containers get Memory and NanoCpus. Changing a limit restarts the database.

// nanoCPUs converts percent of one CPU (200 = two CPUs) to Docker's NanoCpus.
func nanoCPUs(percent int) int64 { return int64(percent) * 10_000_000 }

// SetLimits validates, records and applies new limits. The database restarts; the caller shows the
// warning.
func (m *Manager) SetLimits(name string, memoryMB, cpuPercent int) error {
	if err := validate.Scale(1, memoryMB, cpuPercent, 0); err != nil {
		return err
	}
	d, ok := m.Store.GetDatabase(name)
	if !ok {
		return errors.New("banco não encontrado")
	}
	if d.Status != store.DBReady {
		return errors.New("o banco ainda não está pronto")
	}
	if d.MemoryMB == memoryMB && d.CPUPercent == cpuPercent {
		return nil
	}
	if !m.begin(name, "limites") {
		return errors.New("já há uma operação em andamento neste banco")
	}
	old := d
	if err := m.Store.SetDatabaseLimits(name, memoryMB, cpuPercent); err != nil {
		m.end(name)
		return err
	}
	d.MemoryMB, d.CPUPercent = memoryMB, cpuPercent
	go func() {
		defer m.end(name)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		log, closeLog := m.openOpLog(name)
		defer closeLog()
		fmt.Fprintf(log, "\n== limites: memória %d MB, CPU %d%% ==\n", memoryMB, cpuPercent)
		if err := m.reapply(ctx, d, log); err != nil {
			fmt.Fprintf(log, "FALHOU: %v\n", err)
			// keep the record in step with what actually runs
			_ = m.Store.SetDatabaseLimits(name, old.MemoryMB, old.CPUPercent)
			m.record("database", name, "Falha ao aplicar os limites: "+firstLine(err.Error()))
			return
		}
		m.record("database", name, fmt.Sprintf("Limites: %s de memória, %s de CPU", limitText(memoryMB, "MB"), limitText(cpuPercent, "%")))
	}()
	return nil
}

func limitText(n int, unit string) string {
	if n == 0 {
		return "sem limite"
	}
	return fmt.Sprint(n, " ", unit)
}

// reapply rebuilds what runs the database (the unit, or the container) from the record and
// restarts it, then waits until it answers. Used when the limits or the preloaded libraries change.
func (m *Manager) reapply(ctx context.Context, d store.Database, log io.Writer) error {
	if isDockerDB(d) {
		dk, err := m.dockerClient()
		if err != nil {
			return err
		}
		inst := m.Instance(d)
		k, err := kindOf(inst)
		if err != nil {
			return err
		}
		if err := m.dockerRecreate(ctx, dk, inst, k, log); err != nil {
			return err
		}
		return waitDockerReady(ctx, dk, DockerContainerName(d.Name), dockerProvisionWait)
	}
	inst, e, bins, err := m.get(d.Name)
	if err != nil {
		return err
	}
	if inst.Remote() {
		if err := m.remoteApply(ctx, inst, e, bins, log); err != nil {
			return err
		}
		if !m.serverFor(inst.Database).Listening(ctx, inst.probeHost(), inst.Port, 120*time.Second) {
			return fmt.Errorf("o banco não respondeu no servidor %s", inst.Node)
		}
		return nil
	}
	if err := m.writeUnit(inst, e, bins); err != nil {
		return err
	}
	_, _ = systemd.Ctl("daemon-reload")
	if out, err := systemd.Ctl("restart", systemd.DBUnitName(d.Name)); err != nil {
		return fmt.Errorf("%s", out)
	}
	return waitTCP(ctx, fmt.Sprintf("127.0.0.1:%d", inst.Port), 120*time.Second)
}
