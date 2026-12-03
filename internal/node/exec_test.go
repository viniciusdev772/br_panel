package node

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLocalExec(t *testing.T) {
	dir := t.TempDir()
	var out strings.Builder
	// The environment is exactly what was given: nothing of the process running the agent.
	t.Setenv("BRPANEL_SEGREDO_DO_AGENTE", "vazou")
	err := Local{}.Exec(context.Background(), Cmd{Name: "/bin/sh", Args: []string{"-c", "pwd; echo \"$X\"; echo erro >&2; env"}, Dir: dir, Env: []string{"X=valor"}}, &out)
	if err != nil {
		t.Fatal(err)
	}
	got := out.String()
	if !strings.Contains(got, dir+"\n") || !strings.Contains(got, "valor\n") || !strings.Contains(got, "erro\n") {
		t.Fatalf("saída: %q", got)
	}
	if strings.Contains(got, "vazou") {
		t.Fatal("o ambiente do agente vazou para o comando")
	}
	if err := (Local{}).Exec(context.Background(), Cmd{Name: "/bin/sh", Args: []string{"-c", "exit 3"}, Dir: dir}, &out); err == nil || !strings.Contains(err.Error(), "exit status 3") {
		t.Fatalf("falha: %v", err)
	}
	// Cancelling kills the command.
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	if err := (Local{}).Exec(ctx, Cmd{Name: "/bin/sh", Args: []string{"-c", "sleep 30"}, Dir: dir}, &out); err == nil || time.Since(start) > 10*time.Second {
		t.Fatalf("cancelar deveria matar o comando: %v %s", err, time.Since(start))
	}
}

func TestLocalProject(t *testing.T) {
	src := t.TempDir()
	if err := os.MkdirAll(filepath.Join(src, "apps", "web"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "apps", "web", "package.json"), []byte(`{"scripts":{"start":"node server.js"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	p, err := Local{}.Project(src, "apps/web")
	if err != nil || p.Det == nil || !strings.Contains(p.Det.Kind, "Node") {
		t.Fatalf("projeto: %+v %v", p, err)
	}
	if _, err := (Local{}).Project(src, "apps/nada"); err == nil {
		t.Fatal("pasta inexistente deveria falhar")
	}
	// A symbolic link in the repository must not lead the panel elsewhere.
	if err := os.Symlink("/etc", filepath.Join(src, "apps", "atalho")); err != nil {
		t.Fatal(err)
	}
	if _, err := (Local{}).Project(src, "apps/atalho"); err == nil || !strings.Contains(err.Error(), "atalho") {
		t.Fatalf("atalho deveria ser recusado: %v", err)
	}
	if _, err := (Local{}).Project(src, "../fora"); err == nil {
		t.Fatal("pasta fora do código deveria ser recusada")
	}
}

func TestLocalMkdirRemoveAll(t *testing.T) {
	p := filepath.Join(t.TempDir(), "a", "b")
	if err := (Local{}).MkdirAll(p, ""); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(p, "f"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := (Local{}).MkdirAll(p, "usuario-que-nao-existe-x"); err == nil {
		t.Fatal("dono inexistente deveria falhar")
	}
	if err := (Local{}).RemoveAll(filepath.Dir(p)); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(p); !os.IsNotExist(err) {
		t.Fatal("deveria ter apagado")
	}
}
