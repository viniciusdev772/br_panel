package server

import (
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"github.com/viniciusdev772/br_panel/internal/store"
)

func TestDatabaseForwardRoutesAndRead(t *testing.T) {
	s, h := newTestServer(t)
	c := setup(t, s, h, nil)
	if err := s.store.CreateDatabase(store.Database{Name: "pg", Kind: "postgres", Port: 5433, Username: "postgres", Password: "pw", DBName: "app"}); err != nil {
		t.Fatal(err)
	}
	if err := s.store.CreateDatabase(store.Database{Name: "padrao", Kind: "postgres", Port: 5432, Username: "postgres", Password: "pw", DBName: "app"}); err != nil {
		t.Fatal(err)
	}

	for _, action := range []string{"forward-on", "forward-off"} {
		p := "/databases/pg/" + action
		if w := do(h, "POST", p, url.Values{}); w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/login" {
			t.Errorf("%s sem sessão: %d", p, w.Code)
		}
		if w := do(h, "POST", p, url.Values{}, c); w.Code != http.StatusForbidden {
			t.Errorf("%s sem CSRF: %d", p, w.Code)
		}
	}

	// the read says whether the forward applies and what the screen can offer
	var d dbDetail
	if err := json.Unmarshal(do(h, "GET", "/api/v1/databases/pg", nil, c).Body.Bytes(), &d); err != nil || !d.Forward.Possible || d.Forward.Active || d.Forward.Port != 5432 {
		t.Errorf("repasse do pg: %v %+v", err, d.Forward)
	}
	if err := json.Unmarshal(do(h, "GET", "/api/v1/databases/padrao", nil, c).Body.Bytes(), &d); err != nil || d.Forward.Possible {
		t.Errorf("banco que já usa a porta padrão não precisa do repasse: %v %+v", err, d.Forward)
	}
}

func TestDatabaseReadShowsActiveForward(t *testing.T) {
	s, h := newTestServer(t)
	c := setup(t, s, h, nil)
	if err := s.store.CreateDatabase(store.Database{Name: "pg", Kind: "postgres", Port: 5433, Username: "postgres", Password: "pw", DBName: "app"}); err != nil {
		t.Fatal(err)
	}
	set := s.settings()
	set.UnitDir = t.TempDir()
	if err := s.applySettings(set); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(set.UnitDir, "brpanelfwd-pg.socket"), []byte("x"), 0o644); err != nil { // the unit file is the state
		t.Fatal(err)
	}
	var d dbDetail
	if err := json.Unmarshal(do(h, "GET", "/api/v1/databases/pg", nil, c).Body.Bytes(), &d); err != nil || !d.Forward.Active {
		t.Errorf("com o repasse ligado a leitura deve dizer que está ativo: %v %+v", err, d.Forward)
	}
}
