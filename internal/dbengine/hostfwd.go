package dbengine

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/viniciusdev772/br_panel/internal/docker"
	"github.com/viniciusdev772/br_panel/internal/store"
	"github.com/viniciusdev772/br_panel/internal/systemd"
)

// A container cannot use 127.0.0.1 to reach a database that systemd runs on the host. Each
// referenced systemd database gets its own tiny Docker bridge, brpanel-hostdb-<db> (a /29 carved
// from one private supernet), and a socket-activated forwarder that listens on that bridge's
// gateway and proxies to the database on loopback. The container joins only the host networks of
// the databases it references. Joining is not enough on its own: the gateway is an address of the
// host, which any container reaches through its own bridge, so the socket unit only accepts
// connections from that /29 (IPAddressAllow on the .socket) and the forwarder's cgroup may only
// talk to that /29 and loopback (IPAddressAllow on the .service).

const (
	// HostNetPrefix starts the name of the Docker network of a systemd database seen from containers.
	HostNetPrefix = "brpanel-hostdb-"
	// hostMask is the size of each host network: gateway + 5 containers is plenty.
	hostMask = 29
)

// HostNetName is the Docker network a container joins to reach the systemd database db.
func HostNetName(db string) string { return HostNetPrefix + db }

// hostFwdBase is the unit name (without extension) of the forwarder of db on its host network.
func hostFwdBase(db string) string { return "brpanelfwdh-" + db }

// HostNet is the network through which containers reach one systemd database.
type HostNet struct {
	Name    string // brpanel-hostdb-<db>
	Subnet  string // the /29
	Gateway string // the address the forwarder listens on and apps connect to
}

// supernetCandidates are the /20 blocks tried for the supernet, in order. They sit above the
// 10.200-239 /16 pools of daemon.json (docker.PickPool) so the two never compete.
func supernetCandidates() []netip.Prefix {
	var out []netip.Prefix
	for i := 250; i <= 255; i++ {
		out = append(out, netip.PrefixFrom(netip.AddrFrom4([4]byte{10, byte(i), 0, 0}), 20))
	}
	for i := 240; i < 250; i++ {
		out = append(out, netip.PrefixFrom(netip.AddrFrom4([4]byte{10, byte(i), 0, 0}), 20))
	}
	return out
}

func overlapsAny(p netip.Prefix, used []netip.Prefix) bool {
	for _, u := range used {
		if u.IsValid() && u.Bits() > 0 && u.Overlaps(p) {
			return true
		}
	}
	return false
}

// PickHostSupernet returns the first private /20 that overlaps none of used (the routes,
// interface networks and Docker networks of the host).
func PickHostSupernet(used []netip.Prefix) (netip.Prefix, bool) {
	for _, c := range supernetCandidates() {
		if !overlapsAny(c, used) {
			return c, true
		}
	}
	return netip.Prefix{}, false
}

// carveHostNet returns the first /29 of super that overlaps none of taken.
func carveHostNet(super netip.Prefix, taken []netip.Prefix) (netip.Prefix, bool) {
	step := 1 << (32 - hostMask)
	base := super.Masked().Addr().As4()
	start := uint32(base[0])<<24 | uint32(base[1])<<16 | uint32(base[2])<<8 | uint32(base[3])
	size := uint32(1) << (32 - super.Bits())
	for off := uint32(0); off+uint32(step) <= size; off += uint32(step) {
		n := start + off
		p := netip.PrefixFrom(netip.AddrFrom4([4]byte{byte(n >> 24), byte(n >> 16), byte(n >> 8), byte(n)}), hostMask)
		if !overlapsAny(p, taken) {
			return p, true
		}
	}
	return netip.Prefix{}, false
}

// gatewayOf is the first host address of a subnet.
func gatewayOf(p netip.Prefix) netip.Addr { return p.Masked().Addr().Next() }

// dockerClient returns the Docker client, or an error when the Manager has none (tests, or a
// server built without Docker support).
func (m *Manager) dockerClient() (*docker.Client, error) {
	if m.Docker == nil {
		return nil, errors.New("o Docker não está configurado neste painel")
	}
	c := m.Docker()
	if c == nil {
		return nil, errors.New("o Docker não está configurado neste painel")
	}
	return c, nil
}

func (m *Manager) usedPrefixes() []netip.Prefix {
	if m.HostPrefixes != nil {
		return m.HostPrefixes()
	}
	return docker.HostPrefixes()
}

// hostSupernet returns the persisted supernet, choosing and saving one on first use. Persisting
// matters: a prune that removes a host network must recreate it with the same gateway, because
// apps resolve the gateway only at deploy time.
func (m *Manager) hostSupernet(ctx context.Context, dk *docker.Client) (netip.Prefix, []netip.Prefix, error) {
	used := m.usedPrefixes()
	if nets, err := dk.ListNetworks(ctx, nil); err == nil {
		for _, n := range nets {
			for _, c := range n.IPAM.Config {
				if p, err := netip.ParsePrefix(c.Subnet); err == nil && p.Addr().Is4() {
					used = append(used, p.Masked())
				}
			}
		}
	} else {
		return netip.Prefix{}, nil, err
	}
	if s := strings.TrimSpace(m.Settings().DockerHostSubnet); s != "" {
		p, err := netip.ParsePrefix(s)
		if err != nil {
			return netip.Prefix{}, nil, fmt.Errorf("docker_host_subnet inválida: %w", err)
		}
		return p.Masked(), used, nil
	}
	p, ok := PickHostSupernet(used)
	if !ok {
		return netip.Prefix{}, nil, errors.New("não achei uma faixa privada livre para as redes de banco (defina docker_host_subnet em /docker)")
	}
	if m.SaveHostSubnet == nil {
		return netip.Prefix{}, nil, errors.New("não há onde gravar a faixa das redes de banco")
	}
	if err := m.SaveHostSubnet(p.String()); err != nil {
		return netip.Prefix{}, nil, fmt.Errorf("não consegui gravar a faixa %s: %w", p, err)
	}
	return p, used, nil
}

// EnsureHostNet returns the host network of the systemd database db, creating it (a fresh /29 of
// the supernet) when absent. An existing network keeps its address.
func (m *Manager) EnsureHostNet(ctx context.Context, db string) (HostNet, error) {
	dk, err := m.dockerClient()
	if err != nil {
		return HostNet{}, err
	}
	m.hostMu.Lock()
	defer m.hostMu.Unlock()
	name := HostNetName(db)
	if n, err := dk.InspectNetwork(ctx, name); err == nil {
		return hostNetOf(n)
	} else if !docker.IsNotFound(err) {
		return HostNet{}, err
	}
	super, used, err := m.hostSupernet(ctx, dk)
	if err != nil {
		return HostNet{}, err
	}
	// A network recreated after a prune gets its old /29 back when the forwarder unit remembers
	// it: apps resolve the gateway at deploy time and must not be left with a stale address.
	sub, ok := m.rememberedHostNet(db, super, used)
	if !ok {
		sub, ok = carveHostNet(super, used)
	}
	if !ok {
		return HostNet{}, fmt.Errorf("a faixa %s das redes de banco está cheia", super)
	}
	n, err := dk.EnsureNetwork(ctx, docker.NetworkSpec{
		Name: name, Subnet: sub.String(), Gateway: gatewayOf(sub).String(),
		Labels: map[string]string{"brpanel.managed": "1", "brpanel.kind": "net", "brpanel.hostdb": db},
	})
	if err != nil {
		return HostNet{}, fmt.Errorf("não consegui criar a rede %s: %w", name, err)
	}
	return hostNetOf(n)
}

// rememberedHostNet reads the gateway an earlier forwarder of db listened on and returns its /29
// when it still lies inside super and is free.
func (m *Manager) rememberedHostNet(db string, super netip.Prefix, used []netip.Prefix) (netip.Prefix, bool) {
	b, err := os.ReadFile(m.hostFwdFile(db, ".socket"))
	if err != nil {
		return netip.Prefix{}, false
	}
	for _, line := range strings.Split(string(b), "\n") {
		v, ok := strings.CutPrefix(line, "ListenStream=")
		if !ok {
			continue
		}
		host, _, ok := strings.Cut(v, ":")
		if !ok {
			return netip.Prefix{}, false
		}
		a, err := netip.ParseAddr(host)
		if err != nil || !a.Is4() || !super.Contains(a) {
			return netip.Prefix{}, false
		}
		p := netip.PrefixFrom(a, hostMask).Masked()
		if gatewayOf(p) != a || overlapsAny(p, used) {
			return netip.Prefix{}, false
		}
		return p, true
	}
	return netip.Prefix{}, false
}

func hostNetOf(n docker.NetworkInfo) (HostNet, error) {
	hn := HostNet{Name: n.Name, Gateway: n.Gateway()}
	if len(n.IPAM.Config) > 0 {
		hn.Subnet = n.IPAM.Config[0].Subnet
	}
	if hn.Subnet == "" || hn.Gateway == "" {
		return HostNet{}, fmt.Errorf("a rede %s existe sem sub-rede/gateway; apague-a e tente de novo", n.Name)
	}
	return hn, nil
}

func (m *Manager) hostFwdFile(db, ext string) string {
	return filepath.Join(m.Settings().UnitDir, hostFwdBase(db)+ext)
}

// HostForwardActive reports whether the host-network forwarder of db is installed.
func (m *Manager) HostForwardActive(db string) bool {
	_, err := os.Stat(m.hostFwdFile(db, ".socket"))
	return err == nil
}

func (m *Manager) findProxyd() (string, error) {
	if m.Proxyd != "" {
		return m.Proxyd, nil
	}
	return findProxyd()
}

// EnsureHostForward makes the systemd database d reachable from containers: its host network
// exists and the forwarder listens on the gateway. It is idempotent and cheap when nothing
// changed, so a deploy can call it every time. The result carries the gateway to put in the app's
// environment (dbengine.Target.Gateways).
func (m *Manager) EnsureHostForward(ctx context.Context, d store.Database) (HostNet, error) {
	if d.Runtime == store.RuntimeDocker {
		return HostNet{}, errors.New("um banco em contêiner é alcançado pela rede dele, não por repasse do host")
	}
	proxyd, err := m.findProxyd()
	if err != nil {
		return HostNet{}, err
	}
	hn, err := m.EnsureHostNet(ctx, d.Name)
	if err != nil {
		return HostNet{}, err
	}
	socket, service := renderForwardSpec(fwdSpec{DB: d.Name, ListenHost: hn.Gateway, Listen: d.Port, Target: d.Port, Proxyd: proxyd, Allow: hn.Subnet})
	changed := false
	for ext, body := range map[string]string{".socket": socket, ".service": service} {
		p := m.hostFwdFile(d.Name, ext)
		if old, err := os.ReadFile(p); err == nil && string(old) == body {
			continue
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			return HostNet{}, err
		}
		changed = true
	}
	unit := hostFwdBase(d.Name) + ".socket"
	if changed {
		_, _ = systemd.Ctl("daemon-reload")
	}
	if changed || systemd.StateUnit(unit) != "active" {
		if out, err := systemd.Ctl("enable", "--now", unit); err != nil {
			m.removeHostForwardFiles(d.Name)
			return HostNet{}, fmt.Errorf("não consegui ativar o repasse para contêineres: %s", strings.TrimSpace(out))
		}
		if changed {
			_, _ = systemd.Ctl("restart", unit) // pick up a new gateway/port on an already active socket
		}
		m.record("database", d.Name, fmt.Sprintf("Repasse para contêineres: %s:%d → 127.0.0.1:%d", hn.Gateway, d.Port, d.Port))
	}
	m.ufwAllow(ctx, hn, d.Port)
	return hn, nil
}

func (m *Manager) removeHostForwardFiles(db string) {
	for _, ext := range []string{".socket", ".service"} {
		_ = os.Remove(m.hostFwdFile(db, ext))
	}
	_, _ = systemd.Ctl("daemon-reload")
}

// RemoveHostForward stops the forwarder of db, removes its units, firewall rule and network. It is
// a no-op for a database that never had one. A network that still has containers attached is left
// alone (Docker refuses) so a running app is not cut off.
func (m *Manager) RemoveHostForward(ctx context.Context, db string) {
	var hn HostNet
	if dk, err := m.dockerClient(); err == nil {
		if n, err := dk.InspectNetwork(ctx, HostNetName(db)); err == nil {
			hn, _ = hostNetOf(n)
		}
	}
	if m.HostForwardActive(db) {
		unit := hostFwdBase(db)
		_, _ = systemd.Ctl("disable", "--now", unit+".socket")
		_, _ = systemd.Ctl("stop", unit+".service")
		m.removeHostForwardFiles(db)
		m.record("database", db, "Repasse para contêineres desativado")
	}
	if hn.Name == "" {
		return
	}
	if d, ok := m.Store.GetDatabase(db); ok {
		m.ufwDelete(ctx, hn, d.Port)
	}
	if dk, err := m.dockerClient(); err == nil {
		_ = dk.RemoveNetwork(ctx, hn.Name) // refused while containers are attached: fine
	}
}

// ---- firewall (best effort) ----

// ufwActive reports whether ufw is installed and enabled.
func (m *Manager) ufwActive(ctx context.Context) bool {
	if _, err := exec.LookPath("ufw"); err != nil {
		return false
	}
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(cctx, "ufw", "status").Output()
	return err == nil && strings.Contains(string(out), "Status: active")
}

func ufwRule(hn HostNet, port int) []string {
	return []string{"from", hn.Subnet, "to", hn.Gateway, "port", strconv.Itoa(port), "proto", "tcp"}
}

// ufwAllow lets the host network's containers reach the forwarder when ufw's INPUT policy would
// drop them. Failure is logged, never fatal: without ufw (or with another firewall) it is not needed.
func (m *Manager) ufwAllow(ctx context.Context, hn HostNet, port int) {
	if !m.ufwActive(ctx) {
		return
	}
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	args := append([]string{"allow"}, ufwRule(hn, port)...)
	args = append(args, "comment", "brpanel")
	if out, err := exec.CommandContext(cctx, "ufw", args...).CombinedOutput(); err != nil {
		m.record("database", strings.TrimPrefix(hn.Name, HostNetPrefix), "Não consegui liberar o repasse no ufw: "+strings.TrimSpace(string(out)))
	}
}

func (m *Manager) ufwDelete(ctx context.Context, hn HostNet, port int) {
	if !m.ufwActive(ctx) {
		return
	}
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	args := append([]string{"delete", "allow"}, ufwRule(hn, port)...)
	_, _ = exec.CommandContext(cctx, "ufw", args...).CombinedOutput() // best effort: the rule may not exist
}

// DBNetName is the network of a container database; apps that reference it join it and reach the
// database by its name.
func DBNetName(db string) string { return "brpanel-db-" + db }
