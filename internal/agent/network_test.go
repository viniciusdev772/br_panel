package agent

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/viniciusdev772/br_panel/internal/node"
)

// netFake is a server whose firewall, ports and tunnels are canned.
type netFake struct {
	recorder
	mu2   sync.Mutex
	fw    []node.FWPolicy
	ports []int
}

func (n *netFake) Firewall(_ context.Context, p node.FWPolicy) (node.FWReply, error) {
	n.mu2.Lock()
	n.fw = append(n.fw, p)
	n.mu2.Unlock()
	return node.FWReply{Backend: "nft", UFW: true}, nil
}
func (n *netFake) ListeningPorts(context.Context) ([]int, error) { return n.ports, nil }
func (n *netFake) WGStatus(context.Context) (node.WGStatus, error) {
	return node.WGStatus{Up: true, Peers: []node.WGPeerStatus{{PublicKey: strings.Repeat("A", 44), Handshake: time.Unix(1700000000, 0).UTC(), RxBytes: 5}}}, nil
}

func TestNetworkRoutes(t *testing.T) {
	f := &netFake{ports: []int{22, 3001, 8080}}
	r := pipeRemote(t, Handler(f, Policy{Roots: []string{t.TempDir()}}))
	ctx := context.Background()

	ports, err := r.ListeningPorts(ctx)
	if err != nil || len(ports) != 3 || ports[1] != 3001 {
		t.Fatalf("portas: %v %v", ports, err)
	}
	st, err := r.WGStatus(ctx)
	if err != nil || !st.Up || len(st.Peers) != 1 || st.Peers[0].Handshake.Unix() != 1700000000 || st.Peers[0].RxBytes != 5 {
		t.Fatalf("estado: %+v %v", st, err)
	}
	rep, err := r.Firewall(ctx, node.FWPolicy{WGPort: 51820, Ports: []int{3001, 5432}, DockerPorts: []int{8080}})
	if err != nil || rep.Backend != "nft" || !rep.UFW {
		t.Fatalf("firewall: %+v %v", rep, err)
	}
	if len(f.fw) != 1 || f.fw[0].WGPort != 51820 || len(f.fw[0].Ports) != 2 {
		t.Fatalf("o agente recebeu: %+v", f.fw)
	}
}

// The firewall route takes numbers only: anything else is refused before the node sees it.
func TestFirewallRouteRejectsMaliciousBodies(t *testing.T) {
	f := &netFake{}
	srv := httptest.NewServer(Handler(f, Policy{Roots: []string{t.TempDir()}}))
	t.Cleanup(srv.Close)
	for name, body := range map[string]string{
		"texto no lugar da porta":  `{"ports":["22; nft flush ruleset"]}`,
		"porta fora da faixa":      `{"ports":[0]}`,
		"porta enorme":             `{"docker_ports":[65536]}`,
		"udp negativa":             `{"wg_port":-1}`,
		"campo desconhecido":       `{"ports":[1],"extra":"iifname \"x\" drop"}`,
		"interface livre":          `{"iface":"eth0; reboot","ports":[1]}`,
		"json quebrado":            `{"ports":`,
		"lista maior que o limite": `{"ports":[` + strings.Repeat("1,", 5000) + `1]}`,
		"número como texto enorme": `{"wg_port":"99999999999999999999"}`,
	} {
		resp, err := http.Post(srv.URL+node.PathFirewall, "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode == http.StatusOK {
			t.Errorf("%s: aceito", name)
		}
	}
	if len(f.fw) != 0 {
		t.Errorf("o nó recebeu política inválida: %+v", f.fw)
	}
	if resp, err := http.Get(srv.URL + node.PathFirewall); err == nil {
		resp.Body.Close()
		if resp.StatusCode == http.StatusOK {
			t.Error("GET aceito")
		}
	}
}
