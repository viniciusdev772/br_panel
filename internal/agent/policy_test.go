package agent

import (
	"context"
	"encoding/base64"
	"io"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/viniciusdev772/br_panel/internal/node"
)

// execNode records what reaches the machine and runs commands as the test's own user.
type execNode struct {
	recorder
	mu    sync.Mutex
	execs []node.Cmd
	wg    []node.WGConfig
	dirs  []string
	users []string
}

func (e *execNode) Exec(ctx context.Context, c node.Cmd, out io.Writer) error {
	e.mu.Lock()
	e.execs = append(e.execs, c)
	e.mu.Unlock()
	c.User = ""
	return node.Local{}.Exec(ctx, c, out)
}
func (e *execNode) WireGuard(_ context.Context, c node.WGConfig) (string, error) {
	e.mu.Lock()
	e.wg = append(e.wg, c)
	e.mu.Unlock()
	return base64.StdEncoding.EncodeToString(make([]byte, 32)), nil
}
func (e *execNode) MkdirAll(p, owner string) error {
	e.mu.Lock()
	e.dirs = append(e.dirs, p+" "+owner)
	e.mu.Unlock()
	return nil
}
func (e *execNode) RemoveAll(p string) error {
	e.mu.Lock()
	e.dirs = append(e.dirs, "rm "+p)
	e.mu.Unlock()
	return nil
}
func (e *execNode) EnsureUser(n string) error {
	e.mu.Lock()
	e.users = append(e.users, n)
	e.mu.Unlock()
	return nil
}

func TestExecStreamsThroughTheTunnel(t *testing.T) {
	root := t.TempDir()
	n := &execNode{}
	r := pipeRemote(t, Handler(n, Policy{Roots: []string{root}}))
	var out strings.Builder
	err := r.Exec(context.Background(), node.Cmd{Name: "/bin/sh", Args: []string{"-c", "echo um; echo dois >&2"}, Dir: root, Env: []string{"GIT_CONFIG_VALUE_0=token-secreto"}, User: "brapp"}, &out)
	if err != nil || out.String() != "um\ndois\n" {
		t.Fatalf("saída: %q %v", out.String(), err)
	}
	// The failure and its exit status come back after the output.
	out.Reset()
	err = r.Exec(context.Background(), node.Cmd{Name: "/bin/sh", Args: []string{"-c", "echo antes; exit 7"}, Dir: root, User: "brapp"}, &out)
	if err == nil || !strings.Contains(err.Error(), "exit status 7") || out.String() != "antes\n" {
		t.Fatalf("falha: %q %v", out.String(), err)
	}
	// Cancelling on the panel stops the command on the server.
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	if err := r.Exec(ctx, node.Cmd{Name: "/bin/sh", Args: []string{"-c", "sleep 30"}, Dir: root, User: "brapp"}, io.Discard); err == nil || time.Since(start) > 10*time.Second {
		t.Fatalf("cancelar: %v %s", err, time.Since(start))
	}
}

func TestPolicyRefusesExec(t *testing.T) {
	root := t.TempDir()
	n := &execNode{}
	r := pipeRemote(t, Handler(n, Policy{Roots: []string{root}}))
	ok := node.Cmd{Name: "git", Args: []string{"status"}, Dir: filepath.Join(root, "apps", "web"), User: "brapp"}
	bad := map[string]func(*node.Cmd){
		"como root (vazio)":       func(c *node.Cmd) { c.User = "" },
		"como root":               func(c *node.Cmd) { c.User = "root" },
		"usuário com injeção":     func(c *node.Cmd) { c.User = "brapp; id" },
		"usuário com opção":       func(c *node.Cmd) { c.User = "-u" },
		"pasta fora":              func(c *node.Cmd) { c.Dir = "/etc" },
		"pasta relativa":          func(c *node.Cmd) { c.Dir = "apps/web" },
		"pasta com ..":            func(c *node.Cmd) { c.Dir = root + "/../../etc" },
		"programa relativo":       func(c *node.Cmd) { c.Name = "../bin/sh" },
		"programa com espaço":     func(c *node.Cmd) { c.Name = "sh -c id" },
		"programa vazio":          func(c *node.Cmd) { c.Name = "" },
		"argumento com NUL":       func(c *node.Cmd) { c.Args = []string{"a\x00b"} },
		"LD_PRELOAD":              func(c *node.Cmd) { c.Env = []string{"LD_PRELOAD=/tmp/x.so"} },
		"LD_LIBRARY_PATH":         func(c *node.Cmd) { c.Env = []string{"LD_LIBRARY_PATH=/tmp"} },
		"GCONV_PATH":              func(c *node.Cmd) { c.Env = []string{"GCONV_PATH=/tmp"} },
		"variável sem =":          func(c *node.Cmd) { c.Env = []string{"PATH"} },
		"nome de variável ruim":   func(c *node.Cmd) { c.Env = []string{"A-B=1"} },
		"variável com NUL":        func(c *node.Cmd) { c.Env = []string{"A=1\x00B=2"} },
		"nome de variável vazio":  func(c *node.Cmd) { c.Env = []string{"=x"} },
		"programa com quebra lin": func(c *node.Cmd) { c.Name = "sh\nid" },
	}
	for name, f := range bad {
		c := ok
		c.Env = nil
		f(&c)
		if err := r.Exec(context.Background(), c, io.Discard); err == nil || !strings.Contains(err.Error(), "recusou") {
			t.Errorf("%s: deveria ser recusado: %v", name, err)
		}
	}
	if len(n.execs) != 0 {
		t.Fatalf("nada recusado pode rodar: %+v", n.execs)
	}
}

func TestPolicyFilesUsersProject(t *testing.T) {
	root := t.TempDir()
	n := &execNode{}
	r := pipeRemote(t, Handler(n, Policy{Roots: []string{root}}))
	for _, p := range []string{"/", "/etc", root, root + "/../x", "rel/x"} {
		if err := r.RemoveAll(p); err == nil {
			t.Errorf("apagar %q deveria ser recusado", p)
		}
		if err := r.MkdirAll(p, ""); err == nil {
			t.Errorf("criar %q deveria ser recusado", p)
		}
	}
	for _, owner := range []string{"root", "a b", "x;id", "-r"} {
		if err := r.MkdirAll(root+"/apps/web", owner); err == nil {
			t.Errorf("dono %q deveria ser recusado", owner)
		}
		if err := r.EnsureUser(owner); err == nil {
			t.Errorf("criar o usuário %q deveria ser recusado", owner)
		}
	}
	if err := r.MkdirAll(root+"/apps/web", "brapp"); err != nil {
		t.Fatal(err)
	}
	if err := r.RemoveAll(root + "/apps/web/src"); err != nil {
		t.Fatal(err)
	}
	if err := r.EnsureUser("brapp"); err != nil {
		t.Fatal(err)
	}
	if len(n.dirs) != 2 || len(n.users) != 1 {
		t.Fatalf("só o permitido chega ao servidor: %v %v", n.dirs, n.users)
	}
	for _, c := range []struct{ src, root string }{
		{"/etc", ""}, {root + "/apps/web/src", "../../.."}, {root + "/apps/web/src", "/etc"}, {root + "/apps/web/src", "a\nb"},
	} {
		if _, err := r.Project(c.src, c.root); err == nil {
			t.Errorf("projeto %+v deveria ser recusado", c)
		}
	}
	for _, h := range []string{"192.0.2.10", "10.0.0.1", "localhost", "169.254.169.254"} {
		if r.Listening(context.Background(), h, 80, time.Millisecond) {
			t.Errorf("sondar %q deveria ser recusado", h)
		}
	}
}

func TestPolicyWireGuard(t *testing.T) {
	n := &execNode{}
	r := pipeRemote(t, Handler(n, Policy{Roots: []string{t.TempDir()}, PanelHost: "192.0.2.1"}))
	k := base64.StdEncoding.EncodeToString([]byte(strings.Repeat("k", 32)))
	good := node.WGConfig{Address: "10.77.0.2/24", Peers: []node.WGPeer{{PublicKey: k, AllowedIPs: []string{"10.77.0.0/24"}, Endpoint: ":51820", Keepalive: 25}}}
	pub, err := r.WireGuard(context.Background(), good)
	if err != nil || pub == "" {
		t.Fatalf("configuração válida: %q %v", pub, err)
	}
	if got := n.wg[0].Peers[0].Endpoint; got != "192.0.2.1:51820" {
		t.Fatalf("o endpoint deveria usar o endereço do painel: %q", got)
	}
	for name, c := range map[string]node.WGConfig{
		"rota para tudo":     {Address: "10.77.0.2/24", Peers: []node.WGPeer{{PublicKey: k, AllowedIPs: []string{"0.0.0.0/0"}}}},
		"endereço público":   {Address: "198.51.100.2/24"},
		"injeção na chave":   {Address: "10.77.0.2/24", Peers: []node.WGPeer{{PublicKey: k + "\nPostUp = id", AllowedIPs: []string{"10.77.0.1/32"}}}},
		"injeção no destino": {Address: "10.77.0.2/24", Peers: []node.WGPeer{{PublicKey: k, AllowedIPs: []string{"10.77.0.1/32"}, Endpoint: "x:1\nPostUp=id"}}},
	} {
		if _, err := r.WireGuard(context.Background(), c); err == nil {
			t.Errorf("%s: deveria ser recusado", name)
		}
	}
	if len(n.wg) != 1 {
		t.Fatalf("nada recusado pode chegar ao WireGuard: %d", len(n.wg))
	}
	// Without knowing the panel's host, a ":port" endpoint cannot be completed.
	r2 := pipeRemote(t, Handler(&execNode{}, Policy{Roots: []string{t.TempDir()}}))
	if _, err := r2.WireGuard(context.Background(), good); err == nil {
		t.Fatal("sem o endereço do painel deveria falhar")
	}
}
