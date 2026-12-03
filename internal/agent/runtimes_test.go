package agent

import (
	"context"
	"io"
	"strings"
	"sync"
	"testing"

	"github.com/viniciusdev772/br_panel/internal/node"
)

// rtNode records the runtime installs and cache operations that reach the machine.
type rtNode struct {
	execNode
	mu    sync.Mutex
	rts   []node.RuntimeReq
	cache []node.CacheReq
}

func (n *rtNode) InstallRuntime(_ context.Context, log io.Writer, q node.RuntimeReq) error {
	n.mu.Lock()
	n.rts = append(n.rts, q)
	n.mu.Unlock()
	_, _ = io.WriteString(log, "pronto\n")
	return nil
}

func (n *rtNode) CacheOp(_ context.Context, q node.CacheReq) (node.CacheReply, error) {
	n.mu.Lock()
	n.cache = append(n.cache, q)
	n.mu.Unlock()
	return node.CacheReply{Dir: q.DataDir + "/cache", Total: 7}, nil
}

func TestPolicyRuntimes(t *testing.T) {
	root := t.TempDir()
	n := &rtNode{}
	r := pipeRemote(t, Handler(n, Policy{Roots: []string{root, "/etc/systemd/system"}}))
	ctx := context.Background()

	var out strings.Builder
	if err := r.InstallRuntime(ctx, &out, node.RuntimeReq{Name: "node", Version: "24", DataDir: root, User: "brapp"}); err != nil {
		t.Fatalf("Node.js permitido: %v", err)
	}
	if err := r.InstallRuntime(ctx, io.Discard, node.RuntimeReq{Name: "python"}); err != nil {
		t.Fatalf("Python permitido: %v", err)
	}
	if !strings.Contains(out.String(), "pronto") || len(n.rts) != 2 {
		t.Fatalf("saída %q, chamadas %v", out.String(), n.rts)
	}

	bad := map[string]node.RuntimeReq{
		"runtime fora da lista":   {Name: "ruby"},
		"nome com injeção":        {Name: "node; id", DataDir: root},
		"versão com injeção":      {Name: "node", Version: "24; id", DataDir: root},
		"versão com substituição": {Name: "node", Version: "$(id)", DataDir: root},
		"pasta fora das raízes":   {Name: "node", DataDir: "/tmp"},
		"pasta com ..":            {Name: "node", DataDir: root + "/../etc"},
		"pasta de units":          {Name: "node", DataDir: "/etc/systemd/system"},
		"pasta relativa":          {Name: "node", DataDir: "dados"},
		"root como usuário":       {Name: "node", DataDir: root, User: "root"},
		"usuário com injeção":     {Name: "node", DataDir: root, User: "app;id"},
		"python com versão":       {Name: "python", Version: "3.12"},
		"go com pasta":            {Name: "go", DataDir: root},
		"vazio":                   {},
	}
	for name, q := range bad {
		if err := r.InstallRuntime(ctx, io.Discard, q); err == nil || !strings.Contains(err.Error(), "recusou") {
			t.Errorf("%s: deveria ser recusado: %v", name, err)
		}
	}
	if len(n.rts) != 2 {
		t.Fatalf("nada recusado pode chegar ao servidor: %v", n.rts)
	}
}

func TestPolicyCache(t *testing.T) {
	root := t.TempDir()
	n := &rtNode{}
	r := pipeRemote(t, Handler(n, Policy{Roots: []string{root, "/etc/systemd/system"}}))
	ctx := context.Background()

	for _, op := range []string{node.CacheEnsure, node.CacheInfo, node.CachePrune, node.CacheClear} {
		rep, err := r.CacheOp(ctx, node.CacheReq{Op: op, DataDir: root, Owner: "brapp", Days: 30})
		if err != nil || rep.Total != 7 {
			t.Fatalf("%s: %+v %v", op, rep, err)
		}
	}
	if len(n.cache) != 4 {
		t.Fatalf("chamadas: %v", n.cache)
	}

	bad := map[string]node.CacheReq{
		"operação desconhecida": {Op: "rm", DataDir: root},
		"pasta fora":            {Op: node.CacheClear, DataDir: "/"},
		"raiz do sistema":       {Op: node.CacheClear, DataDir: "/var"},
		"pasta com ..":          {Op: node.CacheClear, DataDir: root + "/.."},
		"pasta de units":        {Op: node.CacheClear, DataDir: "/etc/systemd/system"},
		"dias negativos":        {Op: node.CachePrune, DataDir: root, Days: -1},
		"dias demais":           {Op: node.CachePrune, DataDir: root, Days: 100000},
		"dono root":             {Op: node.CacheEnsure, DataDir: root, Owner: "root"},
		"dono com injeção":      {Op: node.CacheEnsure, DataDir: root, Owner: "x;id"},
	}
	for name, q := range bad {
		if _, err := r.CacheOp(ctx, q); err == nil || !strings.Contains(err.Error(), "recusou") {
			t.Errorf("%s: deveria ser recusado: %v", name, err)
		}
	}
	if len(n.cache) != 4 {
		t.Fatalf("nada recusado pode chegar ao servidor: %v", n.cache)
	}
}
