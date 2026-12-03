package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/viniciusdev772/br_panel/internal/agent"
	"github.com/viniciusdev772/br_panel/internal/node"
	"github.com/viniciusdev772/br_panel/internal/store"
)

// joinServer invites and connects a real in-process agent called name.
func joinServer(t *testing.T, s *Server, h http.Handler, c *http.Cookie, csrf, name string) {
	t.Helper()
	ctx := s.runCtx
	w := doJSON(h, "POST", "/servers/invite", url.Values{"name": {name}}, csrf, c)
	var inv inviteResult
	if err := json.Unmarshal(w.Body.Bytes(), &inv); err != nil || !inv.OK {
		t.Fatalf("convite: %d %s", w.Code, w.Body.String())
	}
	m := regexp.MustCompile(`--pinnedpubkey '([^']+)' https://([^/]+)/agent/install.sh \| sudo sh -s -- (brj_[0-9a-f]{64})$`).FindStringSubmatch(inv.Command)
	dir := t.TempDir()
	if _, err := agent.Join(ctx, dir, m[2], m[1], m[3], node.Hello{OS: "linux", Arch: "amd64"}); err != nil {
		t.Fatal(err)
	}
	go func() {
		_ = agent.Run(ctx, dir, func(cfg agent.Config) http.Handler {
			return agent.Handler(node.Local{}, agent.Policy{Roots: cfg.Roots, Hello: node.Hello{Name: cfg.Name, Version: "teste"}})
		})
	}()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if l := servers(t, h, c); len(l.Servers) >= 2 && l.Servers[len(l.Servers)-1].Online {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("o servidor não ficou online")
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func TestDrainMovesWhatCanMoveAndExplainsTheRest(t *testing.T) {
	s, h := newTestServer(t)
	c := setup(t, s, h, nil)
	csrf := sessionOf(t, h, c).CSRF
	set := s.settings()
	set.ClusterPort = strconv.Itoa(freePort(t))
	set.PublicIP = "127.0.0.1"
	set.UnitDir = t.TempDir()
	set.AppUser = "brapp"
	if err := s.applySettings(set); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s.runCtx = ctx
	joinServer(t, s, h, c, csrf, "srv2")

	mk := func(a store.App) {
		a.Repo, a.Branch, a.Node = "https://github.com/o/r.git", "main", "srv2"
		if err := s.store.Create(a); err != nil {
			t.Fatal(err)
		}
	}
	mk(store.App{Name: "web", Port: 3101})
	mk(store.App{Name: "dk", Port: 3102, Runtime: store.RuntimeDocker, Docker: store.DockerSpec{Source: "compose", ComposeInline: "services: {}"}})
	mk(store.App{Name: "vol", Port: 3103})
	if _, err := s.store.AddMount(store.Mount{App: "vol", Name: "dados", Kind: store.MountVolume, Target: "data"}); err != nil {
		t.Fatal(err)
	}

	// Protected like every state change.
	if w := doJSON(h, "POST", "/servers/srv2/drain", url.Values{}, ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("sem sessão: %d", w.Code)
	}
	if w := doJSON(h, "POST", "/servers/srv2/drain", url.Values{}, "errado", c); w.Code != http.StatusForbidden {
		t.Fatalf("sem CSRF: %d", w.Code)
	}
	if w := doJSON(h, "POST", "/apps/web/move", url.Values{"node": {"local"}}, ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("mover sem sessão: %d", w.Code)
	}
	if w := doJSON(h, "POST", "/apps/web/move", url.Values{"node": {"local"}}, "errado", c); w.Code != http.StatusForbidden {
		t.Fatalf("mover sem CSRF: %d", w.Code)
	}
	if w := doJSON(h, "POST", "/servers/nao-existe/drain", url.Values{}, csrf, c); w.Code == http.StatusOK && decodeResult(t, w).OK {
		t.Fatal("servidor inexistente deveria falhar")
	}

	res := decodeResult(t, doJSON(h, "POST", "/servers/srv2/drain", url.Values{}, csrf, c))
	for _, want := range []string{"web", "Ficam", "dk", "vol", "backup"} {
		if !strings.Contains(res.Message+res.Error, want) {
			t.Errorf("relatório sem %q: %+v", want, res)
		}
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		if a, _ := s.store.Get("web"); a.Node == "" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("web não saiu do servidor")
		}
		time.Sleep(50 * time.Millisecond)
	}
	for _, n := range []string{"dk", "vol"} {
		if a, _ := s.store.Get(n); a.Node != "srv2" {
			t.Errorf("%s deveria ficar: %q", n, a.Node)
		}
	}
	// Still has apps: removal stays refused, and the message points at the way out.
	if res := decodeResult(t, doJSON(h, "POST", "/servers/srv2/delete", url.Values{}, csrf, c)); !strings.Contains(res.Message+res.Error, "Esvaziar") {
		t.Errorf("remoção com apps: %+v", res)
	}
	// A move by hand: back to srv2 and refused for the app with storage.
	if res := decodeResult(t, doJSON(h, "POST", "/apps/vol/move", url.Values{"node": {"local"}}, csrf, c)); !strings.Contains(res.Message+res.Error, "backup") {
		t.Errorf("mover pasta guardada: %+v", res)
	}
	if res := decodeResult(t, doJSON(h, "POST", "/apps/web/move", url.Values{"node": {"srv2"}}, csrf, c)); !res.OK {
		t.Errorf("mover para srv2: %+v", res)
	}
	if a, _ := s.store.Get("web"); a.Node != "srv2" {
		t.Errorf("web deveria ter voltado: %q", a.Node)
	}
	// Once nothing is left, the server can be removed.
	_ = s.dep.Remove("dk")
	_ = s.dep.Remove("vol")
	_ = s.dep.Remove("web")
	if res := decodeResult(t, doJSON(h, "POST", "/servers/srv2/delete", url.Values{}, csrf, c)); !res.OK {
		t.Errorf("remover vazio: %+v", res)
	}
}
