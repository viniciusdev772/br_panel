package node

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// The servers talk to each other through a WireGuard network of their own (docs/adr/0010): the
// panel's server is the hub (10.77.0.1) and every other one a spoke (10.77.0.N) that knows only the
// hub. Spokes keep the tunnel open with a keepalive, so a server behind NAT works the same way its
// agent does: it dials out. Nginx on the hub reaches the apps of a spoke at 10.77.0.N:port.

// WGInterface is the name of the interface (and of /etc/wireguard/<name>.conf, wg-quick@<name>).
const WGInterface = "brpanel"

// WGNetwork is the private network; every address and allowed IP must lie inside it.
var WGNetwork = netip.MustParsePrefix("10.77.0.0/24")

// WGConfig is the private network as one server sees it. The zero value only asks for the key.
type WGConfig struct {
	Address    string   `json:"address"`               // this server, "10.77.0.N/24"
	ListenPort int      `json:"listen_port,omitempty"` // UDP port; the hub listens, spokes may leave it 0
	Peers      []WGPeer `json:"peers,omitempty"`
	// Forward makes this server pass traffic between its peers (the hub of the star does, so a
	// server can reach a database on another one). It is a switch, not text: the commands it adds
	// to the configuration are the fixed ones in forwardLines, limited to this interface.
	Forward bool `json:"forward,omitempty"`
}

// WGPeer is another server of the network.
type WGPeer struct {
	PublicKey  string   `json:"public_key"`
	AllowedIPs []string `json:"allowed_ips"`         // prefixes inside WGNetwork routed to this peer
	Endpoint   string   `json:"endpoint,omitempty"`  // host:port; ":port" = the host the agent dials the panel at
	Keepalive  int      `json:"keepalive,omitempty"` // seconds between keepalives (0 = off)
}

// Zero reports whether cfg only asks for the public key.
func (c WGConfig) Zero() bool {
	return c.Address == "" && c.ListenPort == 0 && len(c.Peers) == 0 && !c.Forward
}

var wgHostRe = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9.-]{0,251}[A-Za-z0-9])?$`)

// WGKeyOK reports whether k is a WireGuard key: the base64 of exactly 32 bytes.
func WGKeyOK(k string) bool {
	b, err := base64.StdEncoding.DecodeString(k)
	return err == nil && len(b) == 32 && len(k) == 44
}

// Validate checks everything that ends up in the configuration file: addresses inside the private
// network, real keys, host:port endpoints. A newline in any of them would add a line of the
// attacker's choosing (PostUp runs a command), so nothing is written before this passes.
func (c WGConfig) Validate() error {
	if c.Zero() {
		return nil
	}
	p, err := netip.ParsePrefix(c.Address)
	if err != nil || p.Bits() != WGNetwork.Bits() || !WGNetwork.Contains(p.Addr()) {
		return fmt.Errorf("endereço da rede privada inválido: %q", c.Address)
	}
	if b := p.Addr().As4(); b[3] == 0 || b[3] == 255 {
		return fmt.Errorf("endereço da rede privada inválido: %q", c.Address)
	}
	if c.ListenPort < 0 || c.ListenPort > 65535 {
		return errors.New("porta da rede privada inválida")
	}
	if len(c.Peers) > 253 {
		return errors.New("servidores demais na rede privada")
	}
	seen := map[string]bool{}
	var routed []netip.Prefix // two peers must never claim the same address
	for _, peer := range c.Peers {
		if !WGKeyOK(peer.PublicKey) {
			return errors.New("chave pública de servidor inválida")
		}
		if seen[peer.PublicKey] {
			return errors.New("chave pública repetida na rede privada")
		}
		seen[peer.PublicKey] = true
		if len(peer.AllowedIPs) == 0 || len(peer.AllowedIPs) > 254 {
			return errors.New("endereços permitidos inválidos")
		}
		for _, a := range peer.AllowedIPs {
			ap, err := netip.ParsePrefix(a)
			if err != nil || ap != ap.Masked() || ap.Bits() < WGNetwork.Bits() || !WGNetwork.Contains(ap.Addr()) {
				return fmt.Errorf("endereço permitido fora da rede privada: %q", a)
			}
			for _, o := range routed {
				if o.Overlaps(ap) {
					return fmt.Errorf("endereço permitido repetido entre servidores: %q", a)
				}
			}
			routed = append(routed, ap)
		}
		if peer.Keepalive < 0 || peer.Keepalive > 120 {
			return errors.New("intervalo de keepalive inválido")
		}
		if peer.Endpoint != "" {
			if err := endpointOK(peer.Endpoint); err != nil {
				return err
			}
		}
	}
	return nil
}

func endpointOK(ep string) error {
	host, port, err := net.SplitHostPort(ep)
	n, perr := strconv.Atoi(port)
	if err != nil || perr != nil || n < 1 || n > 65535 {
		return fmt.Errorf("endereço de servidor inválido: %q", ep)
	}
	if host == "" {
		return nil // filled in by the agent with the panel's host
	}
	if _, err := netip.ParseAddr(host); err == nil {
		return nil
	}
	if !wgHostRe.MatchString(host) {
		return fmt.Errorf("endereço de servidor inválido: %q", ep)
	}
	return nil
}

// Render writes the wg-quick configuration with the server's private key. Without full it is the
// wg(8) form (no Address), which `wg syncconf` takes to change the peers without dropping the
// tunnels. cfg must be valid.
func (c WGConfig) Render(privateKey string, full bool) string {
	var b strings.Builder
	b.WriteString("# BR Panel: rede privada entre os servidores. Gerado pelo painel; não edite.\n[Interface]\n")
	if full {
		fmt.Fprintf(&b, "Address = %s\n", c.Address)
	}
	fmt.Fprintf(&b, "PrivateKey = %s\n", privateKey)
	if c.ListenPort > 0 {
		fmt.Fprintf(&b, "ListenPort = %d\n", c.ListenPort)
	}
	if full && c.Forward {
		b.WriteString(forwardLines)
	}
	for _, p := range c.Peers {
		fmt.Fprintf(&b, "\n[Peer]\nPublicKey = %s\nAllowedIPs = %s\n", p.PublicKey, strings.Join(p.AllowedIPs, ", "))
		if p.Endpoint != "" {
			fmt.Fprintf(&b, "Endpoint = %s\n", p.Endpoint)
		}
		if p.Keepalive > 0 {
			fmt.Fprintf(&b, "PersistentKeepalive = %d\n", p.Keepalive)
		}
	}
	return b.String()
}

// forwardLines let the hub pass traffic from one peer to another and nothing else: forwarding is
// switched on for this interface only (the kernel looks at the interface a packet arrives on), and
// the FORWARD chain accepts brpanel -> brpanel and drops brpanel -> anywhere else, ahead of the
// rules Docker and ufw keep there. Without iptables nothing is enabled, so a missing firewall never
// turns into an open router. wg-quick expands %i to the interface name.
const forwardLines = "PostUp = command -v iptables >/dev/null 2>&1 && { iptables -w -C FORWARD -i %i -o %i -j ACCEPT 2>/dev/null || " +
	"{ iptables -w -I FORWARD 1 -i %i ! -o %i -j DROP && iptables -w -I FORWARD 1 -i %i -o %i -j ACCEPT; } && " +
	"sysctl -q -w net.ipv4.conf.%i.forwarding=1; } || true\n" +
	"PostDown = command -v iptables >/dev/null 2>&1 && { iptables -w -D FORWARD -i %i -o %i -j ACCEPT; " +
	"iptables -w -D FORWARD -i %i ! -o %i -j DROP; sysctl -q -w net.ipv4.conf.%i.forwarding=0; } || true\n"

// forwardState tells the part of a rendered configuration that only a full restart applies: the
// address and the PostUp/PostDown lines (wg syncconf ignores both).
func forwardState(conf string) string {
	var keep []string
	for l := range strings.SplitSeq(conf, "\n") {
		if strings.HasPrefix(l, "Address = ") || strings.HasPrefix(l, "PostUp = ") || strings.HasPrefix(l, "PostDown = ") {
			keep = append(keep, l)
		}
	}
	return strings.Join(keep, "\n")
}

// WireGuard implements Node on this machine.
func (Local) WireGuard(ctx context.Context, cfg WGConfig) (string, error) {
	return wgSetup{dir: "/etc/wireguard", run: runTool, lookPath: exec.LookPath}.apply(ctx, cfg)
}

// wgSetup is WireGuard with its outside world as fields, so tests run it without root.
type wgSetup struct {
	dir      string
	run      func(ctx context.Context, stdin, name string, args ...string) (string, error)
	lookPath func(string) (string, error)
	osr      func() OSRelease    // nil reads /etc/os-release
	wait     func(time.Duration) // nil sleeps
}

// runTool runs a tool and returns its trimmed standard output. Its error carries the standard
// error only: wg genkey prints the private key on stdout, which must never end up in a message.
func runTool(ctx context.Context, stdin, name string, args ...string) (string, error) {
	c := exec.CommandContext(ctx, name, args...)
	c.Stdin = strings.NewReader(stdin)
	var out, errb bytes.Buffer
	c.Stdout, c.Stderr = &out, &errb
	c.Env = []string{"PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin", "DEBIAN_FRONTEND=noninteractive", "LANG=C"}
	if err := c.Run(); err != nil {
		return "", fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, strings.TrimSpace(errb.String()))
	}
	return strings.TrimSpace(out.String()), nil
}

func (w wgSetup) apply(ctx context.Context, cfg WGConfig) (string, error) {
	if err := cfg.Validate(); err != nil {
		return "", err
	}
	if err := w.ensureTools(ctx); err != nil {
		return "", err
	}
	key, err := w.privateKey(ctx)
	if err != nil {
		return "", err
	}
	pub, err := w.run(ctx, key+"\n", "wg", "pubkey")
	if err != nil {
		return "", err
	}
	if !WGKeyOK(pub) {
		return "", errors.New("o wg devolveu uma chave pública inválida")
	}
	if cfg.Zero() {
		return pub, nil
	}
	conf := cfg.Render(key, true)
	path := filepath.Join(w.dir, WGInterface+".conf")
	old, _ := os.ReadFile(path)
	state, _ := w.run(ctx, "", "systemctl", "is-active", "wg-quick@"+WGInterface)
	active := state == "active"
	if string(old) == conf && active {
		return pub, nil
	}
	if err := writePrivate(path, conf); err != nil {
		return "", err
	}
	if active && forwardState(string(old)) == forwardState(conf) {
		// Only the peers changed: swap them in without dropping the tunnels that stay.
		peers := filepath.Join(w.dir, WGInterface+".peers")
		if err := writePrivate(peers, cfg.Render(key, false)); err != nil {
			return "", err
		}
		_, err := w.run(ctx, "", "wg", "syncconf", WGInterface, peers)
		_ = os.Remove(peers) // holds the private key: never left behind
		return pub, err
	}
	for _, args := range [][]string{{"enable", "wg-quick@" + WGInterface}, {"restart", "wg-quick@" + WGInterface}} {
		if _, err := w.run(ctx, "", "systemctl", args...); err != nil {
			return "", fmt.Errorf("não foi possível ativar a rede privada: %w", err)
		}
	}
	return pub, nil
}

// wgPackages are the WireGuard tools (wg, wg-quick) under each package manager's name; the kernel
// module ships with every kernel since 5.6. The official list: https://www.wireguard.com/install/
var wgPackages = PkgNames{
	Apt:    []string{"wireguard-tools"},
	Dnf:    []string{"wireguard-tools"},
	Zypper: []string{"wireguard-tools"},
	Apk:    []string{"wireguard-tools"},
	Pacman: []string{"wireguard-tools"},
}

// ensureTools installs the WireGuard tools when wg or wg-quick is missing, with the system's own
// package manager (lists refreshed first, the dpkg lock waited for, universe/EPEL turned on when
// the package is not found).
func (w wgSetup) ensureTools(ctx context.Context) error {
	have := func() bool {
		_, e1 := w.lookPath("wg")
		_, e2 := w.lookPath("wg-quick")
		return e1 == nil && e2 == nil
	}
	if have() {
		return nil
	}
	if err := w.pkgs().Install(ctx, wgPackages); err != nil {
		return fmt.Errorf("não foi possível instalar o WireGuard: %w", err)
	}
	if !have() {
		return errors.New("o WireGuard foi instalado, mas wg e wg-quick não estão no PATH")
	}
	return nil
}

// pkgs is the package installer of this setup, through its run and lookPath.
func (w wgSetup) pkgs() SysPkgs {
	osr := w.osr
	if osr == nil {
		osr = ReadOSRelease
	}
	return SysPkgs{
		Log: io.Discard,
		Run: func(ctx context.Context, name string, args ...string) (string, error) {
			return w.run(ctx, "", name, args...)
		},
		LookPath: w.lookPath,
		OS:       osr,
		Wait:     w.wait,
	}
}

// privateKey reads the server's key, creating it the first time. It stays in the 0600 file.
func (w wgSetup) privateKey(ctx context.Context) (string, error) {
	path := filepath.Join(w.dir, WGInterface+".key")
	if b, err := os.ReadFile(path); err == nil {
		if k := strings.TrimSpace(string(b)); WGKeyOK(k) {
			return k, nil
		}
	}
	k, err := w.run(ctx, "", "wg", "genkey")
	if err != nil {
		return "", err
	}
	if !WGKeyOK(k) {
		return "", errors.New("o wg genkey devolveu uma chave inválida")
	}
	return k, writePrivate(path, k+"\n")
}

// writePrivate writes a file only root can read, in a folder only root can enter.
func writePrivate(path, content string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(content), 0o600); err != nil {
		return err
	}
	if err := os.Chmod(tmp, 0o600); err != nil { // an older file kept its mode
		return err
	}
	return os.Rename(tmp, path)
}
