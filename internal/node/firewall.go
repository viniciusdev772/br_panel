package node

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// The panel keeps a small firewall policy on every server of the private network (docs/adr/0010):
// the WireGuard UDP port is open, and on the brpanel interface only the ports of the apps and
// databases of that server are. The policy is data (numbers), never text: the rules are rendered
// here from fixed templates, so nothing a request carries can become a rule of its own.
//
// Two promises hold for every rendering: nothing is ever dropped except traffic that arrives on the
// brpanel interface, and SSH (tcp 22) is accepted before anything else, so a wrong list can cut a
// server off the private network but never lock the admin out of the machine.

// PathFirewall applies a policy (a POST with an FWPolicy body, answered with an FWReply).
const PathFirewall = "/v1/firewall"

// FWTable is the nftables table (and the stem of the iptables chains) the panel owns.
const FWTable = "brpanel"

const (
	maxFWPorts = 4096
	fwSSHPort  = 22
)

// FWPolicy is what the panel wants open on one server.
type FWPolicy struct {
	// WGPort is the WireGuard UDP port to accept from anywhere (0 = none).
	WGPort int `json:"wg_port,omitempty"`
	// Ports are the TCP ports the other servers may reach on the brpanel interface (apps and
	// databases of this server).
	Ports []int `json:"ports,omitempty"`
	// DockerPorts are the TCP ports published by containers on this server. Docker publishes them
	// through NAT, which skips the INPUT chain (and ufw), so they get their own rule in the forward
	// path (DOCKER-USER with iptables).
	DockerPorts []int `json:"docker_ports,omitempty"`
}

// FWReply is the answer of PathFirewall and the result of Firewall.
type FWReply struct {
	// Backend is what applied the rules: "nft", "iptables" or "none" (nothing available).
	Backend string `json:"backend"`
	// UFW reports that ufw is active and the same ports were added to it.
	UFW bool `json:"ufw,omitempty"`
	// Warning is a message for the admin (Portuguese) when something could not be done.
	Warning string `json:"warning,omitempty"`
	Err     string `json:"err,omitempty"`
}

// Firewaller is implemented by the nodes that can apply a policy (Local and Remote); a separate
// interface so fakes of Node keep compiling.
type Firewaller interface {
	Firewall(ctx context.Context, p FWPolicy) (FWReply, error)
}

func portsOK(what string, ports []int) error {
	if len(ports) > maxFWPorts {
		return fmt.Errorf("%s demais no firewall", what)
	}
	for _, p := range ports {
		if p < 1 || p > 65535 {
			return fmt.Errorf("porta inválida no firewall: %d", p)
		}
	}
	return nil
}

// Validate checks every number; the rest of the rule text is fixed.
func (p FWPolicy) Validate() error {
	if p.WGPort < 0 || p.WGPort > 65535 {
		return fmt.Errorf("porta da rede privada inválida: %d", p.WGPort)
	}
	if err := portsOK("portas", p.Ports); err != nil {
		return err
	}
	return portsOK("portas do Docker", p.DockerPorts)
}

// Normalize sorts and de-duplicates the port lists.
func (p FWPolicy) Normalize() FWPolicy {
	norm := func(in []int) []int {
		out := slices.Clone(in)
		sort.Ints(out)
		return slices.Compact(out)
	}
	p.Ports, p.DockerPorts = norm(p.Ports), norm(p.DockerPorts)
	return p
}

func joinInts(ports []int, sep string) string {
	s := make([]string, len(ports))
	for i, p := range ports {
		s[i] = strconv.Itoa(p)
	}
	return strings.Join(s, sep)
}

// RenderNFT writes the nftables ruleset: one atomic transaction that replaces the table. p must be
// valid and normalized. An empty set is a syntax error in nft, so a rule with no ports is left out.
func (p FWPolicy) RenderNFT() string {
	var b strings.Builder
	w := func(format string, a ...any) { fmt.Fprintf(&b, format+"\n", a...) }
	w("# BR Panel: firewall das portas da rede privada. Gerado pelo painel; não edite.")
	w("add table inet %s", FWTable)
	w("delete table inet %s", FWTable)
	w("table inet %s {", FWTable)
	w("\tchain input {")
	w("\t\ttype filter hook input priority -10; policy accept;")
	w("\t\ttcp dport %d accept", fwSSHPort)
	if p.WGPort > 0 {
		w("\t\tudp dport %d accept", p.WGPort)
	}
	w("\t\tiifname %q ct state established,related accept", WGInterface)
	w("\t\tiifname %q meta l4proto { icmp, ipv6-icmp } accept", WGInterface)
	if len(p.Ports) > 0 {
		w("\t\tiifname %q tcp dport { %s } accept", WGInterface, joinInts(p.Ports, ", "))
	}
	w("\t\tiifname %q drop", WGInterface)
	w("\t}")
	w("\tchain forward {")
	w("\t\ttype filter hook forward priority -10; policy accept;")
	w("\t\tiifname %q oifname %q accept", WGInterface, WGInterface)
	w("\t\tiifname %q ct state established,related accept", WGInterface)
	if len(p.DockerPorts) > 0 {
		w("\t\tiifname %q ct status dnat ct original proto-dst { %s } accept", WGInterface, joinInts(p.DockerPorts, ", "))
	}
	w("\t\tiifname %q ct status dnat drop", WGInterface)
	w("\t}")
	w("}")
	return b.String()
}

// Chains of the iptables fallback.
const (
	ipChainIn  = "BRPANEL-IN"
	ipChainFwd = "BRPANEL-FWD"
)

// RenderIPTables writes the input of iptables-restore --noflush for the fallback backend: two
// chains of our own that the caller hooks into INPUT and DOCKER-USER.
func (p FWPolicy) RenderIPTables() string {
	var b strings.Builder
	w := func(format string, a ...any) { fmt.Fprintf(&b, format+"\n", a...) }
	w("*filter")
	w(":%s - [0:0]", ipChainIn)
	w(":%s - [0:0]", ipChainFwd)
	w("-F %s", ipChainIn)
	w("-F %s", ipChainFwd)
	w("-A %s -p tcp --dport %d -j ACCEPT", ipChainIn, fwSSHPort)
	if p.WGPort > 0 {
		w("-A %s -p udp --dport %d -j ACCEPT", ipChainIn, p.WGPort)
	}
	w("-A %s ! -i %s -j RETURN", ipChainIn, WGInterface)
	w("-A %s -m conntrack --ctstate ESTABLISHED,RELATED -j ACCEPT", ipChainIn)
	w("-A %s -p icmp -j ACCEPT", ipChainIn)
	for _, port := range p.Ports {
		w("-A %s -p tcp --dport %d -j ACCEPT", ipChainIn, port)
	}
	w("-A %s -j DROP", ipChainIn)
	w("-A %s ! -i %s -j RETURN", ipChainFwd, WGInterface)
	w("-A %s -o %s -j RETURN", ipChainFwd, WGInterface)
	w("-A %s -m conntrack --ctstate ESTABLISHED,RELATED -j RETURN", ipChainFwd)
	for _, port := range p.DockerPorts {
		w("-A %s -p tcp -m conntrack --ctstate DNAT --ctorigdstport %d -j RETURN", ipChainFwd, port)
	}
	w("-A %s -m conntrack --ctstate DNAT -j DROP", ipChainFwd)
	w("COMMIT")
	return b.String()
}

// UFWCommands lists the ufw invocations that make an active ufw accept the policy's ports on the
// brpanel interface (ufw has its own INPUT chain, which the nft table cannot override), after
// removing the ones of prev that are gone. It only ever adds allow rules and deletes the ones the
// panel itself added: no deny, no enable, no reset, never port 22.
func UFWCommands(p, prev FWPolicy) [][]string {
	var out [][]string
	allowTCP := func(port int) []string {
		return []string{"allow", "in", "on", WGInterface, "to", "any", "port", strconv.Itoa(port), "proto", "tcp"}
	}
	allowUDP := func(port int) []string {
		return []string{"allow", "in", "to", "any", "port", strconv.Itoa(port), "proto", "udp"}
	}
	del := func(args []string) []string { return append([]string{"--force", "delete"}, args...) }
	for _, port := range prev.Ports {
		if !slices.Contains(p.Ports, port) && port != fwSSHPort {
			out = append(out, del(allowTCP(port)))
		}
	}
	if prev.WGPort > 0 && prev.WGPort != p.WGPort {
		out = append(out, del(allowUDP(prev.WGPort)))
	}
	for _, port := range p.Ports {
		if port != fwSSHPort {
			out = append(out, append(allowTCP(port), "comment", FWTable))
		}
	}
	if p.WGPort > 0 {
		out = append(out, append(allowUDP(p.WGPort), "comment", FWTable))
	}
	return out
}

// Firewall implements Firewaller on this machine.
func (Local) Firewall(ctx context.Context, p FWPolicy) (FWReply, error) {
	return fwSetup{dir: "/etc/wireguard", run: runTool, lookPath: exec.LookPath}.apply(ctx, p)
}

// fwSetup is Firewall with its outside world as fields, so tests run it without root.
type fwSetup struct {
	dir      string
	run      func(ctx context.Context, stdin, name string, args ...string) (string, error)
	lookPath func(string) (string, error)
}

func (f fwSetup) has(name string) bool { _, err := f.lookPath(name); return err == nil }

func (f fwSetup) apply(ctx context.Context, p FWPolicy) (FWReply, error) {
	if err := p.Validate(); err != nil {
		return FWReply{}, err
	}
	p = p.Normalize()
	statePath := filepath.Join(f.dir, "brpanel.firewall.json")
	var prev FWPolicy
	if b, err := os.ReadFile(statePath); err == nil {
		_ = json.Unmarshal(b, &prev) // an unreadable state only means stale ufw rules stay
	}
	var rep FWReply
	switch {
	case f.has("nft"):
		if _, err := f.run(ctx, p.RenderNFT(), "nft", "-c", "-f", "-"); err != nil {
			return FWReply{}, fmt.Errorf("o nft recusou as regras: %w", err)
		}
		if _, err := f.run(ctx, p.RenderNFT(), "nft", "-f", "-"); err != nil {
			return FWReply{}, fmt.Errorf("não foi possível aplicar o firewall: %w", err)
		}
		rep.Backend = "nft"
	case f.has("iptables") && f.has("iptables-restore"):
		if err := f.applyIPTables(ctx, p); err != nil {
			return FWReply{}, err
		}
		rep.Backend = "iptables"
	default:
		rep.Backend = "none"
		rep.Warning = "Este servidor não tem nft nem iptables: o firewall do painel não foi aplicado. As portas das apps ficam como estão."
	}
	if f.has("ufw") {
		if st, err := f.run(ctx, "", "ufw", "status"); err == nil && strings.HasPrefix(strings.TrimSpace(st), "Status: active") {
			for _, args := range UFWCommands(p, prev) {
				if _, err := f.run(ctx, "", "ufw", args...); err != nil && args[0] != "--force" {
					return rep, fmt.Errorf("ufw: %w", err)
				}
			}
			rep.UFW = true
		}
	}
	if b, err := json.Marshal(p); err == nil {
		_ = writePrivate(statePath, string(b)+"\n") // only to clean up ufw rules next time
	}
	return rep, nil
}

func (f fwSetup) applyIPTables(ctx context.Context, p FWPolicy) error {
	if _, err := f.run(ctx, p.RenderIPTables(), "iptables-restore", "--noflush", "-w"); err != nil {
		return fmt.Errorf("não foi possível aplicar o firewall (iptables): %w", err)
	}
	ensure := func(chain, hook string) error {
		if _, err := f.run(ctx, "", "iptables", "-w", "-C", hook, "-j", chain); err == nil {
			return nil
		}
		_, err := f.run(ctx, "", "iptables", "-w", "-I", hook, "1", "-j", chain)
		return err
	}
	if err := ensure(ipChainIn, "INPUT"); err != nil {
		return err
	}
	if _, err := f.run(ctx, "", "iptables", "-w", "-S", "DOCKER-USER"); err == nil { // the chain exists with Docker
		return ensure(ipChainFwd, "DOCKER-USER")
	}
	return nil
}
