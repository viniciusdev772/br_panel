package store

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"testing"
	"time"
)

// A database from before the servers' private network gets apps.node = ” (this server) and
// nodes without a WireGuard address.
func TestMigrationAddsNodeColumns(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	old, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	last := len(migrations) - 1 // the node migration is the newest one
	for _, m := range migrations[:last] {
		if _, err := old.Exec(m); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := old.Exec(fmt.Sprintf("PRAGMA user_version = %d", last)); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO apps (name, repo, branch, build_cmd, start_cmd, port, domain, auto_deploy, env, status, created_at) VALUES ('velho', 'https://github.com/o/r', 'main', '', 'x', 3001, '', 0, '', 'idle', 1)`,
		`INSERT INTO databases (name, kind, port, username, password, dbname, public, status, backup_schedule, created_at) VALUES ('pg', 'postgres', 5433, 'u', 'p', 'd', 0, 'ready', 'off', 1)`,
		`INSERT INTO nodes (name, cert_fp, created_at) VALUES ('srv2', 'fp', 1)`,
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
	if a, ok := s.Get("velho"); !ok || a.Node != "" || a.Remote() {
		t.Fatalf("app antiga: %+v %v", a, ok)
	}
	if d, ok := s.GetDatabase("pg"); !ok || d.Node != "" {
		t.Fatalf("banco antigo: %+v %v", d, ok)
	}
	if n, ok := s.GetNode("srv2"); !ok || n.WGIP != "" || n.WGPubKey != "" {
		t.Fatalf("servidor antigo: %+v %v", n, ok)
	}
}

func TestWireGuardAddresses(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	now := time.Now()
	for _, n := range []string{"a", "b", "c"} {
		if err := s.AddNode(Node{Name: n, CertFP: "fp-" + n, Created: now, LastSeen: now}); err != nil {
			t.Fatal(err)
		}
	}
	ipA, err := s.AssignWGIP("a")
	if err != nil || ipA != "10.77.0.2" {
		t.Fatalf("primeiro endereço: %q %v", ipA, err)
	}
	if again, _ := s.AssignWGIP("a"); again != ipA {
		t.Fatalf("o endereço deveria ser estável: %q", again)
	}
	ipB, _ := s.AssignWGIP("b")
	if ipB != "10.77.0.3" {
		t.Fatalf("segundo endereço: %q", ipB)
	}
	// A removed server frees its address for the next one.
	if err := s.DeleteNode("a"); err != nil {
		t.Fatal(err)
	}
	if ipC, _ := s.AssignWGIP("c"); ipC != "10.77.0.2" {
		t.Fatalf("endereço liberado deveria ser reaproveitado: %q", ipC)
	}
	if _, err := s.AssignWGIP("nada"); err == nil {
		t.Fatal("servidor inexistente deveria falhar")
	}
	if err := s.SetNodeWGKey("b", "chave"); err != nil {
		t.Fatal(err)
	}
	// Joining again keeps the address: the apps' upstreams point at it.
	if err := s.AddNode(Node{Name: "b", CertFP: "fp-b2", Created: now, LastSeen: now}); err != nil {
		t.Fatal(err)
	}
	if n, _ := s.GetNode("b"); n.WGIP != "10.77.0.3" || n.WGPubKey != "chave" {
		t.Fatalf("religar: %+v", n)
	}
}

// Ports are per machine: an app on another server neither blocks nor is blocked by this one's.
func TestUsedPortsPerServer(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.Create(App{Name: "aqui", Repo: "r", Branch: "main", Port: 3001}); err != nil {
		t.Fatal(err)
	}
	if err := s.Create(App{Name: "la", Repo: "r", Branch: "main", Port: 3005, Node: "srv2"}); err != nil {
		t.Fatal(err)
	}
	if a, _ := s.Get("la"); a.Node != "srv2" || !a.Remote() {
		t.Fatalf("servidor da app: %+v", a)
	}
	if u := s.UsedPorts(); !u[3001] || u[3005] {
		t.Fatalf("portas deste servidor: %v", u)
	}
	if u := s.UsedPortsOn("srv2"); u[3001] || !u[3005] {
		t.Fatalf("portas do srv2: %v", u)
	}
	if apps, _ := s.NodeApps("srv2"); len(apps) != 1 || apps[0] != "la" {
		t.Fatalf("apps do srv2: %v", apps)
	}
	// UpdateConfig never moves an app; SetNode does.
	a, _ := s.Get("la")
	a.Node = ""
	if err := s.UpdateConfig(a); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Get("la"); got.Node != "srv2" {
		t.Fatal("UpdateConfig não deveria mudar o servidor")
	}
	if err := s.SetNode("la", ""); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Get("la"); got.Node != "" {
		t.Fatal("SetNode deveria mudar o servidor")
	}
	if err := s.SetNode("nada", ""); err == nil {
		t.Fatal("app inexistente deveria falhar")
	}
}
