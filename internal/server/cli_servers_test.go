package server

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/viniciusdev772/br_panel/internal/cli"
	"github.com/viniciusdev772/br_panel/internal/store"
)

func TestCLIServers(t *testing.T) {
	s, h := newTestServer(t)
	setup(t, s, h, nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s.runCtx = ctx
	set := s.settings()
	set.PublicIP = "127.0.0.1"
	set.ClusterPort = itoa(freePort(t))
	if err := s.applySettings(set); err != nil {
		t.Fatal(err)
	}

	// list: only this server, in the table and in JSON.
	code, out, errs := runCLI(t, s, "", "servers", "list")
	if code != 0 || !strings.Contains(out, "local (este)") || !strings.Contains(out, "ligado") || !strings.Contains(out, "NOME") {
		t.Fatalf("servers list: %d\n%s%s", code, out, errs)
	}
	var in cli.ServersInfo
	_, out, _ = runCLI(t, s, "", "servers", "list", "--json")
	if err := json.Unmarshal([]byte(out), &in); err != nil || len(in.Servers) != 1 || !in.Servers[0].Local || in.Servers[0].Host == nil || in.Pending == nil {
		t.Fatalf("servers list --json: %v %s", err, out)
	}

	// invite: command and expiry, then the invitation shows up as pending.
	code, out, errs = runCLI(t, s, "", "servers", "invite", "srv2")
	if code != 0 || !strings.HasPrefix(out, "OK:") || !strings.Contains(out, "/agent/install.sh") || !strings.Contains(out, "127.0.0.1:") {
		t.Fatalf("servers invite: %d\n%s%s", code, out, errs)
	}
	_, out, _ = runCLI(t, s, "", "servers", "list")
	if !strings.Contains(out, "Convites pendentes") || !strings.Contains(out, "srv2") {
		t.Errorf("convite pendente não aparece: %s", out)
	}
	code, out, errs = runCLI(t, s, "", "servers", "invite", "srv3", "--json")
	var inv cli.ServerInvite
	if code != 0 || json.Unmarshal([]byte(out), &inv) != nil || !inv.OK || inv.Command == "" || inv.Expires == "" {
		t.Fatalf("invite --json: %d %s%s", code, out, errs)
	}

	// invite refused: invalid name, the local server, a name already taken, no argument.
	for _, bad := range []string{"X", "a b", "srv2;rm", "local"} {
		code, out, errs = runCLI(t, s, "", "servers", "invite", bad)
		if code != 1 || !strings.HasPrefix(errs, "ERRO:") || out != "" {
			t.Errorf("invite %q: %d\n%s%s", bad, code, out, errs)
		}
	}
	if err := s.store.AddNode(store.Node{Name: "srv9", CertFP: "fp9"}); err != nil {
		t.Fatal(err)
	}
	if code, _, errs = runCLI(t, s, "", "servers", "invite", "srv9"); code != 1 || !strings.Contains(errs, "Já existe") {
		t.Errorf("invite duplicado: %d %s", code, errs)
	}
	if code, _, errs = runCLI(t, s, "", "servers", "invite"); code != 2 || !strings.Contains(errs, "USO:") {
		t.Errorf("invite sem nome: %d %s", code, errs)
	}

	// The local socket has no real Host: without a public IP the command is refused, not wrong.
	set = s.settings()
	set.PublicIP = ""
	if err := s.applySettings(set); err != nil {
		t.Fatal(err)
	}
	s.detectIP = func() (string, error) { return "", context.Canceled }
	if code, _, errs = runCLI(t, s, "", "servers", "invite", "srv4"); code != 1 || !strings.Contains(errs, "endereço público") {
		t.Errorf("invite sem IP: %d %s", code, errs)
	}

	// remove: needs --yes, then forgets the node; unknown names fail with a hint.
	if code, _, errs = runCLI(t, s, "", "servers", "remove", "srv9"); code != 2 || !strings.Contains(errs, "--yes") {
		t.Errorf("remove sem --yes: %d %s", code, errs)
	}
	if _, ok := s.store.GetNode("srv9"); !ok {
		t.Fatal("removeu sem confirmação")
	}
	if code, out, errs = runCLI(t, s, "", "servers", "remove", "srv9", "--yes"); code != 0 || !strings.HasPrefix(out, "OK:") {
		t.Fatalf("remove: %d\n%s%s", code, out, errs)
	}
	if _, ok := s.store.GetNode("srv9"); ok {
		t.Error("servidor continua cadastrado")
	}
	for _, bad := range []string{"srv9", "nope", "local", "X;y"} {
		code, _, errs = runCLI(t, s, "", "servers", "remove", bad, "--yes")
		if code != 1 || !strings.HasPrefix(errs, "ERRO:") {
			t.Errorf("remove %q: %d %s", bad, code, errs)
		}
	}
}
