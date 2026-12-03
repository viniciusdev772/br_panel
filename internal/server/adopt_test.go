package server

import (
	"context"
	"encoding/json"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/viniciusdev772/br_panel/internal/agent"
	"github.com/viniciusdev772/br_panel/internal/cluster"
	"github.com/viniciusdev772/br_panel/internal/node"
	"github.com/viniciusdev772/br_panel/internal/store"
)

// An old panel's apps are recorded on the new server without a deploy, name conflicts are refused
// before the invitation is spent, and invalid values are refused like in the app form.
func TestAdoptExistingPanel(t *testing.T) {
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
	if err := s.store.Create(store.App{Name: "api", Repo: "https://github.com/o/r.git", Branch: "main", Port: 3001, Domain: "api.example.com"}); err != nil {
		t.Fatal(err)
	}

	w := doJSON(h, "POST", "/servers/invite", url.Values{"name": {"velho"}}, csrf, c)
	var inv inviteResult
	if err := json.Unmarshal(w.Body.Bytes(), &inv); err != nil || !inv.OK {
		t.Fatalf("convite: %d %s", w.Code, w.Body.String())
	}
	m := regexp.MustCompile(`--pinnedpubkey '([^']+)' https://([^/]+)/agent/install.sh \| sudo sh -s -- (brj_[0-9a-f]{64})$`).FindStringSubmatch(inv.Command)
	pin, addr, token := m[1], m[2], m[3]
	ok := cluster.AdoptApp{Name: "loja", Repo: "https://github.com/o/loja.git", Branch: "main", StartCmd: "node s.js", Port: 3001, Domain: "loja.example.com", Env: "CHAVE=valor", Replicas: 2}

	// Conflicts: name and domain of apps that already exist here, and an injection in a field.
	bad := []cluster.AdoptApp{ok,
		{Name: "api", Repo: "https://github.com/o/x.git", Branch: "main", Port: 3002},
		{Name: "outra", Repo: "https://github.com/o/y.git", Branch: "main", Port: 3003, Domain: "api.example.com"},
		{Name: "evil", Repo: "https://github.com/o/z.git", Branch: "main", Port: 3004, StartCmd: "x\nrm -rf /"},
	}
	_, err := agent.Adopt(ctx, t.TempDir(), addr, pin, token, node.Hello{OS: "linux", Arch: "amd64"}, bad)
	if err == nil {
		t.Fatal("conflitos deveriam recusar a adoção")
	}
	for _, want := range []string{"api: já existe", "outra: o domínio api.example.com", "evil:", "Nada foi alterado"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("faltou %q em: %v", want, err)
		}
	}
	if _, found := s.store.Get("loja"); found || len(s.store.ListNodes()) != 0 {
		t.Fatal("recusa não pode deixar rastro")
	}

	// The same invitation still works once the apps are fine.
	dir := t.TempDir()
	if _, err := agent.Adopt(ctx, dir, addr, pin, token, node.Hello{OS: "linux", Arch: "amd64"}, []cluster.AdoptApp{ok}); err != nil {
		t.Fatal(err)
	}
	a, found := s.store.Get("loja")
	if !found || a.Node != "velho" || a.Status != store.StatusDeployed || a.Env != "CHAVE=valor" || a.Replicas != 2 || a.Port != 3001 {
		t.Fatalf("app adotada: %+v", a)
	}
	if _, found := s.store.GetNode("velho"); !found {
		t.Fatal("o servidor deveria existir")
	}
	// An invitation is single-use.
	if _, err := agent.Adopt(ctx, t.TempDir(), addr, pin, token, node.Hello{}, nil); err == nil {
		t.Fatal("convite já usado")
	}
	if apps, _ := s.store.NodeApps("velho"); len(apps) != 1 {
		t.Errorf("apps do servidor: %v", apps)
	}
}
