package deploy

import (
	"fmt"
	"io"

	"github.com/viniciusdev772/br_panel/internal/docker"
	"github.com/viniciusdev772/br_panel/internal/store"
)

// publishBindings are the raw TCP/UDP bindings of instance k. A fixed host port can belong to
// one container only, so just the first instance gets them (the form refuses more than one
// instance for an app that publishes ports).
func publishBindings(a store.App, k int) []docker.PortBinding {
	if k != 0 {
		return nil
	}
	var out []docker.PortBinding
	for _, p := range a.Docker.Publish {
		out = append(out, docker.PortBinding{
			HostIP: p.IP(), Public: p.Public(), HostPort: p.Host, ContainerPort: p.Container, Proto: p.Protocol(),
		})
	}
	return out
}

// publishBindingsFor is publishBindings for the server the app runs on. On another server a port
// that is not public (the default) is bound to that server's address in the private network, not
// to loopback: the panel's server and the apps of other servers reach it there and the internet
// does not. Without that address yet (the server is not in the private network) it stays on
// loopback. The public option (0.0.0.0) is the same everywhere.
func (d *Deployer) publishBindingsFor(a store.App, k int) []docker.PortBinding {
	out := publishBindings(a, k)
	if !a.Remote() {
		return out
	}
	ip, err := d.wgIP(a)
	if err != nil {
		return out
	}
	for i := range out {
		if !out[i].Public && out[i].HostIP == "127.0.0.1" {
			out[i].HostIP = ip
		}
	}
	return out
}

// logPublishFor is logPublish with the right words for a server in the private network.
func (d *Deployer) logPublishFor(log io.Writer, a store.App) {
	if !a.Remote() {
		logPublish(log, a)
		return
	}
	ip, err := d.wgIP(a)
	for _, p := range a.Docker.Publish {
		switch {
		case p.Public():
			fmt.Fprintf(log, "AVISO: a porta %d/%s de %s fica aberta para o mundo (0.0.0.0). O Docker publica antes do firewall: `ufw deny %d` não a protege; use a cadeia DOCKER-USER ou publique só na rede privada.\n", p.Host, p.Protocol(), a.Node, p.Host)
		case err == nil:
			fmt.Fprintf(log, "porta %d/%s publicada só na rede privada de %s (%s:%d)\n", p.Host, p.Protocol(), a.Node, ip, p.Host)
		default:
			fmt.Fprintf(log, "porta %d/%s publicada só em 127.0.0.1 de %s (o servidor ainda não está na rede privada)\n", p.Host, p.Protocol(), a.Node)
		}
	}
}

// composePublish converts the app's opt-in list for the compose sanitizer.
func composePublish(a store.App) []docker.PublishedPort {
	var out []docker.PublishedPort
	for _, p := range a.Docker.Publish {
		out = append(out, docker.PublishedPort{HostIP: p.IP(), Host: p.Host, Container: p.Container, Proto: p.Protocol()})
	}
	return out
}

// logPublish tells, in the deploy log, which raw ports the app exposes and, for the public ones,
// that Docker publishes them before the firewall sees the traffic.
func logPublish(log io.Writer, a store.App) {
	for _, p := range a.Docker.Publish {
		if p.Public() {
			fmt.Fprintf(log, "AVISO: a porta %d/%s fica aberta para o mundo (0.0.0.0). O Docker publica antes do UFW: `ufw deny %d` não a protege; use uma regra na cadeia DOCKER-USER ou publique só em 127.0.0.1.\n", p.Host, p.Protocol(), p.Host)
		} else {
			fmt.Fprintf(log, "porta %d/%s publicada só em 127.0.0.1 (use um encaminhador para alcançá-la de fora)\n", p.Host, p.Protocol())
		}
	}
}

// publishConflict explains why the host ports an app publishes cannot be used: taken by another
// app (its instance ports or its own published ports), by a database, or inside the app's own
// loopback range. "" when free. Ports already listening are not probed: they may be this app's.
func (d *Deployer) publishConflict(a store.App) string {
	for _, p := range a.Docker.Publish {
		if a.CoversPort(p.Host) {
			return fmt.Sprintf("a porta publicada %d cai entre as portas das instâncias do próprio app (%d a %d)", p.Host, a.Port, a.Port+a.Slots()-1)
		}
		for _, o := range d.Store.List() {
			if o.Name == a.Name || o.Node != a.Node {
				continue
			}
			if o.CoversPort(p.Host) {
				return fmt.Sprintf("a porta publicada %d é usada pelo app %q", p.Host, o.Name)
			}
			for _, q := range o.Docker.Publish {
				if q.Host == p.Host && q.Protocol() == p.Protocol() {
					return fmt.Sprintf("a porta publicada %d/%s já é publicada pelo app %q", p.Host, p.Protocol(), o.Name)
				}
			}
		}
		for _, db := range d.Store.ListDatabases() {
			if db.Node == a.Node && db.Port == p.Host {
				return fmt.Sprintf("a porta publicada %d é do banco %q", p.Host, db.Name)
			}
		}
	}
	// And the reverse: this app's own range must not run over a port another app publishes.
	for _, o := range d.Store.List() {
		if o.Name == a.Name || o.Node != a.Node {
			continue
		}
		for _, q := range o.Docker.Publish {
			if a.Port > 0 && a.CoversPort(q.Host) {
				return fmt.Sprintf("a porta %d, publicada pelo app %q, cai entre as portas das instâncias (%d a %d)", q.Host, o.Name, a.Port, a.Port+a.Slots()-1)
			}
		}
	}
	return ""
}
