package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"testing"

	"github.com/viniciusdev772/br_panel/internal/store"
)

func newProject(t *testing.T, h http.Handler, c *http.Cookie) newProjectInfo {
	t.Helper()
	w := doJSON(h, "GET", "/api/v1/new-project", nil, "", c)
	if w.Code != http.StatusOK {
		t.Fatalf("new-project: %d %s", w.Code, w.Body.String())
	}
	var info newProjectInfo
	if err := json.Unmarshal(w.Body.Bytes(), &info); err != nil {
		t.Fatal(err)
	}
	return info
}

func TestNewProjectInfo(t *testing.T) {
	s, h := newTestServer(t)
	c := setup(t, s, h, nil)

	if w := doJSON(h, "GET", "/api/v1/new-project", nil, ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("sem sessão: %d", w.Code)
	}

	// A fresh panel behind NAT: no GitHub App, no automatic address, nothing taken.
	s.detectIP = func() (string, error) { return "", errors.New("sem rede") }
	info := newProject(t, h, c)
	if info.GitHub || info.AutoBase != "" || info.Taken == nil || len(info.Taken) != 0 {
		t.Fatalf("painel novo: %+v", info)
	}

	// Apps and databases share the name space; the public IP gives the automatic address.
	if err := s.store.Create(store.App{Name: "site", Repo: "https://github.com/example/site", Branch: "main", Port: 3100}); err != nil {
		t.Fatal(err)
	}
	if err := s.store.CreateDatabase(store.Database{Name: "pg", Kind: "postgres", Port: 5432, Status: store.DBReady, BackupSchedule: "off"}); err != nil {
		t.Fatal(err)
	}
	s.detectIP = func() (string, error) { return "192.0.2.10", nil }
	info = newProject(t, h, c)
	if info.AutoBase != "192-0-2-10.sslip.io" || !slices.Equal(info.Taken, []string{"pg", "site"}) {
		t.Fatalf("com app, banco e IP: %+v", info)
	}

	// The setting wins over the interface address.
	set := s.settings()
	set.PublicIP = "198.51.100.7"
	if err := s.applySettings(set); err != nil {
		t.Fatal(err)
	}
	if info = newProject(t, h, c); info.AutoBase != "198-51-100-7.sslip.io" {
		t.Fatalf("IP das configurações: %+v", info)
	}
}
