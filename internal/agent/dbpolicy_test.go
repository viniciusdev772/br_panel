package agent

import (
	"context"
	"io"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/viniciusdev772/br_panel/internal/node"
)

// pkgNode is a node that also installs packages (and only records what it was asked).
type pkgNode struct {
	execNode
	pmu  sync.Mutex
	pkgs [][]string
}

func (p *pkgNode) InstallPackages(_ context.Context, log io.Writer, names []string) error {
	p.pmu.Lock()
	p.pkgs = append(p.pkgs, names)
	p.pmu.Unlock()
	_, _ = io.WriteString(log, "instalado\n")
	return nil
}

func TestPolicyPackages(t *testing.T) {
	root := t.TempDir()
	n := &pkgNode{}
	r := pipeRemote(t, Handler(n, Policy{Roots: []string{root}}))

	var out strings.Builder
	if err := r.InstallPackages(context.Background(), &out, []string{"postgresql"}); err != nil {
		t.Fatalf("pacote permitido: %v", err)
	}
	if !strings.Contains(out.String(), "instalado") || len(n.pkgs) != 1 {
		t.Fatalf("saída %q, chamadas %v", out.String(), n.pkgs)
	}

	if err := r.InstallPackages(context.Background(), io.Discard, []string{"mongodb-org"}); err != nil {
		t.Fatalf("mongodb-org é da lista fechada: %v", err)
	}

	bad := map[string][]string{
		"vazio":                nil,
		"pacote qualquer":      {"curl"},
		"opção do apt":         {"-o", "APT::Update::Pre-Invoke::=id"},
		"opção disfarçada":     {"--allow-unauthenticated"},
		"injeção no nome":      {"postgresql; id"},
		"permitido e proibido": {"postgresql", "netcat"},
		"versão exótica":       {"postgresql=9.0"},
		"lista enorme":         {"postgresql", "postgresql", "postgresql", "postgresql", "postgresql"},
	}
	for name, names := range bad {
		if err := r.InstallPackages(context.Background(), io.Discard, names); err == nil || !strings.Contains(err.Error(), "recusou") {
			t.Errorf("%s: deveria ser recusado: %v", name, err)
		}
	}
	if len(n.pkgs) != 2 {
		t.Fatalf("nada recusado pode chegar ao servidor: %v", n.pkgs)
	}
}

// The database programs run through Exec, as the database user and inside the panel's folders: the
// same policy as the apps, plus a bound on what stdin may carry.
func TestPolicyExecForDatabases(t *testing.T) {
	root := t.TempDir()
	n := &execNode{}
	r := pipeRemote(t, Handler(n, Policy{Roots: []string{root}}))
	dir := filepath.Join(root, "databases", "cache")

	var out strings.Builder
	ok := node.Cmd{Name: "/bin/sh", Args: []string{"-c", `cat`}, Dir: root, User: "brdb", Stdin: []byte("senha-no-stdin\n")}
	if err := r.Exec(context.Background(), ok, &out); err != nil || out.String() != "senha-no-stdin\n" {
		t.Fatalf("stdin: %q %v", out.String(), err)
	}
	bad := map[string]func(*node.Cmd){
		"como root":           func(c *node.Cmd) { c.User = "root" },
		"sem usuário":         func(c *node.Cmd) { c.User = "" },
		"pasta fora":          func(c *node.Cmd) { c.Dir = "/etc" },
		"pasta de outro":      func(c *node.Cmd) { c.Dir = dir + "/../../../etc" },
		"stdin grande demais": func(c *node.Cmd) { c.Stdin = make([]byte, node.MaxStdin+1) },
	}
	before := len(n.execs)
	for name, f := range bad {
		c := ok
		f(&c)
		if err := r.Exec(context.Background(), c, io.Discard); err == nil || !strings.Contains(err.Error(), "recusou") {
			t.Errorf("%s: deveria ser recusado: %v", name, err)
		}
	}
	if len(n.execs) != before {
		t.Fatalf("nada recusado pode rodar: %d comandos a mais", len(n.execs)-before)
	}
}

// Units of databases are the only ones the agent starts for them, and the unit file lives in the
// unit folder: a path or a unit that is not the panel's is refused.
func TestPolicyDatabaseUnits(t *testing.T) {
	root := t.TempDir()
	units := filepath.Join(t.TempDir(), "units")
	n := &execNode{}
	r := pipeRemote(t, Handler(n, Policy{Roots: []string{root, units}}))
	if err := r.Systemctl(context.Background(), io.Discard, "restart", "brpaneldb-cache.service"); err != nil {
		t.Fatalf("unit do banco: %v", err)
	}
	for _, args := range [][]string{
		{"restart", "postgresql"}, {"restart", "ssh.service"}, {"enable", "brpaneldb-x", "sshd"},
		{"restart", "brpaneldb-"}, {"start", "../brpaneldb-x"}, {"daemon-reload", "x"}, {"edit", "brpaneldb-x"},
	} {
		if err := r.Systemctl(context.Background(), io.Discard, args...); err == nil || !strings.Contains(err.Error(), "recusou") {
			t.Errorf("%v deveria ser recusado: %v", args, err)
		}
	}
	if err := r.WriteFile(filepath.Join(units, "brpaneldb-cache.service"), []byte("[Unit]\n"), 0o644); err != nil {
		t.Fatalf("unit no diretório de units: %v", err)
	}
	if err := r.WriteFile("/etc/systemd/system/brpaneldb-cache.service", []byte("x"), 0o644); err == nil {
		t.Error("unit fora das pastas do painel")
	}
}
