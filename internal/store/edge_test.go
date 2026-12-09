package store

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"testing"
)

func TestValidateEdge(t *testing.T) {
	ok := []struct {
		edge, node, domain string
	}{
		{"", "", ""},
		{"", "srv2", "app.example.com"},
		{EdgePanel, "", ""},
		{EdgePanel, "srv2", "app.example.com"},
		{EdgeNode, "srv2", "app.example.com"},
	}
	for _, tc := range ok {
		if err := ValidateEdge(tc.edge, tc.node, tc.domain); err != nil {
			t.Errorf("ValidateEdge(%q, %q, %q) deveria valer: %v", tc.edge, tc.node, tc.domain, err)
		}
	}

	bad := []struct {
		edge, node, domain string
	}{
		{EdgeNode, "", "app.example.com"}, // local app cannot use node edge
		{EdgeNode, "srv2", ""},            // node edge requires a domain
		{EdgeNode, "", ""},
		{"outro", "srv2", "app.example.com"},
		{"NODE", "srv2", "app.example.com"},
		{"node\n", "srv2", "app.example.com"},
	}
	for _, tc := range bad {
		if ValidateEdge(tc.edge, tc.node, tc.domain) == nil {
			t.Errorf("ValidateEdge(%q, %q, %q) deveria ser recusado", tc.edge, tc.node, tc.domain)
		}
	}
}

func TestAppEdgeCreateUpdateAndSetNode(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "edge.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	// Invalid edge is rejected on Create.
	if err := s.Create(App{Name: "badlocal", Repo: "https://github.com/o/r", Branch: "main", StartCmd: "x", Port: 3001, Domain: "a.example.com", Edge: EdgeNode}); err == nil {
		t.Fatal("Create com edge=node sem servidor remoto deveria falhar")
	}
	if err := s.Create(App{Name: "baddom", Repo: "https://github.com/o/r", Branch: "main", StartCmd: "x", Port: 3002, Node: "srv2", Edge: EdgeNode}); err == nil {
		t.Fatal("Create com edge=node sem domínio deveria falhar")
	}

	a := App{Name: "loja", Repo: "https://github.com/o/r", Branch: "main", StartCmd: "x", Port: 3003, Domain: "loja.example.com", Node: "srv2", Edge: EdgeNode}
	if err := s.Create(a); err != nil {
		t.Fatal(err)
	}
	got, ok := s.Get("loja")
	if !ok || got.Edge != EdgeNode || !got.EdgeOnNode() {
		t.Fatalf("Get após Create: %+v %v", got, ok)
	}

	// Clearing domain while Edge == node must fail on UpdateConfig.
	bad := got
	bad.Domain = ""
	if err := s.UpdateConfig(bad); err == nil {
		t.Fatal("UpdateConfig removendo domínio com edge=node deveria falhar")
	}

	// Switching edge to panel works.
	got.Edge = EdgePanel
	if err := s.UpdateConfig(got); err != nil {
		t.Fatal(err)
	}
	got, _ = s.Get("loja")
	if got.Edge != EdgePanel || got.EdgeOnNode() {
		t.Fatalf("Get após UpdateConfig(panel): %+v", got)
	}

	// Switch back to node, then move app to panel server: SetNode clears Edge.
	got.Edge = EdgeNode
	if err := s.UpdateConfig(got); err != nil {
		t.Fatal(err)
	}
	if err := s.SetNode("loja", ""); err != nil {
		t.Fatal(err)
	}
	got, _ = s.Get("loja")
	if got.Node != "" || got.Edge != "" || got.EdgeOnNode() {
		t.Fatalf("SetNode(\"\") deveria limpar Edge: %+v", got)
	}
}

// A database at the version before apps.edge gets the column with an empty default on every app.
func TestMigrationAddsAppEdge(t *testing.T) {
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
	if _, err := old.Exec(`INSERT INTO apps (name, repo, branch, build_cmd, start_cmd, port, domain, auto_deploy, env, status, node, created_at) VALUES ('velho', 'https://github.com/o/r', 'main', '', 'x', 3001, 'velho.example.com', 0, '', 'deployed', 'srv2', 1)`); err != nil {
		t.Fatal(err)
	}
	old.Close()

	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	a, ok := s.Get("velho")
	if !ok || a.Edge != "" || a.EdgeOnNode() || a.Status != StatusDeployed {
		t.Fatalf("app antiga após migração: %+v %v", a, ok)
	}
	a.Edge = EdgeNode
	if err := s.UpdateConfig(a); err != nil {
		t.Fatalf("UpdateConfig após migração: %v", err)
	}
	if got, _ := s.Get("velho"); got.Edge != EdgeNode {
		t.Fatalf("Edge não persistiu: %+v", got)
	}
	var v int
	if err := s.db.QueryRow(`PRAGMA user_version`).Scan(&v); err != nil || v != len(migrations) {
		t.Errorf("user_version = %d, quero %d", v, len(migrations))
	}
}
