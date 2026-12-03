package dbengine

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"

	"github.com/viniciusdev772/br_panel/internal/store"
	"github.com/viniciusdev772/br_panel/internal/systemd"
)

// A "forward" makes the engine's standard port on loopback (3306, 5432, 27017, 6379) reach a
// managed database that lives on another port. It serves projects that hardcode localhost:3306
// in their source: no code change, any language. It is a systemd socket plus
// systemd-socket-proxyd, so it survives reboots and starts the database on first use.

// StandardPort is the port clients assume for an engine when nothing else is configured.
func StandardPort(k Kind) int {
	switch k {
	case Postgres:
		return 5432
	case MySQL:
		return 3306
	case MongoDB:
		return 27017
	case Redis:
		return 6379
	}
	return 0
}

// ForwardInfo is what the database page shows about its forward.
type ForwardInfo struct {
	Port     int  // standard port that would be forwarded
	Active   bool // the forward units exist
	Possible bool // false when the database already listens on its standard port
}

func fwdUnitBase(db string) string { return "brpanelfwd-" + db }

func (m *Manager) fwdFile(db, ext string) string {
	return filepath.Join(m.Settings().UnitDir, fwdUnitBase(db)+ext)
}

// ForwardState reports the forward of a database. Whether it is active is read from the unit
// files themselves, so there is no second source of truth to drift.
func (m *Manager) ForwardState(d store.Database) ForwardInfo {
	std := StandardPort(Kind(d.Kind))
	if d.Node != "" { // the forwarder is a unit of the database's own server
		return ForwardInfo{Port: std, Active: m.serverFor(d).Exists(m.fwdFile(d.Name, ".socket")), Possible: std != 0 && std != d.Port}
	}
	_, err := os.Stat(m.fwdFile(d.Name, ".socket"))
	return ForwardInfo{Port: std, Active: err == nil, Possible: std != 0 && std != d.Port}
}

// renderForward returns the .socket and .service texts. ipv6 adds [::1], which fails to bind on
// hosts without IPv6 loopback.
func renderForward(db string, listen, target int, proxyd string, ipv6 bool) (socket, service string) {
	return renderForwardSpec(fwdSpec{DB: db, ListenHost: PrivateHost, Listen: listen, Target: target, Proxyd: proxyd, IPv6: ipv6})
}

// fwdSpec describes one forwarder. Two kinds exist: the loopback one above (ListenHost
// 127.0.0.1) and the host-network one of hostfwd.go (ListenHost is the gateway of the bridge a
// container reaches the host through, Allow is that bridge's subnet).
type fwdSpec struct {
	DB         string
	ListenHost string
	Listen     int
	Target     int
	Proxyd     string
	IPv6       bool   // adds [::1]; only for the loopback forwarder
	DockerDB   bool   // the database is a container: there is no brpaneldb-<db>.service to depend on
	Allow      string // subnet; when set the service may only talk to it and to loopback
}

// renderForwardSpec returns the .socket and .service texts of f.
func renderForwardSpec(f fwdSpec) (socket, service string) {
	bridge := f.Allow != ""
	socket = fmt.Sprintf("# Gerado pelo BR Panel — não edite.\n[Unit]\nDescription=BR Panel: %s:%d -> banco %s (porta %d)\n", f.ListenHost, f.Listen, f.DB, f.Target)
	if bridge {
		// The bridge only exists once Docker is up; FreeBind lets the socket bind before it does.
		socket += "After=docker.service\n"
	}
	socket += fmt.Sprintf("\n[Socket]\nListenStream=%s:%d\n", f.ListenHost, f.Listen)
	if bridge {
		socket += "FreeBind=true\n"
		// Who may connect is decided here: the service's IP list does not apply to a socket passed
		// in by socket activation, and a container on any other bridge reaches this host address
		// too (the host routes to its own addresses), so only the bridge's subnet is let in.
		socket += fmt.Sprintf("IPAddressDeny=any\nIPAddressAllow=%s\n", f.Allow)
	}
	if f.IPv6 {
		socket += fmt.Sprintf("ListenStream=[::1]:%d\n", f.Listen)
	}
	socket += "\n[Install]\nWantedBy=sockets.target\n"

	service = fmt.Sprintf("# Gerado pelo BR Panel — não edite.\n[Unit]\nDescription=BR Panel: repasse %d -> 127.0.0.1:%d (banco %s)\n", f.Listen, f.Target, f.DB)
	var after []string
	if bridge {
		after = append(after, "docker.service")
	}
	if !f.DockerDB {
		// Starts the database on first use. A container database is supervised by Docker instead.
		service += fmt.Sprintf("Requires=%s\n", systemd.DBUnitName(f.DB))
		after = append(after, systemd.DBUnitName(f.DB))
	}
	for _, a := range after {
		service += fmt.Sprintf("After=%s\n", a)
	}
	service += fmt.Sprintf("\n[Service]\nExecStart=%s 127.0.0.1:%d\nPrivateTmp=yes\nDynamicUser=yes\nNoNewPrivileges=yes\n", f.Proxyd, f.Target)
	if bridge {
		// The proxy sees only that bridge (peers) and loopback (the database); nothing else.
		service += fmt.Sprintf("IPAddressDeny=any\nIPAddressAllow=%s 127.0.0.0/8\n", f.Allow)
	}
	return socket, service
}

// findProxyd locates systemd-socket-proxyd (part of the systemd package).
func findProxyd() (string, error) {
	for _, p := range []string{"/usr/lib/systemd/systemd-socket-proxyd", "/lib/systemd/systemd-socket-proxyd", "/usr/libexec/systemd/systemd-socket-proxyd"} {
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
			return p, nil
		}
	}
	return "", errors.New("systemd-socket-proxyd não encontrado (vem com o pacote systemd)")
}

func canListen(network, addr string) bool {
	l, err := net.Listen(network, addr)
	if err != nil {
		return false
	}
	_ = l.Close()
	return true
}

// EnableForward exposes the engine's standard port on loopback and sends it to the database.
func (m *Manager) EnableForward(name string) error {
	d, ok := m.Store.GetDatabase(name)
	if !ok {
		return errors.New("banco não encontrado")
	}
	if d.Node != "" {
		return m.enableForwardRemote(d)
	}
	proxyd, err := findProxyd()
	if err != nil {
		return err
	}
	return m.enableForward(d, StandardPort(Kind(d.Kind)), proxyd)
}

// enableForward is EnableForward with the port and proxy binary given (tests use a free port).
func (m *Manager) enableForward(d store.Database, listen int, proxyd string) error {
	switch {
	case listen == 0:
		return errors.New("tipo de banco sem porta padrão")
	case listen == d.Port:
		return fmt.Errorf("o banco já usa a porta padrão (%d); não há o que repassar", listen)
	}
	already := m.ForwardState(d).Active
	if !already {
		if m.Store.UsedPorts()[listen] {
			return fmt.Errorf("a porta %d já é usada por outro app ou banco do painel", listen)
		}
		if !canListen("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(listen))) {
			return fmt.Errorf("a porta %d em 127.0.0.1 já está ocupada (outro serviço ou outro repasse)", listen)
		}
	}
	socket, service := renderForwardSpec(fwdSpec{DB: d.Name, ListenHost: PrivateHost, Listen: listen, Target: d.Port, Proxyd: proxyd,
		IPv6: canListen("tcp6", net.JoinHostPort("::1", "0")), DockerDB: d.Runtime == store.RuntimeDocker})
	for ext, body := range map[string]string{".socket": socket, ".service": service} {
		if err := os.WriteFile(m.fwdFile(d.Name, ext), []byte(body), 0o644); err != nil {
			return err
		}
	}
	_, _ = systemd.Ctl("daemon-reload")
	if out, err := systemd.Ctl("enable", "--now", fwdUnitBase(d.Name)+".socket"); err != nil {
		m.removeForwardFiles(d.Name)
		return fmt.Errorf("não consegui ativar o repasse: %s", out)
	}
	m.record("database", d.Name, fmt.Sprintf("Repasse ativado: 127.0.0.1:%d → %d", listen, d.Port))
	return nil
}

func (m *Manager) removeForwardFiles(name string) {
	for _, ext := range []string{".socket", ".service"} {
		_ = os.Remove(m.fwdFile(name, ext))
	}
	_, _ = systemd.Ctl("daemon-reload")
}

// DisableForward stops and removes the forward. It is a no-op when there is none.
func (m *Manager) DisableForward(name string) error {
	d, ok := m.Store.GetDatabase(name)
	if !ok {
		return nil
	}
	return m.disableForwardOf(d)
}

// disableForwardOf is DisableForward for the instance d describes (a move cleans up an instance
// the record no longer points at).
func (m *Manager) disableForwardOf(d store.Database) error {
	if d.Node != "" {
		return m.disableForwardRemote(d)
	}
	name := d.Name
	if _, err := os.Stat(m.fwdFile(name, ".socket")); err != nil {
		return nil
	}
	_, _ = systemd.Ctl("disable", "--now", fwdUnitBase(name)+".socket")
	_, _ = systemd.Ctl("stop", fwdUnitBase(name)+".service")
	m.removeForwardFiles(name)
	m.record("database", name, "Repasse desativado")
	return nil
}
