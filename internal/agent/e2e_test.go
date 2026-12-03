package agent

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/viniciusdev772/br_panel/internal/cluster"
	"github.com/viniciusdev772/br_panel/internal/node"
)

// fakeReg is the panel's database for the hub.
type fakeReg struct {
	mu      sync.Mutex
	invites map[string]string // hash → name
	nodes   map[string]string // fp → name
	seen    map[string]node.Hello
	fails   int
}

func (r *fakeReg) RedeemInvite(hash string) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	n, ok := r.invites[hash]
	if !ok {
		return "", errors.New("convite inválido")
	}
	delete(r.invites, hash)
	return n, nil
}
func (r *fakeReg) Joined(name, fp, ip string, h node.Hello) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for k, v := range r.nodes {
		if v == name {
			delete(r.nodes, k)
		}
	}
	r.nodes[fp] = name
	return nil
}
func (r *fakeReg) Known(fp string) (string, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	n, ok := r.nodes[fp]
	return n, ok
}
func (r *fakeReg) Seen(name, ip string, h node.Hello) {
	r.mu.Lock()
	r.seen[name] = h
	r.mu.Unlock()
}
func (r *fakeReg) forget(name string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for k, v := range r.nodes {
		if v == name {
			delete(r.nodes, k)
		}
	}
}

func startHub(t *testing.T, onConnect ...func(string)) (*cluster.Hub, *fakeReg, string) {
	t.Helper()
	id, err := cluster.LoadOrCreate(filepath.Join(t.TempDir(), "cluster"))
	if err != nil {
		t.Fatal(err)
	}
	reg := &fakeReg{invites: map[string]string{}, nodes: map[string]string{}, seen: map[string]node.Hello{}}
	root := t.TempDir()
	hub := &cluster.Hub{ID: id, Reg: reg, Roots: []string{root}, Fail: func(string) { reg.mu.Lock(); reg.fails++; reg.mu.Unlock() }}
	if len(onConnect) > 0 {
		hub.OnConnect = onConnect[0]
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go hub.Serve(ctx, ln)
	return hub, reg, ln.Addr().String()
}

func invite(reg *fakeReg, name string) string {
	tok := "brj_" + strings.Repeat("ab", 32)
	if name != "srv2" {
		tok = "brj_" + strings.Repeat("cd", 32)
	}
	reg.mu.Lock()
	reg.invites[cluster.TokenHash(tok)] = name
	reg.mu.Unlock()
	return tok
}

func TestJoinTunnelAndRemoval(t *testing.T) {
	connected := make(chan string, 4)
	hub, reg, addr := startHub(t, func(n string) { connected <- n })
	tok := invite(reg, "srv2")
	dir := t.TempDir()

	// A wrong pin never reaches the panel with the token.
	if _, err := Join(context.Background(), dir, addr, "sha256//AAAA", tok, node.Hello{}); err == nil || !strings.Contains(err.Error(), "não confere") {
		t.Fatalf("pin errado: %v", err)
	}
	if _, err := Join(context.Background(), dir, addr, hub.ID.Pin(), "brj_"+strings.Repeat("00", 32), node.Hello{}); err == nil {
		t.Fatal("convite inexistente deveria falhar")
	}
	cfg, err := Join(context.Background(), dir, addr, hub.ID.Pin(), tok, node.Hello{OS: "linux", Arch: "amd64"})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Name != "srv2" || len(cfg.Roots) != 1 {
		t.Fatalf("config: %+v", cfg)
	}
	if st, err := os.Stat(filepath.Join(dir, "agent.key")); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("chave do agente: %v %v", st, err)
	}
	if _, err := Join(context.Background(), t.TempDir(), addr, hub.ID.Pin(), tok, node.Hello{}); err == nil {
		t.Fatal("o mesmo convite não pode servir duas vezes")
	}
	if reg.fails < 2 {
		t.Fatalf("convites recusados deveriam contar no bloqueio: %d", reg.fails)
	}

	// The agent serves this test's folder through the tunnel.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- Run(ctx, dir, func(c Config) http.Handler {
			return Handler(node.Local{}, Policy{Roots: c.Roots, Hello: node.Hello{Name: c.Name, Version: "teste"}})
		})
	}()
	deadline := time.Now().Add(10 * time.Second)
	for !hub.Online("srv2") {
		if time.Now().After(deadline) {
			t.Fatal("o agente não abriu o túnel")
		}
		time.Sleep(50 * time.Millisecond)
	}
	select { // the panel hears about every tunnel that opens (it sets up WireGuard then)
	case n := <-connected:
		if n != "srv2" {
			t.Fatalf("OnConnect: %q", n)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("OnConnect não foi chamado")
	}
	srv := hub.Node("srv2")
	file := filepath.Join(cfg.Roots[0], "env", "site.env")
	if err := srv.WriteFile(file, []byte("PORT=3000\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(file); err != nil || string(b) != "PORT=3000\n" {
		t.Fatalf("arquivo escrito pelo túnel: %q %v", b, err)
	}
	if h, err := srv.(*node.Remote).Hello(context.Background()); err != nil || h.Name != "srv2" {
		t.Fatalf("hello: %+v %v", h, err)
	}
	if err := srv.WriteFile("/etc/brpanel-teste", []byte("x"), 0o600); err == nil {
		t.Fatal("o agente deveria recusar caminho fora das pastas do painel")
	}

	// Removing the server: its tunnel closes and the certificate no longer opens a new one.
	reg.forget("srv2")
	hub.Disconnect("srv2")
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "removido") {
			t.Fatalf("o agente deveria parar dizendo que foi removido: %v", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("o agente não percebeu a remoção")
	}
	if srv.UnitsState([]string{"brpanel-site.service"}) != "unknown" {
		t.Fatal("servidor sem túnel tem estado desconhecido")
	}
}

func TestTunnelNeedsCertificate(t *testing.T) {
	hub, _, addr := startHub(t)
	conn, err := (&net.Dialer{}).Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	tc := pinned(hub.ID.Pin())
	c := tlsClient(conn, tc)
	if _, err := c.Write([]byte("GET /tunnel HTTP/1.1\r\nHost: x\r\nConnection: Upgrade\r\nUpgrade: " + cluster.TunnelProto + "\r\n\r\n")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 64)
	n, _ := c.Read(buf)
	if !strings.Contains(string(buf[:n]), "401") {
		t.Fatalf("túnel sem certificado deveria ser recusado: %q", buf[:n])
	}
}
