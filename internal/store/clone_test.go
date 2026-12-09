package store

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"testing"
)

func TestAppClonedFromAndTransferDomain(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "clone.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	src := App{
		Name: "loja", Repo: "https://github.com/o/r", Branch: "main", StartCmd: "x",
		Port: 3001, Domain: "loja.example.com", Node: "srv2", Edge: EdgeNode,
	}
	if err := s.Create(src); err != nil {
		t.Fatal(err)
	}
	if err := s.SetWeb("loja", Web{
		Domains: []WebDomain{{Name: "www.loja.example.com", To: "loja.example.com", Permanent: true}},
	}); err != nil {
		t.Fatal(err)
	}

	// A clone on another remote server may inherit EdgeNode before receiving a domain.
	clone := App{
		Name: "loja-teste", Repo: "https://github.com/o/r", Branch: "main", StartCmd: "x",
		Port: 3001, Domain: "", Node: "srv3", Edge: EdgeNode, ClonedFrom: "loja",
	}
	if err := s.Create(clone); err != nil {
		t.Fatalf("Create clone com EdgeNode sem domínio falhou: %v", err)
	}
	gotClone, ok := s.Get("loja-teste")
	if !ok || gotClone.ClonedFrom != "loja" || gotClone.Edge != EdgeNode {
		t.Fatalf("Get clone: %+v %v", gotClone, ok)
	}

	// A local clone still cannot use EdgeNode.
	badLocal := App{Name: "bad-clone", Repo: "https://github.com/o/r", Branch: "main", StartCmd: "x", Port: 3002, Edge: EdgeNode, ClonedFrom: "loja"}
	if err := s.Create(badLocal); err == nil {
		t.Fatal("clone local com EdgeNode deveria ser recusado")
	}

	// TransferDomain atomically moves main domain + extra domains from src to clone.
	if err := s.TransferDomain("loja", "loja-teste"); err != nil {
		t.Fatalf("TransferDomain: %v", err)
	}
	gotSrc, _ := s.Get("loja")
	gotClone, _ = s.Get("loja-teste")
	if gotSrc.Domain != "" || len(gotSrc.Web.Domains) != 0 || gotSrc.Edge != "" {
		t.Fatalf("origem após TransferDomain: %+v", gotSrc)
	}
	if gotClone.Domain != "loja.example.com" || len(gotClone.Web.Domains) != 1 || gotClone.Web.Domains[0].Name != "www.loja.example.com" || gotClone.Edge != EdgeNode {
		t.Fatalf("clone após TransferDomain: %+v", gotClone)
	}
}

func TestMigrationAddsClonedFrom(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	old, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	prev := len(migrations) - 1
	for _, m := range migrations[:prev] {
		if _, err := old.Exec(m); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := old.Exec(fmt.Sprintf("PRAGMA user_version = %d", prev)); err != nil {
		t.Fatal(err)
	}
	if _, err := old.Exec(`INSERT INTO apps (name, repo, branch, build_cmd, start_cmd, port, domain, auto_deploy, env, status, created_at) VALUES ('velho', 'https://github.com/o/r', 'main', '', 'x', 3001, '', 0, '', 'deployed', 1)`); err != nil {
		t.Fatal(err)
	}
	old.Close()

	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	a, ok := s.Get("velho")
	if !ok || a.ClonedFrom != "" || a.Status != StatusDeployed {
		t.Fatalf("app antiga após migração: %+v %v", a, ok)
	}
	var v int
	if err := s.db.QueryRow(`PRAGMA user_version`).Scan(&v); err != nil || v != len(migrations) {
		t.Errorf("user_version = %d, quero %d", v, len(migrations))
	}
}
