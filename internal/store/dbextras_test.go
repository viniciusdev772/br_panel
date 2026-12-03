package store

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/viniciusdev772/br_panel/internal/secretbox"
)

func TestDBPoolAndPITRRecords(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, d := range []Database{{Name: "pg", Kind: "postgres", Port: 5433}, {Name: "pgr", Kind: "postgres", Port: 5433, Node: "srv2"}} {
		if err := s.CreateDatabase(d); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.SetDBPool(DBPool{Name: "pg", Port: 6432, Size: 20, Status: PoolProvisioning}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetDBPool(DBPool{Name: "pgr", Port: 6432, Size: 20, Status: PoolReady}); err != nil {
		t.Fatal(err)
	}
	// Ports are per server: the pooler of "pg" blocks 6432 here, the other one blocks it there.
	if !s.UsedPorts()[6432] || !s.UsedPortsOn("srv2")[6432] || s.UsedPortsOn("srv3")[6432] {
		t.Errorf("portas: %v %v", s.UsedPorts()[6432], s.UsedPortsOn("srv2")[6432])
	}
	if d, _ := s.GetDatabase("pg"); d.PoolPort != 6432 {
		t.Errorf("PoolPort de GetDatabase: %d", d.PoolPort)
	}
	got := map[string]int{}
	for _, d := range s.ListDatabases() {
		got[d.Name] = d.PoolPort
	}
	if got["pg"] != 6432 || got["pgr"] != 6432 {
		t.Errorf("PoolPort de ListDatabases: %v", got)
	}
	s.SetDBPoolStatus("pg", PoolFailed, "boom")
	if p, _ := s.GetDBPool("pg"); p.Status != PoolFailed || p.Error != "boom" {
		t.Errorf("status: %+v", p)
	}

	// The cipher is sealed at rest and needs the panel's key.
	p := DBPITR{Name: "pg", Destination: "nuvem", RetentionFull: 2, Cipher: "cifra-de-exemplo-bem-longa-123", Status: PITRProvisioning}
	if err := s.SetDBPITR(p); !errors.Is(err, ErrNoKey) {
		t.Errorf("sem chave: %v", err)
	}
	box, err := secretbox.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s.UseKey(box)
	if err := s.SetDBPITR(p); err != nil {
		t.Fatal(err)
	}
	var col string
	if err := s.db.QueryRow(`SELECT cipher FROM db_pitr WHERE name = 'pg'`).Scan(&col); err != nil || strings.Contains(col, p.Cipher) || !strings.HasPrefix(col, secretbox.Prefix) {
		t.Errorf("a cifra deve estar selada: %q %v", col, err)
	}
	if g, ok := s.GetDBPITR("pg"); !ok || g.Cipher != p.Cipher || g.Status != PITRProvisioning {
		t.Errorf("leitura: %+v %v", g, ok)
	}
	if len(s.ListDBPITR()) != 0 {
		t.Error("só os prontos entram na agenda")
	}
	s.SetDBPITRStatus("pg", PITRReady, "")
	now := time.Now()
	s.SetDBPITRRan("pg", "full", now)
	s.SetDBPITRRan("pg", "diff", now.Add(time.Hour))
	l := s.ListDBPITR()
	if len(l) != 1 || l[0].LastFull.Unix() != now.Unix() || l[0].LastDiff.Unix() != now.Add(time.Hour).Unix() {
		t.Errorf("agenda: %+v", l)
	}
	// Deleting the database removes both records in the same transaction.
	if err := s.DeleteDatabase("pg"); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.GetDBPool("pg"); ok {
		t.Error("o pooler deveria sumir")
	}
	if _, ok := s.GetDBPITR("pg"); ok {
		t.Error("o histórico deveria sumir")
	}
}
