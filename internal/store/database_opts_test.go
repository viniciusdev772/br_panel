package store

import (
	"path/filepath"
	"testing"
)

func TestDatabaseVersionExtensionsAndLimits(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.CreateDatabase(Database{Name: "pg", Kind: "postgres", Port: 5433, Username: "postgres", Password: "x", DBName: "app", Version: "17", Extensions: "pgvector,pg_trgm", MemoryMB: 512, CPUPercent: 150}); err != nil {
		t.Fatal(err)
	}
	// one created before the fields existed: the zero values mean "the system's version, no limit"
	if _, err := s.db.Exec(`INSERT INTO databases (name, kind, port, username, password, dbname, public, status, backup_schedule, created_at) VALUES ('velho','postgres',5434,'postgres','x','app',0,'ready','off',1)`); err != nil {
		t.Fatal(err)
	}
	s.Close()
	if s, err = Open(path); err != nil { // reopening applies nothing twice
		t.Fatal(err)
	}
	defer s.Close()
	got, _ := s.GetDatabase("pg")
	if got.Version != "17" || got.Extensions != "pgvector,pg_trgm" || got.MemoryMB != 512 || got.CPUPercent != 150 {
		t.Errorf("%+v", got)
	}
	old, _ := s.GetDatabase("velho")
	if old.Version != "" || old.Extensions != "" || old.MemoryMB != 0 || old.CPUPercent != 0 {
		t.Errorf("banco antigo: %+v", old)
	}
	if err := s.SetDatabaseLimits("pg", 0, 0); err != nil {
		t.Fatal(err)
	}
	if err := s.SetDatabaseExtensions("pg", "citext"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetDatabaseVersion("velho", "16"); err != nil {
		t.Fatal(err)
	}
	got, _ = s.GetDatabase("pg")
	old, _ = s.GetDatabase("velho")
	if got.MemoryMB != 0 || got.CPUPercent != 0 || got.Extensions != "citext" || old.Version != "16" {
		t.Errorf("%+v %+v", got, old)
	}
}
