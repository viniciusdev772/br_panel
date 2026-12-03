package server

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/viniciusdev772/br_panel/internal/cli"
	"github.com/viniciusdev772/br_panel/internal/store"
)

func TestCLIMoveDrainUpdate(t *testing.T) {
	s, h := newTestServer(t)
	setup(t, s, h, nil)
	if err := s.store.Create(store.App{Name: "web", Repo: "https://github.com/o/r", Branch: "main", StartCmd: "x", Port: 3001, Replicas: 1}); err != nil {
		t.Fatal(err)
	}
	if err := s.store.AddNode(store.Node{Name: "srv9", CertFP: "fp9"}); err != nil {
		t.Fatal(err)
	}

	refused := func(wantCode int, wantIn string, args ...string) {
		t.Helper()
		code, out, errs := runCLI(t, s, "", args...)
		if code != wantCode || out != "" || !strings.Contains(errs, wantIn) {
			t.Errorf("%v: code %d (want %d), out %q, err %q (want %q)", args, code, wantCode, out, errs, wantIn)
		}
	}

	// apps move: missing --to, missing name, invalid and unknown names, unknown server.
	refused(2, "USO:", "apps", "move", "web")
	refused(2, "USO:", "apps", "move", "--to", "srv9")
	refused(1, "ERRO:", "apps", "move", "nope", "--to", "srv9")
	refused(1, "ERRO:", "apps", "move", "X;y", "--to", "srv9")
	refused(1, "inválido", "apps", "move", "web", "--to", "a b;rm")
	code, out, errs := runCLI(t, s, "", "apps", "move", "web", "--to", "naoexiste")
	if code != 1 || out != "" || !strings.HasPrefix(errs, "ERRO:") {
		t.Errorf("move para servidor inexistente: %d %s %s", code, out, errs)
	}
	if a, _ := s.store.Get("web"); a.Node != "" {
		t.Fatalf("a app mudou de servidor numa recusa: %q", a.Node)
	}

	// drain: needs --yes; unknown, invalid and self targets are refused.
	refused(2, "--yes", "servers", "drain", "srv9")
	refused(2, "USO:", "servers", "drain")
	refused(1, "não encontrado", "servers", "drain", "naoexiste", "--yes")
	refused(1, "inválido", "servers", "drain", "X;y", "--yes")
	refused(1, "próprio servidor", "servers", "drain", "srv9", "--to", "srv9", "--yes")
	refused(1, "destino", "servers", "drain", "srv9", "--to", "naoexiste", "--yes")
	// Nothing to move in an empty server: a plain answer, exit 0.
	code, out, errs = runCLI(t, s, "", "servers", "drain", "srv9", "--yes")
	if code != 0 || !strings.HasPrefix(out, "OK:") || !strings.Contains(out, "vazio") {
		t.Errorf("drain de servidor vazio: %d %s %s", code, out, errs)
	}
	_, out, _ = runCLI(t, s, "", "servers", "drain", "srv9", "--yes", "--json")
	var j struct {
		OK      bool   `json:"ok"`
		Message string `json:"message"`
	}
	if json.Unmarshal([]byte(out), &j) != nil || !j.OK || j.Message == "" {
		t.Errorf("drain --json: %s", out)
	}

	// update: unknown server, then one without contact.
	refused(2, "USO:", "servers", "update")
	refused(1, "não encontrado", "servers", "update", "naoexiste")
	refused(1, "sem contato", "servers", "update", "srv9")
	refused(1, "ERRO:", "servers", "update", "X;y")

	// create with --node: unknown server and invalid name are refused and nothing is created.
	code, out, errs = runCLI(t, s, "", "apps", "create", "--repo", "https://github.com/o/r2", "--name", "outra", "--node", "naoexiste")
	if code != 1 || !strings.HasPrefix(errs, "ERRO:") {
		t.Errorf("create --node inexistente: %d %s %s", code, out, errs)
	}
	if _, ok := s.store.Get("outra"); ok {
		t.Error("a app foi criada apesar do servidor inexistente")
	}
	if code, _, errs = runCLI(t, s, "", "dbs", "create", "--kind", "postgres", "--name", "pgx", "--node", "naoexiste"); code != 1 || !strings.HasPrefix(errs, "ERRO:") {
		t.Errorf("dbs create --node inexistente: %d %s", code, errs)
	}
	if code, _, errs = runCLI(t, s, "", "dbs", "create", "--kind", "postgres", "--name", "pgx", "--node", "a b"); code != 1 || !strings.Contains(errs, "inválido") {
		t.Errorf("dbs create --node inválido: %d %s", code, errs)
	}

	// list/show: the server column only appears when some app is not local.
	_, out, _ = runCLI(t, s, "", "apps", "list")
	if strings.Contains(out, "SERVIDOR") {
		t.Errorf("coluna SERVIDOR sem app remota: %s", out)
	}
	if err := s.store.SetNode("web", "srv9"); err != nil {
		t.Fatal(err)
	}
	_, out, _ = runCLI(t, s, "", "apps", "list")
	if !strings.Contains(out, "SERVIDOR") || !strings.Contains(out, "srv9") {
		t.Errorf("apps list sem o servidor: %s", out)
	}
	_, out, _ = runCLI(t, s, "", "apps", "show", "web")
	if !strings.Contains(out, "servidor:") || !strings.Contains(out, "srv9") {
		t.Errorf("apps show sem o servidor: %s", out)
	}
	var in cli.AppInfo
	_, out, _ = runCLI(t, s, "", "apps", "show", "web", "--json")
	if json.Unmarshal([]byte(out), &in) != nil || in.Node != "srv9" {
		t.Errorf("apps show --json: %s", out)
	}

	// move back to this server works for an app never published (no deploy needed).
	code, out, errs = runCLI(t, s, "", "apps", "move", "web", "--to", "local")
	if code != 0 || !strings.HasPrefix(out, "OK:") {
		t.Fatalf("move para local: %d %s %s", code, out, errs)
	}
	if a, _ := s.store.Get("web"); a.Node != "" {
		t.Errorf("a app devia estar no servidor local: %q", a.Node)
	}
}
