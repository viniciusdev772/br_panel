package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/viniciusdev772/br_panel/internal/agent"
	"github.com/viniciusdev772/br_panel/internal/node"
)

func TestServerUpdateRoute(t *testing.T) {
	s, h := newTestServer(t)
	c := setup(t, s, h, nil)
	csrf := sessionOf(t, h, c).CSRF

	// Protected like every action.
	if w := doJSON(h, "POST", "/servers/srv2/update", url.Values{}, ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("sem sessão: %d", w.Code)
	}
	if w := doJSON(h, "POST", "/servers/srv2/update", url.Values{}, "errado", c); w.Code != http.StatusForbidden {
		t.Fatalf("sem CSRF: %d", w.Code)
	}
	if res := decodeResult(t, doJSON(h, "POST", "/servers/nao-existe/update", url.Values{}, csrf, c)); res.OK || !strings.Contains(res.Error, "não encontrado") {
		t.Fatalf("servidor inexistente: %+v", res)
	}
	addTestNode(t, s, "srv2")
	if res := decodeResult(t, doJSON(h, "POST", "/servers/srv2/update", url.Values{}, csrf, c)); res.OK || !strings.Contains(res.Error, "sem contato") {
		t.Fatalf("sem túnel: %+v", res)
	}
}

func TestServerUpdateThroughTheTunnel(t *testing.T) {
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

	w := doJSON(h, "POST", "/servers/invite", url.Values{"name": {"srv2"}}, csrf, c)
	var inv inviteResult
	_ = json.Unmarshal(w.Body.Bytes(), &inv)
	m := regexp.MustCompile(`--pinnedpubkey '([^']+)' https://([^/]+)/agent/install.sh \| sudo sh -s -- (brj_[0-9a-f]{64})$`).FindStringSubmatch(inv.Command)
	if m == nil {
		t.Fatalf("convite: %s", w.Body.String())
	}
	pin, addr, token := m[1], m[2], m[3]

	newProgram := []byte("#!/bin/sh\necho programa novo\n")
	s.hub.Binary = func(string) (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(newProgram)), nil }

	dir := t.TempDir()
	if _, err := agent.Join(ctx, dir, addr, pin, token, node.Hello{OS: runtime.GOOS, Arch: runtime.GOARCH}); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "brpanel-agent")
	if err := os.WriteFile(target, []byte("programa velho"), 0o755); err != nil {
		t.Fatal(err)
	}
	restarted := make(chan struct{}, 1)
	go agent.Run(ctx, dir, func(cfg agent.Config) http.Handler {
		return agent.Handler(node.Local{}, agent.Policy{Roots: cfg.Roots, Hello: node.Hello{Name: cfg.Name, Version: "v0.0.1-antiga"},
			Update: agent.UpdateFunc(cfg, target, func() { restarted <- struct{}{} })})
	})
	deadline := time.Now().Add(10 * time.Second)
	for {
		l := servers(t, h, c)
		if len(l.Servers) == 2 && l.Servers[1].Online && l.Servers[1].Version == "v0.0.1-antiga" {
			if !l.Servers[1].UpdateAvailable || l.Servers[0].UpdateAvailable {
				t.Fatalf("update_available: %+v", l.Servers)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("o servidor não ficou online: %+v", l)
		}
		time.Sleep(100 * time.Millisecond)
	}

	res := decodeResult(t, doJSON(h, "POST", "/servers/srv2/update", url.Values{}, csrf, c))
	if !res.OK || !strings.Contains(res.Message, "atualizado") {
		t.Fatalf("atualizar: %+v", res)
	}
	if b, err := os.ReadFile(target); err != nil || !bytes.Equal(b, newProgram) {
		t.Fatalf("programa do agente: %q %v", b, err)
	}
	if st, _ := os.Stat(target); st.Mode().Perm() != 0o755 {
		t.Errorf("permissão: %v", st.Mode())
	}
	select {
	case <-restarted:
	case <-time.After(5 * time.Second):
		t.Fatal("o agente deveria pedir o reinício da unit")
	}
}
