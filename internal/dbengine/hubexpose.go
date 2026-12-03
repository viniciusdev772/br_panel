package dbengine

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/viniciusdev772/br_panel/internal/node"
	"github.com/viniciusdev772/br_panel/internal/store"
	"github.com/viniciusdev772/br_panel/internal/systemd"
)

// A database of the panel's own server listens on loopback only (docs/adr/0010): from another
// server 127.0.0.1 is that server itself. To let the apps of the other servers reach it, a
// socket-activated forwarder (systemd-socket-proxyd, the same piece the "repasse" of forward.go
// uses) listens on the panel's address of the private network, 10.77.0.1, on the database's own
// port and hands the connection to 127.0.0.1:<port>. The database itself keeps listening on
// loopback, so this works for every engine and runtime (a container publishes on loopback too).
//
// The socket is limited three ways, so nothing but the other servers of the private network gets in:
//
//   - BindToDevice=brpanel: the socket only receives what arrives on the WireGuard interface;
//   - IPAddressDeny=any / IPAddressAllow=10.77.0.0/24: only peers of the private network;
//   - the address itself lives on that interface only.
//
// FreeBind lets the socket start before the interface is up (After=wg-quick@brpanel orders it).

func hubFwdBase(db string) string { return "brpanelfwdw-" + db }

func (m *Manager) hubFile(db, ext string) string {
	return filepath.Join(m.Settings().UnitDir, hubFwdBase(db)+ext)
}

// HubActive tells whether the private network exists: at least one server has joined it, so the
// panel's address 10.77.0.1 is up.
func (m *Manager) HubActive() bool {
	for _, n := range m.Store.ListNodes() {
		if n.WGPubKey != "" && n.WGIP != "" {
			return true
		}
	}
	return false
}

// HubExposed reports whether apps on other servers can reach the database through the private
// network. The unit files are the only source of truth.
func (m *Manager) HubExposed(d store.Database) bool {
	if d.Node != "" {
		return false
	}
	_, err := os.Stat(m.hubFile(d.Name, ".socket"))
	return err == nil
}

// renderHub returns the .socket and .service texts of the private-network forwarder of db.
func renderHub(db string, port int, proxyd string, dockerDB bool) (socket, service string) {
	allow := node.WGNetwork.String()
	socket = fmt.Sprintf(`# Gerado pelo BR Panel — não edite.
[Unit]
Description=BR Panel: %s:%d -> banco %s (rede privada)
After=wg-quick@%s.service

[Socket]
ListenStream=%s:%d
FreeBind=true
BindToDevice=%s
IPAddressDeny=any
IPAddressAllow=%s

[Install]
WantedBy=sockets.target
`, store.WGHub, port, db, node.WGInterface, store.WGHub, port, node.WGInterface, allow)

	service = fmt.Sprintf("# Gerado pelo BR Panel — não edite.\n[Unit]\nDescription=BR Panel: rede privada %d -> 127.0.0.1:%d (banco %s)\n", port, port, db)
	if !dockerDB {
		// Starts the database on first use. A container database is supervised by Docker instead.
		service += fmt.Sprintf("Requires=%[1]s\nAfter=%[1]s\n", systemd.DBUnitName(db))
	}
	// The service keeps the accepted connection (a peer of the private network) and talks to the
	// database on loopback; nothing else.
	service += fmt.Sprintf("\n[Service]\nExecStart=%s 127.0.0.1:%d\nPrivateTmp=yes\nDynamicUser=yes\nNoNewPrivileges=yes\nIPAddressDeny=any\nIPAddressAllow=%s 127.0.0.0/8\n", proxyd, port, allow)
	return socket, service
}

// ExposeOnHub makes the database of this server reachable at 10.77.0.1:<port> for the other
// servers. It is idempotent (it rewrites the units, so a changed port is picked up) and fails when
// the private network does not exist yet.
func (m *Manager) ExposeOnHub(name string) error {
	d, ok := m.Store.GetDatabase(name)
	if !ok {
		return errors.New("banco não encontrado")
	}
	if d.Node != "" {
		return errors.New("o banco já está em outro servidor")
	}
	if !m.HubActive() {
		return errors.New("a rede privada entre os servidores ainda não existe: adicione um servidor em Servidores")
	}
	proxyd := m.Proxyd
	if proxyd == "" {
		var err error
		if proxyd, err = findProxyd(); err != nil {
			return err
		}
	}
	socket, service := renderHub(d.Name, d.Port, proxyd, isDockerDB(d))
	changed := false
	for ext, body := range map[string]string{".socket": socket, ".service": service} {
		if old, err := os.ReadFile(m.hubFile(name, ext)); err == nil && string(old) == body {
			continue
		}
		changed = true
		if err := os.MkdirAll(filepath.Dir(m.hubFile(name, ext)), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(m.hubFile(name, ext), []byte(body), 0o644); err != nil {
			return err
		}
	}
	if !changed && m.hubRunning(name) {
		return nil
	}
	_, _ = systemd.Ctl("daemon-reload")
	if out, err := systemd.Ctl("enable", "--now", hubFwdBase(name)+".socket"); err != nil {
		m.removeHubFiles(name)
		return fmt.Errorf("não consegui abrir o banco para os outros servidores: %s", out)
	}
	if changed {
		_, _ = systemd.Ctl("restart", hubFwdBase(name)+".socket")
	}
	m.record("database", name, fmt.Sprintf("Banco alcançável pelos outros servidores em %s:%d", store.WGHub, d.Port))
	return nil
}

func (m *Manager) hubRunning(name string) bool {
	return systemd.StateUnit(hubFwdBase(name)+".socket") == "active"
}

func (m *Manager) removeHubFiles(name string) {
	for _, ext := range []string{".socket", ".service"} {
		_ = os.Remove(m.hubFile(name, ext))
	}
	_, _ = systemd.Ctl("daemon-reload")
}

// UnexposeOnHub closes the private-network forwarder of a database. It is a no-op when there is none.
func (m *Manager) UnexposeOnHub(name string) {
	if _, err := os.Stat(m.hubFile(name, ".socket")); err != nil {
		return
	}
	_, _ = systemd.Ctl("disable", "--now", hubFwdBase(name)+".socket")
	_, _ = systemd.Ctl("stop", hubFwdBase(name)+".service")
	m.removeHubFiles(name)
	m.record("database", name, "Banco fechado para os outros servidores")
}
