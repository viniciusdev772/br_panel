package docker

import (
	"net"
	"sort"
	"strconv"
	"strings"
)

// WorldPort is a container port the Docker daemon publishes on every interface.
type WorldPort struct {
	Container string // container name
	App       string // panel app (label brpanel.app), "" for a container of someone else
	IP        string
	Port      int // on the host
	Target    int // inside the container
	Proto     string
}

// WorldPorts lists the published ports bound to 0.0.0.0 or ::, from a container list: Docker
// publishes them before the firewall's INPUT chain, so `ufw deny` does not close them. The same
// port bound to both families is listed once.
func WorldPorts(list []ContainerSummary) []WorldPort {
	var out []WorldPort
	seen := map[string]bool{}
	for _, c := range list {
		if c.State != "" && c.State != "running" {
			continue
		}
		for _, p := range c.Ports {
			if p.PublicPort == 0 {
				continue
			}
			if ip := net.ParseIP(p.IP); ip == nil || !ip.IsUnspecified() {
				continue
			}
			key := c.Name() + "|" + p.Type + "|" + strconv.Itoa(p.PublicPort)
			if seen[key] {
				continue
			}
			seen[key] = true
			proto := p.Type
			if proto == "" {
				proto = "tcp"
			}
			out = append(out, WorldPort{Container: c.Name(), App: c.Labels["brpanel.app"], IP: p.IP, Port: p.PublicPort, Target: p.PrivatePort, Proto: proto})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Port != out[j].Port {
			return out[i].Port < out[j].Port
		}
		return strings.Compare(out[i].Proto, out[j].Proto) < 0
	})
	return out
}
