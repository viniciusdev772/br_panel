package dbengine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/viniciusdev772/br_panel/internal/store"
)

// The same choices (version, Valkey, extensions, limits) on another server, through the agent's own
// handler and policy, with a fake Packager and fake programs.

func (h *remoteHarness) waitProvisioned(t *testing.T, name string) store.Database {
	t.Helper()
	waitFor(t, "banco "+name, func() bool { g, _ := h.m.Store.GetDatabase(name); return g.Status != store.DBProvisioning })
	g, _ := h.m.Store.GetDatabase(name)
	return g
}

func (h *remoteHarness) waitNotBusy(t *testing.T, name string) {
	t.Helper()
	waitFor(t, name+" livre", func() bool { return h.m.Busy(name) == "" })
}

func (h *remoteHarness) pkgsCalled() string {
	h.f.mu.Lock()
	defer h.f.mu.Unlock()
	var all []string
	for _, p := range h.f.pkgs {
		all = append(all, strings.Join(p, ","))
	}
	return strings.Join(all, ";")
}

func (h *remoteHarness) unit(t *testing.T, name string) string {
	t.Helper()
	return read(t, filepath.Join(h.f.remote, "units", "brpaneldb-"+name+".service"))
}

// aptCache makes "apt-cache show" succeed on the fake server: its package sources offer Valkey.
func (h *remoteHarness) aptCache(t *testing.T) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(h.f.bin, "apt-cache"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestRemoteRedisDefaultsToValkeyWhenTheServerOffersIt(t *testing.T) {
	h := newRemoteHarness(t)
	h.aptCache(t)
	if _, err := h.m.CreateWith("cache", Redis, CreateOpts{Node: "srv2"}); err != nil {
		t.Fatal(err)
	}
	g := h.waitProvisioned(t, "cache")
	if g.Status != store.DBReady || g.Version != VariantValkey {
		t.Fatalf("status %q versão %q\n%s", g.Status, g.Version, read(t, h.m.LogPath("cache")))
	}
	if h.pkgsCalled() != "valkey-server" {
		t.Errorf("pacotes: %s", h.pkgsCalled())
	}
	if u := h.unit(t, "cache"); !strings.Contains(u, "valkey-server "+filepath.Join(h.f.center, "databases", "cache", "redis.conf")) {
		t.Errorf("unit:\n%s", u)
	}
	// the references the apps use do not change
	if got := strings.Join(VarNames(g), ","); !strings.Contains(got, "REDIS_URL") {
		t.Errorf("variáveis: %s", got)
	}
	if !strings.HasPrefix((redisEngine{}).url(h.m.Instance(g), "10.0.0.1"), "redis://default:") {
		t.Error("o esquema continua redis://")
	}
}

func TestRemoteRedisFallsBackWithoutAValkeyPackage(t *testing.T) {
	h := newRemoteHarness(t) // no apt-cache on the fake server: Valkey is not offered
	if _, err := h.m.CreateWith("cache", Redis, CreateOpts{Node: "srv2"}); err != nil {
		t.Fatal(err)
	}
	g := h.waitProvisioned(t, "cache")
	if g.Status != store.DBReady || g.Version != VariantRedis || h.pkgsCalled() != "redis-server" {
		t.Fatalf("status %q versão %q pacotes %s\n%s", g.Status, g.Version, h.pkgsCalled(), read(t, h.m.LogPath("cache")))
	}
}

func TestRemoteValkeyChosenButNotOfferedFails(t *testing.T) {
	h := newRemoteHarness(t)
	if _, err := h.m.CreateWith("cache", Redis, CreateOpts{Node: "srv2", Version: VariantValkey}); err != nil {
		t.Fatal(err)
	}
	g := h.waitProvisioned(t, "cache")
	if g.Status != store.DBFailed || !strings.Contains(read(t, h.m.LogPath("cache")), "crie o banco como Redis") {
		t.Fatalf("status %q\n%s", g.Status, read(t, h.m.LogPath("cache")))
	}
	if h.pkgsCalled() != "" {
		t.Errorf("não devia instalar nada: %s", h.pkgsCalled())
	}
}

func TestRemoteRedisVersionRefusals(t *testing.T) {
	h := newRemoteHarness(t)
	for _, v := range []string{"valkey; id", "../redis", "7", "redis-server"} {
		if _, err := h.m.CreateWith("cache", Redis, CreateOpts{Node: "srv2", Version: v}); err == nil {
			t.Errorf("versão %q aceita", v)
		}
	}
	for _, c := range []struct {
		k Kind
		o CreateOpts
	}{
		{Postgres, CreateOpts{Node: "srv2", Version: "17; rm -rf /"}},
		{Postgres, CreateOpts{Node: "srv2", Version: "../"}},
		{Postgres, CreateOpts{Node: "srv2", Version: "13"}},
		{Postgres, CreateOpts{Node: "srv2", Extensions: []string{"pgvector; id"}}},
		{Redis, CreateOpts{Node: "srv2", Extensions: []string{"pgvector"}}},
	} {
		if _, err := h.m.CreateWith("x", c.k, c.o); err == nil {
			t.Errorf("%s %+v aceito", c.k, c.o)
		}
	}
	if len(h.m.Store.ListDatabases()) != 0 || h.pkgsCalled() != "" {
		t.Error("nada pode ser criado nem instalado")
	}
}

func TestRemotePostgresVersionExtensionsAndLimits(t *testing.T) {
	pgdir, psqlLog := fakePG(t, "17")
	h := newRemoteHarness(t)
	d, err := h.m.CreateWith("pg", Postgres, CreateOpts{Node: "srv2", Version: "17", Extensions: []string{"pg_stat_statements", "pg_trgm"}})
	if err != nil {
		t.Fatal(err)
	}
	if d.Version != "17" || d.Extensions != "pg_trgm,pg_stat_statements" {
		t.Fatalf("registro: %+v", d)
	}
	g := h.waitProvisioned(t, "pg")
	if g.Status != store.DBReady {
		t.Fatalf("status %q\n%s", g.Status, read(t, h.m.LogPath("pg")))
	}
	if h.pkgsCalled() != "" {
		t.Errorf("a versão 17 já estava no servidor: %s", h.pkgsCalled())
	}
	unit := h.unit(t, "pg")
	if !strings.Contains(unit, filepath.Join(pgdir, "17", "bin", "postgres")+" -D ") || !strings.Contains(unit, "-c shared_preload_libraries=pg_stat_statements") {
		t.Errorf("unit:\n%s", unit)
	}
	for _, e := range []string{"pg_trgm", "pg_stat_statements"} {
		if !strings.Contains(read(t, psqlLog), `CREATE EXTENSION IF NOT EXISTS "`+e+`"`) {
			t.Errorf("faltou CREATE EXTENSION %s:\n%s", e, read(t, psqlLog))
		}
	}

	// A packaged extension later: apt through the agent's typed route, for the right major.
	if _, err := h.m.EnableExtension("pg", "pgvector"); err != nil {
		t.Fatal(err)
	}
	h.waitNotBusy(t, "pg")
	if h.pkgsCalled() != "postgresql-17-pgvector" {
		t.Errorf("pacotes: %s", h.pkgsCalled())
	}
	if got, _ := h.m.Store.GetDatabase("pg"); got.Extensions != "pg_trgm,pg_stat_statements,pgvector" || !strings.Contains(read(t, psqlLog), `"vector"`) {
		t.Errorf("extensões %q\n%s", got.Extensions, read(t, psqlLog))
	}
	if _, err := h.m.EnableExtension("pg", "postgis; DROP DATABASE app"); err == nil {
		t.Error("extensão fora da lista")
	}

	// Limits go into the unit on that server, and the database restarts there.
	restarts := strings.Count(strings.Join(h.f.ctls, "\n"), "restart brpaneldb-pg")
	if err := h.m.SetLimits("pg", 512, 150); err != nil {
		t.Fatal(err)
	}
	h.waitNotBusy(t, "pg")
	unit = h.unit(t, "pg")
	for _, want := range []string{"MemoryMax=512M", "CPUQuota=150%"} {
		if !strings.Contains(unit, want) {
			t.Errorf("unit sem %q:\n%s", want, unit)
		}
	}
	if got := strings.Count(strings.Join(h.f.ctls, "\n"), "restart brpaneldb-pg"); got != restarts+1 {
		t.Errorf("reinícios: %d -> %d", restarts, got)
	}
	if got, _ := h.m.Store.GetDatabase("pg"); got.MemoryMB != 512 || got.CPUPercent != 150 {
		t.Errorf("registro: %+v", got)
	}
	if err := h.m.SetLimits("pg", 8, 0); err == nil {
		t.Error("8 MB é pouco demais")
	}
}

func TestRemotePostgresVersionNotInstalledIsInstalledThroughTheAgent(t *testing.T) {
	fakePG(t) // nothing installed
	h := newRemoteHarness(t)
	if _, err := h.m.CreateWith("pg", Postgres, CreateOpts{Node: "srv2", Version: "16"}); err != nil {
		t.Fatal(err)
	}
	g := h.waitProvisioned(t, "pg")
	// the fake Packager installs no PostgreSQL, so provisioning stops there — but the request that
	// reached the agent asked for exactly the versioned package.
	if h.pkgsCalled() != "postgresql-16" {
		t.Errorf("pacotes: %s (status %q)", h.pkgsCalled(), g.Status)
	}
}
