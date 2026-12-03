package node

import (
	"context"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func key(b byte) string {
	return base64.StdEncoding.EncodeToString([]byte(strings.Repeat(string(rune('A'+b)), 32)))
}

func TestWGConfigValidate(t *testing.T) {
	good := WGConfig{Address: "10.77.0.2/24", Peers: []WGPeer{{PublicKey: key(1), AllowedIPs: []string{"10.77.0.0/24"}, Endpoint: "192.0.2.10:51820", Keepalive: 25}}}
	if err := good.Validate(); err != nil {
		t.Fatalf("configuração válida recusada: %v", err)
	}
	if err := (WGConfig{}).Validate(); err != nil {
		t.Fatalf("pedido só da chave recusado: %v", err)
	}
	mut := func(f func(*WGConfig)) WGConfig {
		c := good
		c.Peers = append([]WGPeer(nil), good.Peers...)
		f(&c)
		return c
	}
	bad := map[string]WGConfig{
		"endereço fora da rede":   mut(func(c *WGConfig) { c.Address = "10.78.0.2/24" }),
		"endereço público":        mut(func(c *WGConfig) { c.Address = "203.0.113.5/24" }),
		"máscara larga":           mut(func(c *WGConfig) { c.Address = "10.77.0.2/8" }),
		"endereço de rede":        mut(func(c *WGConfig) { c.Address = "10.77.0.0/24" }),
		"broadcast":               mut(func(c *WGConfig) { c.Address = "10.77.0.255/24" }),
		"quebra de linha no end.": mut(func(c *WGConfig) { c.Address = "10.77.0.2/24\nPostUp = rm -rf /" }),
		"porta negativa":          mut(func(c *WGConfig) { c.ListenPort = -1 }),
		"chave curta":             mut(func(c *WGConfig) { c.Peers[0].PublicKey = "abc=" }),
		"chave com injeção":       mut(func(c *WGConfig) { c.Peers[0].PublicKey = key(1) + "\nPostUp = id" }),
		"chave 31 bytes":          mut(func(c *WGConfig) { c.Peers[0].PublicKey = base64.StdEncoding.EncodeToString(make([]byte, 31)) }),
		"rota para tudo":          mut(func(c *WGConfig) { c.Peers[0].AllowedIPs = []string{"0.0.0.0/0"} }),
		"rota pública":            mut(func(c *WGConfig) { c.Peers[0].AllowedIPs = []string{"192.0.2.0/24"} }),
		"rota com injeção":        mut(func(c *WGConfig) { c.Peers[0].AllowedIPs = []string{"10.77.0.0/24\nPostUp = id"} }),
		"rota não mascarada":      mut(func(c *WGConfig) { c.Peers[0].AllowedIPs = []string{"10.77.0.9/24"} }),
		"sem rota":                mut(func(c *WGConfig) { c.Peers[0].AllowedIPs = nil }),
		"endpoint sem porta":      mut(func(c *WGConfig) { c.Peers[0].Endpoint = "192.0.2.10" }),
		"endpoint porta 0":        mut(func(c *WGConfig) { c.Peers[0].Endpoint = "192.0.2.10:0" }),
		"endpoint com injeção":    mut(func(c *WGConfig) { c.Peers[0].Endpoint = "a.example.com:1\nPostUp = id" }),
		"endpoint com espaço":     mut(func(c *WGConfig) { c.Peers[0].Endpoint = "a b:51820" }),
		"endpoint com aspas":      mut(func(c *WGConfig) { c.Peers[0].Endpoint = "$(id):51820" }),
		"keepalive enorme":        mut(func(c *WGConfig) { c.Peers[0].Keepalive = 100000 }),
		"chave repetida":          mut(func(c *WGConfig) { c.Peers = append(c.Peers, c.Peers[0]) }),
	}
	for name, c := range bad {
		if err := c.Validate(); err == nil {
			t.Errorf("%s: deveria ser recusado", name)
		}
	}
	for _, ep := range []string{":51820", "painel.example.com:51820", "[2001:db8::1]:51820"} {
		if err := mut(func(c *WGConfig) { c.Peers[0].Endpoint = ep }).Validate(); err != nil {
			t.Errorf("endpoint %q recusado: %v", ep, err)
		}
	}
}

func TestWGRender(t *testing.T) {
	c := WGConfig{Address: "10.77.0.1/24", ListenPort: 51820, Peers: []WGPeer{
		{PublicKey: key(1), AllowedIPs: []string{"10.77.0.2/32"}},
		{PublicKey: key(2), AllowedIPs: []string{"10.77.0.3/32"}, Endpoint: "192.0.2.10:51820", Keepalive: 25},
	}}
	full := c.Render("PRIV", true)
	for _, want := range []string{"Address = 10.77.0.1/24\n", "PrivateKey = PRIV\n", "ListenPort = 51820\n", "PublicKey = " + key(1) + "\nAllowedIPs = 10.77.0.2/32\n", "Endpoint = 192.0.2.10:51820\nPersistentKeepalive = 25\n"} {
		if !strings.Contains(full, want) {
			t.Errorf("faltou %q em:\n%s", want, full)
		}
	}
	if strings.Contains(c.Render("PRIV", false), "Address") {
		t.Error("a forma do wg syncconf não leva Address")
	}
}

// fakeWG plays wg and systemctl for wgSetup.
type fakeWG struct {
	mu     sync.Mutex
	calls  []string
	active bool
	noWG   bool
}

func (f *fakeWG) run(_ context.Context, stdin, name string, args ...string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, name+" "+strings.Join(args, " "))
	switch {
	case name == "wg" && args[0] == "genkey":
		return key(9), nil
	case name == "wg" && args[0] == "pubkey":
		if strings.TrimSpace(stdin) != key(9) {
			return "", errors.New("chave errada")
		}
		return key(8), nil
	case name == "systemctl" && args[0] == "is-active":
		if f.active {
			return "active", nil
		}
		return "inactive", errors.New("exit status 3")
	case name == "systemctl" && args[0] == "restart":
		f.active = true
	case name == "apt-get":
		f.noWG = false
	}
	return "", nil
}

func (f *fakeWG) look(p string) (string, error) {
	if f.noWG && (p == "wg" || p == "wg-quick") {
		return "", errors.New("não achou")
	}
	return "/usr/bin/" + p, nil
}

func (f *fakeWG) joined() string { return strings.Join(f.calls, "\n") }

func TestWGSetup(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "wireguard")
	f := &fakeWG{noWG: true}
	w := wgSetup{dir: dir, run: f.run, lookPath: f.look, osr: func() OSRelease { return OSRelease{ID: "ubuntu", Like: "debian", Version: "24.04"} }}
	ctx := context.Background()

	// The key alone: wireguard-tools gets installed (package lists refreshed first: a fresh
	// server has none), the key created 0600, nothing configured.
	pub, err := w.apply(ctx, WGConfig{})
	if err != nil || pub != key(8) {
		t.Fatalf("chave: %q %v", pub, err)
	}
	if st, err := os.Stat(filepath.Join(dir, "brpanel.key")); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("arquivo da chave: %v %v", st, err)
	}
	j := f.joined()
	upd, inst := strings.Index(j, "update"), strings.Index(j, "install -y -q --no-install-recommends wireguard-tools")
	if upd < 0 || inst < upd || !strings.Contains(j, "DPkg::Lock::Timeout=600") || strings.Contains(j, "restart") {
		t.Fatalf("chamadas:\n%s", j)
	}

	// First configuration: written 0600, then enabled and restarted.
	cfg := WGConfig{Address: "10.77.0.1/24", ListenPort: 51820, Peers: []WGPeer{{PublicKey: key(1), AllowedIPs: []string{"10.77.0.2/32"}}}}
	f.calls = nil
	if _, err := w.apply(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	conf := filepath.Join(dir, "brpanel.conf")
	b, err := os.ReadFile(conf)
	if st, _ := os.Stat(conf); err != nil || st.Mode().Perm() != 0o600 || !strings.Contains(string(b), "PrivateKey = "+key(9)) {
		t.Fatalf("configuração: %v\n%s", err, b)
	}
	if strings.Count(f.joined(), "genkey") != 0 || !strings.Contains(f.joined(), "systemctl restart wg-quick@brpanel") {
		t.Fatalf("a chave deveria ser reaproveitada e a interface reiniciada:\n%s", f.joined())
	}

	// Same configuration, interface up: nothing to do.
	f.calls = nil
	if _, err := w.apply(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(f.joined(), "restart") || strings.Contains(f.joined(), "syncconf") {
		t.Fatalf("nada deveria mudar:\n%s", f.joined())
	}

	// A new peer: swapped in with syncconf, the temporary file with the key removed.
	cfg.Peers = append(cfg.Peers, WGPeer{PublicKey: key(2), AllowedIPs: []string{"10.77.0.3/32"}})
	f.calls = nil
	if _, err := w.apply(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(f.joined(), "wg syncconf brpanel "+filepath.Join(dir, "brpanel.peers")) || strings.Contains(f.joined(), "restart") {
		t.Fatalf("deveria usar syncconf:\n%s", f.joined())
	}
	if _, err := os.Stat(filepath.Join(dir, "brpanel.peers")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("o arquivo temporário com a chave privada ficou para trás")
	}

	// A malicious configuration never reaches the disk.
	before, _ := os.ReadFile(conf)
	if _, err := w.apply(ctx, WGConfig{Address: "10.77.0.1/24\nPostUp = id"}); err == nil {
		t.Fatal("configuração maliciosa aceita")
	}
	if after, _ := os.ReadFile(conf); string(after) != string(before) {
		t.Fatal("a configuração mudou mesmo recusada")
	}
}
