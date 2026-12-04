package store

import (
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
)

func TestProjectsLifecycle(t *testing.T) {
	s, _ := newTestStore(t)
	if got := s.ListProjects(); len(got) != 0 {
		t.Fatalf("banco novo com projetos: %+v", got)
	}
	if err := s.CreateProject(Project{Name: "loja", Title: "Loja da Ana", Description: "site e API"}); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateProject(Project{Name: "blog"}); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateProject(Project{Name: "loja"}); !errors.Is(err, ErrExists) {
		t.Errorf("nome repetido: %v", err)
	}
	p, ok := s.GetProject("loja")
	if !ok || p.Title != "Loja da Ana" || p.Description != "site e API" || p.CreatedAt.IsZero() {
		t.Fatalf("projeto: %+v %v", p, ok)
	}
	if _, ok := s.GetProject("nada"); ok {
		t.Error("projeto inexistente encontrado")
	}
	if l := s.ListProjects(); len(l) != 2 || l[0].Name != "blog" || l[1].Name != "loja" {
		t.Errorf("lista fora de ordem: %+v", l)
	}
	if err := s.UpdateProject("loja", "Loja", ""); err != nil {
		t.Fatal(err)
	}
	if p, _ := s.GetProject("loja"); p.Title != "Loja" || p.Description != "" {
		t.Errorf("edição: %+v", p)
	}
	if err := s.UpdateProject("nada", "x", ""); !errors.Is(err, ErrNotFound) {
		t.Errorf("editar inexistente: %v", err)
	}

	// A project may share its name with an app: projects have their own name space.
	if err := s.Create(App{Name: "loja", Repo: "https://github.com/o/r", Branch: "main", StartCmd: "x", Port: 3001, Project: "loja"}); err != nil {
		t.Fatal(err)
	}
	if err := s.Create(App{Name: "orfa", Repo: "https://github.com/o/r", Branch: "main", StartCmd: "x", Port: 3002, Project: "nada"}); !errors.Is(err, ErrNoProject) {
		t.Errorf("app em projeto inexistente: %v", err)
	}
	if err := s.CreateDatabase(Database{Name: "pg", Kind: "postgres", Port: 5433, Username: "u", Password: "p", Project: "loja"}); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateDatabase(Database{Name: "pg2", Kind: "postgres", Port: 5434, Username: "u", Password: "p", Project: "nada"}); !errors.Is(err, ErrNoProject) {
		t.Errorf("banco em projeto inexistente: %v", err)
	}
	if a, _ := s.Get("loja"); a.Project != "loja" {
		t.Errorf("projeto da app: %q", a.Project)
	}
	if d, _ := s.GetDatabase("pg"); d.Project != "loja" {
		t.Errorf("projeto do banco: %q", d.Project)
	}
	if l := s.ListDatabases(); len(l) != 1 || l[0].Project != "loja" {
		t.Errorf("lista de bancos: %+v", l)
	}

	// An edit of the app never moves it out of its project.
	a, _ := s.Get("loja")
	a.Project, a.BuildCmd = "", "npm run build"
	if err := s.UpdateConfig(a); err != nil {
		t.Fatal(err)
	}
	if a, _ := s.Get("loja"); a.Project != "loja" || a.BuildCmd != "npm run build" {
		t.Errorf("UpdateConfig mexeu no projeto: %+v", a)
	}

	// Deleting a project with services is refused, with the counts.
	var inUse *ProjectInUseError
	if err := s.DeleteProject("loja"); !errors.As(err, &inUse) || inUse.Apps != 1 || inUse.Databases != 1 {
		t.Fatalf("apagar projeto com serviços: %v", err)
	}
	if _, ok := s.Get("loja"); !ok {
		t.Fatal("a app sumiu")
	}

	// Moving between projects, and out of them.
	if err := s.SetAppProject("loja", "blog"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetAppProject("loja", "nada"); !errors.Is(err, ErrNoProject) {
		t.Errorf("mover para projeto inexistente: %v", err)
	}
	if err := s.SetAppProject("nada", "blog"); !errors.Is(err, ErrNotFound) {
		t.Errorf("mover app inexistente: %v", err)
	}
	if err := s.SetDatabaseProject("pg", ""); err != nil {
		t.Fatal(err)
	}
	if err := s.SetDatabaseProject("nada", ""); !errors.Is(err, ErrNotFound) {
		t.Errorf("mover banco inexistente: %v", err)
	}
	if a, _ := s.Get("loja"); a.Project != "blog" {
		t.Errorf("app não mudou de projeto: %q", a.Project)
	}
	if d, _ := s.GetDatabase("pg"); d.Project != "" {
		t.Errorf("banco não saiu do projeto: %q", d.Project)
	}
	if err := s.DeleteProject("loja"); err != nil {
		t.Fatalf("apagar projeto vazio: %v", err)
	}
	if err := s.DeleteProject("loja"); !errors.Is(err, ErrNotFound) {
		t.Errorf("apagar de novo: %v", err)
	}
	if err := s.DeleteProject("blog"); !errors.As(err, &inUse) || inUse.Apps != 1 || inUse.Databases != 0 {
		t.Errorf("blog ainda tem a app: %v", err)
	}
}

// A database at the version before projects gets the table and an empty project on every app and
// database.
func TestMigrationAddsProjects(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	old, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	prev := len(migrations) - 1 // the projects migration is the newest one
	for _, m := range migrations[:prev] {
		if _, err := old.Exec(m); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := old.Exec(fmt.Sprintf("PRAGMA user_version = %d", prev)); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO apps (name, repo, branch, build_cmd, start_cmd, port, domain, auto_deploy, env, status, created_at) VALUES ('velho', 'https://github.com/o/r', 'main', '', 'x', 3001, '', 0, '', 'deployed', 1)`,
		`INSERT INTO databases (name, kind, port, username, password, created_at) VALUES ('pg', 'postgres', 5433, 'u', 'p', 1)`,
	} {
		if _, err := old.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	old.Close()

	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if a, ok := s.Get("velho"); !ok || a.Project != "" || a.Status != StatusDeployed {
		t.Fatalf("app antiga: %+v %v", a, ok)
	}
	if d, ok := s.GetDatabase("pg"); !ok || d.Project != "" {
		t.Fatalf("banco antigo: %+v %v", d, ok)
	}
	if l := s.ListProjects(); len(l) != 0 {
		t.Errorf("projetos: %+v", l)
	}
	if err := s.CreateProject(Project{Name: "p1"}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetAppProject("velho", "p1"); err != nil {
		t.Fatal(err)
	}
	var v int
	if err := s.db.QueryRow(`PRAGMA user_version`).Scan(&v); err != nil || v != len(migrations) {
		t.Errorf("user_version = %d, quero %d", v, len(migrations))
	}
}
