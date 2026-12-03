package dbengine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/viniciusdev772/br_panel/internal/node"
	"github.com/viniciusdev772/br_panel/internal/store"
)

// The standard-port forward (forward.go) of a database on another server: the same socket unit and
// systemd-socket-proxyd, written by the agent into that server's unit folder, listening on
// 127.0.0.1:<standard port> there. It serves the apps of that server that hardcode localhost:5432
// (or 3306, 27017, 6379). The private network does not change anything: the forward is loopback
// only, for processes on the database's own server. The agent accepts the two files and their
// systemctl verbs only under the name brpanelfwd-<db> (agent/handler.go).

// proxydDirs are where systemd packages ship systemd-socket-proxyd.
var proxydDirs = []string{"/usr/lib/systemd", "/lib/systemd", "/usr/libexec/systemd"}

func (m *Manager) enableForwardRemote(d store.Database) error {
	std := StandardPort(Kind(d.Kind))
	switch {
	case std == 0:
		return errors.New("tipo de banco sem porta padrão")
	case std == d.Port:
		return fmt.Errorf("o banco já usa a porta padrão (%d); não há o que repassar", std)
	}
	srv := m.serverFor(d)
	inst := m.Instance(d)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	active := m.ForwardState(d).Active
	if !active {
		if m.Store.UsedPortsOn(d.Node)[std] {
			return fmt.Errorf("a porta %d já é usada por outro app ou banco do servidor %s", std, d.Node)
		}
		if srv.Listening(ctx, "127.0.0.1", std, time.Second) {
			return fmt.Errorf("a porta %d em 127.0.0.1 do servidor %s já está ocupada (outro serviço ou outro repasse)", std, d.Node)
		}
	}
	// A database in a container has no folder there yet; the lookup below runs in one.
	if err := srv.EnsureUser(inst.RunUser); err != nil {
		return fmt.Errorf("servidor %s: %w", d.Node, err)
	}
	if err := srv.MkdirAll(m.DBRoot(), ""); err != nil {
		return err
	}
	if err := srv.MkdirAll(inst.Dir, inst.RunUser); err != nil {
		return err
	}
	proxyd := m.runnerFor(inst).which(proxydDirs, "systemd-socket-proxyd")
	if proxyd == "" {
		return fmt.Errorf("systemd-socket-proxyd não encontrado no servidor %s (vem com o pacote systemd)", d.Node)
	}
	socket, service := renderForwardSpec(fwdSpec{DB: d.Name, ListenHost: PrivateHost, Listen: std, Target: d.Port, Proxyd: proxyd, DockerDB: isDockerDB(d)})
	for ext, body := range map[string]string{".socket": socket, ".service": service} {
		if err := srv.WriteFile(m.fwdFile(d.Name, ext), []byte(body), 0o644); err != nil {
			return fmt.Errorf("servidor %s: %w", d.Node, err)
		}
	}
	unit := fwdUnitBase(d.Name) + ".socket"
	for _, args := range [][]string{{"daemon-reload"}, {"enable", "--now", unit}} {
		if err := srv.Systemctl(ctx, io.Discard, args...); err != nil {
			m.removeForwardRemote(d)
			return fmt.Errorf("não consegui ativar o repasse no servidor %s: %w", d.Node, err)
		}
	}
	m.record("database", d.Name, fmt.Sprintf("Repasse ativado no servidor %s: 127.0.0.1:%d → %d", d.Node, std, d.Port))
	return nil
}

func (m *Manager) removeForwardRemote(d store.Database) {
	srv := m.serverFor(d)
	for _, ext := range []string{".socket", ".service"} {
		_ = srv.Remove(m.fwdFile(d.Name, ext))
	}
	_, _ = srv.Ctl("daemon-reload")
}

func (m *Manager) disableForwardRemote(d store.Database) error {
	srv := m.serverFor(d)
	if !srv.Exists(m.fwdFile(d.Name, ".socket")) {
		return nil
	}
	base := fwdUnitBase(d.Name)
	if out, err := srv.Ctl("disable", "--now", base+".socket"); err != nil && errors.Is(err, node.ErrUnreachable) {
		return fmt.Errorf("servidor %s sem contato: %s", d.Node, out)
	}
	_, _ = srv.Ctl("stop", base+".service")
	m.removeForwardRemote(d)
	m.record("database", d.Name, "Repasse desativado no servidor "+d.Node)
	return nil
}
