package deploy

import (
	"context"
	"net"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/viniciusdev772/br_panel/internal/agent"
	"github.com/viniciusdev772/br_panel/internal/node"
)

// listeningFake is a server whose listening ports the test chooses.
type listeningFake struct {
	node.Local
	ports []int
}

func (l listeningFake) ListeningPorts(context.Context) ([]int, error) { return l.ports, nil }

// Automatic ports on another server skip what already listens there, as they do on this one.
func TestPickPortSkipsRemoteListeners(t *testing.T) {
	d, _, _, _ := remoteDeployer(t)
	portBusy = func(int) bool { return false }
	t.Cleanup(func() { portBusy = listenBusy })
	fake := listeningFake{ports: []int{firstAutoPort, firstAutoPort + 1, firstAutoPort + 3}}
	hs := httptest.NewServer(agent.Handler(fake, agent.Policy{Roots: []string{t.TempDir()}}))
	t.Cleanup(hs.Close)
	addr := strings.TrimPrefix(hs.URL, "http://")
	d.Servers = func(name string) node.Node {
		return node.NewRemote(name, func(ctx context.Context) (net.Conn, error) {
			var dl net.Dialer
			return dl.DialContext(ctx, "tcp", addr)
		})
	}
	if p := d.PickPortRangeOn("srv2", "", 1); p != firstAutoPort+2 {
		t.Errorf("uma porta: %d, quero %d", p, firstAutoPort+2)
	}
	if p := d.PickPortRangeOn("srv2", "", 2); p != firstAutoPort+4 {
		t.Errorf("duas portas seguidas: %d, quero %d", p, firstAutoPort+4)
	}
	// This server is judged by its own sockets, not by the other server's list.
	if p := d.PickPortRangeOn("", "", 1); p != firstAutoPort {
		t.Errorf("neste servidor: %d", p)
	}
	// An agent that cannot answer leaves the choice to the panel's own records.
	d.Servers = func(string) node.Node { return nil }
	if p := d.PickPortRangeOn("srv2", "", 1); p != firstAutoPort {
		t.Errorf("sem resposta do servidor: %d", p)
	}
}
