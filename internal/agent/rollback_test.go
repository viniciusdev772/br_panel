package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/viniciusdev772/br_panel/internal/node"
)

// updateSetup returns an UpdateFuncGuarded over a fake panel that serves "novo", the checksum of
// it, and a target holding "velho".
func updateSetup(t *testing.T, arm func() error) (up func(context.Context, string) error, target, sum string) {
	t.Helper()
	old := restartDelay
	restartDelay = time.Millisecond
	t.Cleanup(func() { restartDelay = old })
	hub, _, addr := startHub(t)
	hub.Binary = func(string) (io.ReadCloser, error) { return io.NopCloser(strings.NewReader("novo")), nil }
	s := sha256.Sum256([]byte("novo"))
	target = filepath.Join(t.TempDir(), "brpanel-agent")
	if err := os.WriteFile(target, []byte("velho"), 0o755); err != nil {
		t.Fatal(err)
	}
	return UpdateFuncGuarded(Config{Panel: addr, Pin: hub.ID.Pin()}, target, nil, arm), target, hex.EncodeToString(s[:])
}

func TestUpdateKeepsPrevAndArms(t *testing.T) {
	armed := 0
	up, target, sum := updateSetup(t, func() error { armed++; return nil })
	if err := up(context.Background(), sum); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(target); string(b) != "novo" {
		t.Fatalf("programa novo: %q", b)
	}
	if b, _ := os.ReadFile(target + ".prev"); string(b) != "velho" {
		t.Fatalf(".prev: %q", b)
	}
	if st, _ := os.Stat(target + ".prev"); st.Mode().Perm() != 0o755 {
		t.Errorf("modo do .prev: %v", st.Mode())
	}
	if armed != 1 {
		t.Fatalf("o rollback deveria ser armado uma vez: %d", armed)
	}
}

func TestUpdateWithoutSafetyNetPutsOldBack(t *testing.T) {
	up, target, sum := updateSetup(t, func() error { return errors.New("sem systemd") })
	if err := up(context.Background(), sum); err == nil {
		t.Fatal("sem rede de segurança a atualização deveria falhar")
	}
	if b, _ := os.ReadFile(target); string(b) != "velho" {
		t.Fatalf("o programa antigo deveria voltar: %q", b)
	}
}

func TestRollbackTimerRestoresOldProgram(t *testing.T) {
	// A fake systemctl records its calls; the rollback script is the real one, run by sh.
	dir := t.TempDir()
	target := filepath.Join(dir, "brpanel-agent")
	log := filepath.Join(dir, "calls")
	fake := filepath.Join(dir, "systemctl")
	if err := os.WriteFile(fake, []byte("#!/bin/sh\necho \"$@\" >> "+log+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	run := func() {
		t.Helper()
		if out, err := exec.Command("/bin/sh", "-c", RollbackScript(target, fake)).CombinedOutput(); err != nil {
			t.Fatalf("script: %v %s", err, out)
		}
	}
	calls := func() string { b, _ := os.ReadFile(log); return string(b) }

	// A new program that never confirmed: the timer brings the old one back and restarts.
	_ = os.WriteFile(target, []byte("novo-quebrado"), 0o755)
	_ = os.WriteFile(target+".prev", []byte("velho"), 0o755)
	run()
	if b, _ := os.ReadFile(target); string(b) != "velho" || !strings.Contains(calls(), "restart brpanel-agent.service") {
		t.Fatalf("rollback: %q calls=%q", b, calls())
	}
	if _, err := os.Stat(target + ".prev"); err == nil {
		t.Error(".prev deveria ter sido consumido")
	}

	// A confirmed update: .prev is gone, so the timer (if it still fired) changes nothing.
	_ = os.WriteFile(target, []byte("novo-bom"), 0o755)
	_ = os.WriteFile(target+".prev", []byte("velho"), 0o755)
	var cmds [][]string
	ConfirmUpdate(target, func(n string, a ...string) error { cmds = append(cmds, append([]string{n}, a...)); return nil })
	if len(cmds) != 1 || strings.Join(cmds[0], " ") != "systemctl stop "+RollbackUnit+".timer" {
		t.Fatalf("confirmar deveria parar o timer: %v", cmds)
	}
	before := len(calls())
	run()
	if b, _ := os.ReadFile(target); string(b) != "novo-bom" || len(calls()) != before {
		t.Fatalf("após confirmar, nada deveria mudar: %q", b)
	}
	// Nothing pending: no systemctl at all.
	cmds = nil
	ConfirmUpdate(target, func(n string, a ...string) error { cmds = append(cmds, []string{n}); return nil })
	if len(cmds) != 0 {
		t.Errorf("sem atualização pendente não deveria chamar nada: %v", cmds)
	}
}

func TestArmRollbackCommand(t *testing.T) {
	var cmds []string
	run := func(n string, a ...string) error { cmds = append(cmds, n+" "+strings.Join(a, " ")); return nil }
	if err := ArmRollback("/usr/local/bin/brpanel-agent", 90*time.Second, run); err != nil {
		t.Fatal(err)
	}
	last := cmds[len(cmds)-1]
	for _, want := range []string{"systemd-run", "--unit=" + RollbackUnit, "--on-active=90s", "mv -f '/usr/local/bin/brpanel-agent.prev'"} {
		if !strings.Contains(last, want) {
			t.Errorf("falta %q em %q", want, last)
		}
	}
	// A path that could break out of the quoting is refused before anything runs.
	cmds = nil
	for _, bad := range []string{"/x'; rm -rf /; '", "relativo", "/a b", "/a$(id)"} {
		if err := ArmRollback(bad, time.Minute, run); err == nil {
			t.Errorf("caminho %q deveria ser recusado", bad)
		}
	}
	if len(cmds) != 0 {
		t.Errorf("caminho recusado executou algo: %v", cmds)
	}
	if err := ArmRollback("/usr/local/bin/brpanel-agent", time.Minute, func(string, ...string) error { return errors.New("x") }); err == nil {
		t.Error("falha do systemd-run deveria aparecer")
	}
}

func TestRunWithConfirmsHealthyTunnel(t *testing.T) {
	old := confirmAfter
	confirmAfter = 200 * time.Millisecond
	t.Cleanup(func() { confirmAfter = old })
	hub, reg, addr := startHub(t)
	tok := invite(reg, "srv2")
	dir := t.TempDir()
	if _, err := Join(context.Background(), dir, addr, hub.ID.Pin(), tok, node.Hello{OS: "linux", Arch: "amd64"}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	healthy := make(chan struct{}, 4)
	go func() {
		_ = RunWith(ctx, dir, func(c Config) http.Handler {
			return Handler(node.Local{}, Policy{Roots: c.Roots, Hello: node.Hello{Name: c.Name}})
		}, func() { healthy <- struct{}{} })
	}()
	select {
	case <-healthy:
	case <-time.After(10 * time.Second):
		t.Fatal("o túnel estável não confirmou a atualização")
	}
}
