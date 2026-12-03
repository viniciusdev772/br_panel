package node

import (
	"context"
	"fmt"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/viniciusdev772/br_panel/internal/sysinfo"
)

// Read-only routes about the network of a server: which TCP ports already listen (so the panel
// picks free ones on another server as it does here) and the state of its WireGuard tunnels.
const (
	PathPorts    = "/v1/ports"
	PathWGStatus = "/v1/wireguard/status"
)

// PortsReply is the answer of PathPorts: every TCP port in LISTEN state, IPv4 and IPv6.
type PortsReply struct {
	Ports []int `json:"ports"`
}

// PortLister is implemented by the nodes that can list their listening ports (Local and Remote).
type PortLister interface {
	ListeningPorts(ctx context.Context) ([]int, error)
}

// ListeningPorts implements PortLister from /proc/net/tcp{,6}.
func (Local) ListeningPorts(context.Context) ([]int, error) {
	seen := map[int]bool{}
	for _, l := range sysinfo.HostListeners() {
		seen[l.Port] = true
	}
	out := make([]int, 0, len(seen))
	for p := range seen {
		out = append(out, p)
	}
	sort.Ints(out)
	return out, nil
}

// ListeningPorts implements PortLister.
func (r *Remote) ListeningPorts(ctx context.Context) ([]int, error) {
	var rep PortsReply
	if err := r.call(ctx, PathPorts, struct{}{}, &rep); err != nil {
		return nil, err
	}
	return rep.Ports, nil
}

// WGPeerStatus is one peer of the interface as `wg show` reports it. The private key is never read.
type WGPeerStatus struct {
	PublicKey string `json:"public_key"`
	// Handshake is the last completed handshake; the zero time means never.
	Handshake time.Time `json:"handshake,omitzero"`
	RxBytes   uint64    `json:"rx_bytes"`
	TxBytes   uint64    `json:"tx_bytes"`
}

// WGStatus is the state of the brpanel interface. Up is false when it does not exist (yet).
type WGStatus struct {
	Up    bool           `json:"up"`
	Peers []WGPeerStatus `json:"peers,omitempty"`
}

// WGStatuser is implemented by the nodes that can report their WireGuard state.
type WGStatuser interface {
	WGStatus(ctx context.Context) (WGStatus, error)
}

// ParseWGStatus builds the status from the output of `wg show <if> latest-handshakes` and
// `wg show <if> transfer` (lines of tab-separated fields). Lines it cannot read are skipped, and
// anything that is not a WireGuard key is ignored.
func ParseWGStatus(handshakes, transfer string) WGStatus {
	st := WGStatus{Up: true}
	idx := map[string]int{}
	peer := func(key string) *WGPeerStatus {
		i, ok := idx[key]
		if !ok {
			st.Peers = append(st.Peers, WGPeerStatus{PublicKey: key})
			i = len(st.Peers) - 1
			idx[key] = i
		}
		return &st.Peers[i]
	}
	for l := range strings.SplitSeq(handshakes, "\n") {
		f := strings.Fields(l)
		if len(f) != 2 || !WGKeyOK(f[0]) {
			continue
		}
		p := peer(f[0])
		if ts, err := strconv.ParseInt(f[1], 10, 64); err == nil && ts > 0 {
			p.Handshake = time.Unix(ts, 0).UTC()
		}
	}
	for l := range strings.SplitSeq(transfer, "\n") {
		f := strings.Fields(l)
		if len(f) != 3 || !WGKeyOK(f[0]) {
			continue
		}
		p := peer(f[0])
		p.RxBytes, _ = strconv.ParseUint(f[1], 10, 64)
		p.TxBytes, _ = strconv.ParseUint(f[2], 10, 64)
	}
	return st
}

// WGStatus implements WGStatuser with `wg show`.
func (Local) WGStatus(ctx context.Context) (WGStatus, error) {
	return wgStatus(ctx, runTool, exec.LookPath)
}

func wgStatus(ctx context.Context, run func(ctx context.Context, stdin, name string, args ...string) (string, error), lookPath func(string) (string, error)) (WGStatus, error) {
	if _, err := lookPath("wg"); err != nil {
		return WGStatus{}, nil
	}
	hs, err := run(ctx, "", "wg", "show", WGInterface, "latest-handshakes")
	if err != nil {
		if strings.Contains(err.Error(), "No such device") || strings.Contains(err.Error(), "Unable to access interface") {
			return WGStatus{}, nil // the interface is not up (yet)
		}
		return WGStatus{}, fmt.Errorf("wg show: %w", err)
	}
	tr, _ := run(ctx, "", "wg", "show", WGInterface, "transfer")
	return ParseWGStatus(hs, tr), nil
}

// WGStatus implements WGStatuser.
func (r *Remote) WGStatus(ctx context.Context) (WGStatus, error) {
	var st WGStatus
	err := r.call(ctx, PathWGStatus, struct{}{}, &st)
	return st, err
}

// Firewall implements Firewaller.
func (r *Remote) Firewall(ctx context.Context, p FWPolicy) (FWReply, error) {
	var rep FWReply
	if err := r.call(ctx, PathFirewall, p, &rep); err != nil {
		return FWReply{}, err
	}
	if rep.Err != "" {
		return rep, fmt.Errorf("%s", rep.Err)
	}
	return rep, nil
}
