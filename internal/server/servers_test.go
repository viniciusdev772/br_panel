package server

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/viniciusdev772/br_panel/internal/agent"
	"github.com/viniciusdev772/br_panel/internal/node"
)

func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

func servers(t *testing.T, h http.Handler, c *http.Cookie) serversResponse {
	t.Helper()
	w := doJSON(h, "GET", "/api/v1/servers", nil, "", c)
	if w.Code != http.StatusOK {
		t.Fatalf("servidores: %d %s", w.Code, w.Body.String())
	}
	var out serversResponse
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestServersInviteJoinAndRemove(t *testing.T) {
	s, h := newTestServer(t)
	c := setup(t, s, h, nil)
	csrf := sessionOf(t, h, c).CSRF
	set := s.settings()
	set.ClusterPort = strconv.Itoa(freePort(t))
	set.PublicIP = "127.0.0.1"
	set.UnitDir = t.TempDir()
	if err := s.applySettings(set); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s.runCtx = ctx

	// Only this server, and no listener yet.
	if l := servers(t, h, c); len(l.Servers) != 1 || !l.Servers[0].Local || l.Servers[0].Host == nil {
		t.Fatalf("antes do convite: %+v", l)
	}

	// Protected like every action.
	if w := doJSON(h, "POST", "/servers/invite", url.Values{"name": {"srv2"}}, ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("sem sessão: %d", w.Code)
	}
	if w := doJSON(h, "POST", "/servers/invite", url.Values{"name": {"srv2"}}, "errado", c); w.Code != http.StatusForbidden {
		t.Fatalf("sem CSRF: %d", w.Code)
	}
	for _, bad := range []string{"local", "X", "a b", "srv2;rm"} {
		if w := doJSON(h, "POST", "/servers/invite", url.Values{"name": {bad}}, csrf, c); w.Code != http.StatusUnprocessableEntity {
			t.Errorf("nome %q deveria ser recusado: %d", bad, w.Code)
		}
	}

	w := doJSON(h, "POST", "/servers/invite", url.Values{"name": {"srv2"}}, csrf, c)
	var inv inviteResult
	if err := json.Unmarshal(w.Body.Bytes(), &inv); err != nil || !inv.OK {
		t.Fatalf("convite: %d %s", w.Code, w.Body.String())
	}
	m := regexp.MustCompile(`--pinnedpubkey '([^']+)' https://([^/]+)/agent/install.sh \| sudo sh -s -- (brj_[0-9a-f]{64})$`).FindStringSubmatch(inv.Command)
	if m == nil {
		t.Fatalf("comando: %s", inv.Command)
	}
	pin, addr, token := m[1], m[2], m[3]
	if l := servers(t, h, c); len(l.Pending) != 1 || l.Pending[0] != "srv2" {
		t.Fatalf("convite pendente: %+v", l.Pending)
	}

	// A real agent joins with the command's pin and token and opens its tunnel.
	dir := t.TempDir()
	if _, err := agent.Join(ctx, dir, addr, pin, token, node.Hello{OS: "linux", Arch: "amd64"}); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		done <- agent.Run(ctx, dir, func(cfg agent.Config) http.Handler {
			return agent.Handler(node.Local{}, agent.Policy{Roots: cfg.Roots, Hello: node.Hello{Name: cfg.Name, Version: "teste"}})
		})
	}()
	deadline := time.Now().Add(10 * time.Second)
	var l serversResponse
	for {
		l = servers(t, h, c)
		if len(l.Servers) == 2 && l.Servers[1].Online {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("o servidor não ficou online: %+v", l)
		}
		time.Sleep(100 * time.Millisecond)
	}
	if srv := l.Servers[1]; srv.Name != "srv2" || srv.Host == nil || srv.Host.CPUs == 0 || len(l.Pending) != 0 {
		t.Fatalf("servidor ligado: %+v", l)
	}

	// The heartbeat's round trip shows up as the tunnel's latency; the network is a star by default.
	for l.Servers[1].LatencyMS == 0 {
		if time.Now().After(deadline) {
			t.Fatalf("sem latência do heartbeat: %+v", l.Servers[1])
		}
		time.Sleep(100 * time.Millisecond)
		l = servers(t, h, c)
	}
	if l.Mode != "star" {
		t.Fatalf("modo da rede: %q", l.Mode)
	}

	// Removing it closes the tunnel and the agent stops, saying why.
	w = doJSON(h, "POST", "/servers/srv2/delete", url.Values{}, csrf, c)
	if res := decodeResult(t, w); !res.OK || !strings.Contains(res.Message, "removido") {
		t.Fatalf("remover: %d %+v", w.Code, res)
	}
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "removido") {
			t.Fatalf("agente: %v", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("o agente não parou depois da remoção")
	}
	if l := servers(t, h, c); len(l.Servers) != 1 {
		t.Fatalf("depois de remover: %+v", l)
	}
}
