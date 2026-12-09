package store

import (
	"errors"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func openLBTestStore(t *testing.T) *Store {
	t.Helper()
	st, err := Open(filepath.Join(t.TempDir(), "lb.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

func seedLBApp(t *testing.T, st *Store, a App) {
	t.Helper()
	if a.Repo == "" {
		a.Repo = "https://github.com/o/r.git"
	}
	if a.Branch == "" {
		a.Branch = "main"
	}
	if a.Runtime == "" {
		a.Runtime = RuntimeDocker
	}
	if err := st.Create(a); err != nil {
		t.Fatalf("Create(%s): %v", a.Name, err)
	}
}

func TestLBMigrationAddsTables(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mig.db")
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	prev := len(migrations) - 1
	if _, err := st.db.Exec(`DROP TABLE lb_members; DROP TABLE lb_groups; PRAGMA user_version = ` + strconv.Itoa(prev)); err != nil {
		t.Fatal(err)
	}
	st.Close()

	st2, err := Open(path)
	if err != nil {
		t.Fatalf("reopen after migration: %v", err)
	}
	defer st2.Close()
	if got := st2.ListLBGroups(); len(got) != 0 {
		t.Fatalf("expected empty groups, got %+v", got)
	}
}

func TestLBGroupLifecycleAndInvariants(t *testing.T) {
	st := openLBTestStore(t)

	seedLBApp(t, st, App{Name: "api", Domain: "api.example.com", Node: "srv1", Edge: EdgeNode, Port: 3100})
	seedLBApp(t, st, App{Name: "api-srv2", Node: "srv2", Edge: EdgeNode, ClonedFrom: "api", Port: 3100})
	seedLBApp(t, st, App{Name: "api-srv3", Node: "srv3", Edge: EdgeNode, ClonedFrom: "api", Port: 3100})
	seedLBApp(t, st, App{Name: "api-dupnode", Node: "srv2", Edge: EdgeNode, ClonedFrom: "api", Port: 3200})
	seedLBApp(t, st, App{Name: "api-panel", Node: "srv4", Edge: EdgePanel, ClonedFrom: "api", Port: 3100})
	seedLBApp(t, st, App{Name: "other", Domain: "other.example.com", Node: "srv4", Edge: EdgeNode, Port: 3300})
	seedLBApp(t, st, App{Name: "other-panel", Domain: "panel.example.com", Node: "srv4", Edge: EdgePanel, Port: 3400})

	// Adding first clone auto-creates group with leader + clone.
	g, err := st.AddLBMember("api.example.com", "api-srv2")
	if err != nil {
		t.Fatalf("AddLBMember clone1: %v", err)
	}
	if g.Domain != "api.example.com" || g.Leader != "api" || len(g.Members) != 2 {
		t.Fatalf("grupo inesperado: %+v", g)
	}
	if !g.Members[0].Leader || g.Members[0].App != "api" || g.Members[1].Leader || g.Members[1].App != "api-srv2" {
		t.Errorf("membros inesperados: %+v", g.Members)
	}

	// Adding a third member on a distinct server succeeds.
	g, err = st.AddLBMember("API.EXAMPLE.COM.", "api-srv3")
	if err != nil || len(g.Members) != 3 {
		t.Fatalf("AddLBMember clone2: %+v %v", g, err)
	}

	// Lookup helpers.
	if dom, ok := st.LBGroupOfApp("api-srv2"); !ok || dom != "api.example.com" {
		t.Errorf("LBGroupOfApp = %q, %v", dom, ok)
	}
	if list := st.ListLBGroups(); len(list) != 1 || len(list[0].Members) != 3 {
		t.Errorf("ListLBGroups = %+v", list)
	}

	// Invariant rejections:
	if _, err := st.AddLBMember("api.example.com", "api-srv2"); !errors.Is(err, ErrExists) {
		t.Errorf("duplicado: err = %v", err)
	}
	if _, err := st.AddLBMember("api.example.com", "api-dupnode"); err == nil || !strings.Contains(err.Error(), "srv2") {
		t.Errorf("mesmo servidor deveria falhar: err = %v", err)
	}
	if _, err := st.AddLBMember("api.example.com", "api-panel"); err == nil || !strings.Contains(err.Error(), "edge=node") {
		t.Errorf("edge=panel deveria falhar: err = %v", err)
	}
	if _, err := st.AddLBMember("api.example.com", "other"); err == nil || !strings.Contains(err.Error(), "clone") {
		t.Errorf("app não clone deveria falhar: err = %v", err)
	}
	if _, err := st.AddLBMember("missing.example.com", "api-srv2"); err == nil {
		t.Error("domínio desconhecido deveria falhar")
	}
	if _, err := st.AddLBMember("panel.example.com", "other-panel"); err == nil || !strings.Contains(err.Error(), "edge=node") {
		t.Errorf("líder sem edge=node deveria falhar: err = %v", err)
	}
	if _, err := st.AddLBMember("api.example.com", "naoexiste"); !errors.Is(err, ErrNotFound) {
		t.Errorf("app ausente: err = %v", err)
	}

	// Leader cannot be removed while other members remain.
	if err := st.RemoveLBMember("api.example.com", "api"); err == nil || !strings.Contains(err.Error(), "líder") {
		t.Errorf("remover líder com outros membros deveria falhar: err = %v", err)
	}

	// Removing clones works.
	if err := st.RemoveLBMember("api.example.com", "api-srv3"); err != nil {
		t.Fatalf("RemoveLBMember clone2: %v", err)
	}
	// Promoting api-srv2 transfers domain ownership, making api-srv2 the new leader so api can be removed.
	if err := st.TransferDomain("api", "api-srv2"); err != nil {
		t.Fatalf("TransferDomain: %v", err)
	}
	if err := st.RemoveLBMember("api.example.com", "api-srv2"); err == nil || !strings.Contains(err.Error(), "líder") {
		t.Errorf("novo líder com outro membro não pode sair: err = %v", err)
	}
	if err := st.RemoveLBMember("api.example.com", "api"); err != nil {
		t.Fatalf("antigo líder agora pode sair: %v", err)
	}
	// Removing the last remaining member removes the group itself.
	if err := st.RemoveLBMember("api.example.com", "api-srv2"); err != nil {
		t.Fatalf("remover último membro: %v", err)
	}
	if _, ok := st.GetLBGroup("api.example.com"); ok {
		t.Error("grupo vazio deveria ter sido removido")
	}
}

func TestDeleteAppRemovesLBMember(t *testing.T) {
	st := openLBTestStore(t)
	seedLBApp(t, st, App{Name: "web", Domain: "web.example.com", Node: "srv1", Edge: EdgeNode, Port: 3100})
	seedLBApp(t, st, App{Name: "web-srv2", Node: "srv2", Edge: EdgeNode, ClonedFrom: "web", Port: 3100})
	if _, err := st.AddLBMember("web.example.com", "web-srv2"); err != nil {
		t.Fatal(err)
	}
	if err := st.Delete("web-srv2"); err != nil {
		t.Fatal(err)
	}
	g, ok := st.GetLBGroup("web.example.com")
	if !ok || len(g.Members) != 1 || g.Members[0].App != "web" {
		t.Errorf("após apagar clone, grupo = %+v, ok=%v", g, ok)
	}
}
