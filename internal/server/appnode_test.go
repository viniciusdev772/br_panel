package server

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/viniciusdev772/br_panel/internal/agent"
	"github.com/viniciusdev772/br_panel/internal/cli"
	"github.com/viniciusdev772/br_panel/internal/node"
	"github.com/viniciusdev772/br_panel/internal/store"
)

func addTestNode(t *testing.T, s *Server, name string) {
	t.Helper()
	now := time.Now()
	if err := s.store.AddNode(store.Node{Name: name, CertFP: "fp-" + name, Created: now, LastSeen: now}); err != nil {
		t.Fatal(err)
	}
}

func TestAppServerField(t *testing.T) {
	s, h := newTestServer(t)
	c := setup(t, s, h, nil)
	set := s.settings()
	set.AppUser = "brapp"
	if err := s.applySettings(set); err != nil {
		t.Fatal(err)
	}
	addTestNode(t, s, "srv2")
	csrf := csrfOf(t, h, "/apps/new", c)
	form := func(extra url.Values) url.Values {
		f := url.Values{"csrf": {csrf}, "name": {"api"}, "repo": {"https://github.com/o/r"}, "branch": {"main"}, "start_cmd": {"node index.js"}}
		for k, v := range extra {
			f[k] = v
		}
		return f
	}
	for name, extra := range map[string]url.Values{
		"servidor inexistente": {"node": {"srv9"}},
		"servidor com injeção": {"node": {"srv2;rm -rf /"}},
		"docker em outro":      {"node": {"srv2"}, "runtime": {"docker"}, "docker_form": {"1"}, "docker_source": {"image"}, "image": {"nginx:1.27"}, "repo": {""}},
	} {
		if w := do(h, "POST", "/apps", form(extra), c); w.Code != http.StatusUnprocessableEntity {
			t.Errorf("%s: deveria ser recusado: %d", name, w.Code)
		}
	}
	if len(s.store.List()) != 0 {
		t.Fatal("nada deveria ter sido criado")
	}

	if w := do(h, "POST", "/apps", form(url.Values{"node": {"srv2"}}), c); w.Code != http.StatusSeeOther {
		t.Fatalf("criar no srv2: %d %s", w.Code, w.Body.String())
	}
	waitIdle(t, s, "api") // fails: the server has no tunnel, and says so
	a, _ := s.store.Get("api")
	if a.Node != "srv2" || a.Port == 0 {
		t.Fatalf("app: %+v", a)
	}
	logb := do(h, "GET", "/apps/api/log?kind=deploy", nil, c).Body.String()
	if !strings.Contains(logb, "sem contato") {
		t.Errorf("o deploy deveria dizer que o servidor está sem contato:\n%s", logb)
	}
	var info cli.AppInfo
	if err := json.Unmarshal(doJSON(h, "GET", "/api/apps/api", nil, "", c).Body.Bytes(), &info); err != nil || info.Node != "srv2" || info.State != "unknown" {
		t.Fatalf("API: %+v %v", info, err)
	}

	// An edit that does not send the field keeps the server; moving a published app is refused.
	edit := url.Values{"csrf": {csrf}, "repo": {"https://github.com/o/r"}, "branch": {"main"}, "start_cmd": {"node app.js"}}
	if w := do(h, "POST", "/apps/api/edit", edit, c); w.Code != http.StatusSeeOther {
		t.Fatalf("editar: %d %s", w.Code, w.Body.String())
	}
	if a, _ := s.store.Get("api"); a.Node != "srv2" || a.StartCmd != "node app.js" {
		t.Fatalf("a edição sem o campo deveria manter o servidor: %+v", a)
	}
	edit.Set("node", "local")
	if w := do(h, "POST", "/apps/api/edit", edit, c); w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "mudar o servidor") {
		t.Fatalf("mover app publicada: %d", w.Code)
	}

	// The server cannot be removed while it holds the app.
	w := doJSON(h, "POST", "/servers/srv2/delete", url.Values{}, sessionOf(t, h, c).CSRF, c)
	if res := decodeResult(t, w); res.OK || !strings.Contains(res.Error+res.Message, "api") {
		t.Fatalf("remover servidor com app: %d %+v", w.Code, res)
	}
	if _, ok := s.store.GetNode("srv2"); !ok {
		t.Fatal("o servidor não deveria ter sido removido")
	}

	// A database needs the server to be in the private network (it only listens there).
	if w := do(h, "POST", "/databases", url.Values{"csrf": {csrf}, "kind": {"redis"}, "name": {"cache"}, "node": {"srv2"}}, c); w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "rede privada") {
		t.Fatalf("banco em outro servidor: %d", w.Code)
	}
}

// wgFake is one machine's WireGuard: it records the configurations it was given.
type wgFake struct {
	node.Local
	key  byte
	mu   sync.Mutex
	cfgs []node.WGConfig
}

func (f *wgFake) WireGuard(_ context.Context, c node.WGConfig) (string, error) {
	f.mu.Lock()
	f.cfgs = append(f.cfgs, c)
	f.mu.Unlock()
	return base64.StdEncoding.EncodeToString([]byte(strings.Repeat(string(rune(f.key)), 32))), nil
}

func (f *wgFake) last() node.WGConfig {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.cfgs[len(f.cfgs)-1]
}

// The panel gives a server its address, configures it as a spoke through its agent (only the public
// key comes back) and adds it to its own peers; removing the server takes it out again.
func TestSyncWireGuard(t *testing.T) {
	s, h := newTestServer(t)
	c := setup(t, s, h, nil)
	hub := &wgFake{key: 'h'}
	s.wgSelf = hub
	addTestNode(t, s, "srv2")
	spoke := &wgFake{key: 's'}
	hs := httptest.NewServer(agent.Handler(spoke, agent.Policy{Roots: []string{t.TempDir()}, PanelHost: "192.0.2.1"}))
	defer hs.Close()
	addr := strings.TrimPrefix(hs.URL, "http://")
	remote := node.NewRemote("srv2", func(ctx context.Context) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "tcp", addr)
	})

	if err := s.syncWireGuard(context.Background(), "srv2", hub, remote); err != nil {
		t.Fatal(err)
	}
	n, _ := s.store.GetNode("srv2")
	if n.WGIP != "10.77.0.2" || !node.WGKeyOK(n.WGPubKey) {
		t.Fatalf("servidor: %+v", n)
	}
	sc := spoke.last()
	hubKey := base64.StdEncoding.EncodeToString([]byte(strings.Repeat("h", 32)))
	if sc.Address != "10.77.0.2/24" || len(sc.Peers) != 1 || sc.Peers[0].PublicKey != hubKey || sc.Peers[0].Endpoint != "192.0.2.1:51820" || sc.Peers[0].AllowedIPs[0] != "10.77.0.0/24" || sc.Peers[0].Keepalive == 0 {
		t.Fatalf("configuração do servidor remoto: %+v", sc)
	}
	hc := hub.last()
	if hc.Address != "10.77.0.1/24" || hc.ListenPort != 51820 || len(hc.Peers) != 1 || hc.Peers[0].PublicKey != n.WGPubKey || hc.Peers[0].AllowedIPs[0] != "10.77.0.2/32" {
		t.Fatalf("configuração deste servidor: %+v", hc)
	}
	if l := servers(t, h, c); len(l.Servers) != 2 || l.Servers[1].WGIP != "10.77.0.2" {
		t.Fatalf("a lista de servidores deveria mostrar o endereço privado: %+v", l.Servers)
	}

	// Removing the server rewrites this side without it.
	before := len(hub.cfgs)
	w := doJSON(h, "POST", "/servers/srv2/delete", url.Values{}, sessionOf(t, h, c).CSRF, c)
	if res := decodeResult(t, w); !res.OK {
		t.Fatalf("remover: %d %+v", w.Code, res)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		hub.mu.Lock()
		n := len(hub.cfgs)
		hub.mu.Unlock()
		if n > before {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("a rede deste servidor não foi refeita depois da remoção")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if got := hub.last(); len(got.Peers) != 0 {
		t.Fatalf("o servidor removido continua como par: %+v", got)
	}
}
