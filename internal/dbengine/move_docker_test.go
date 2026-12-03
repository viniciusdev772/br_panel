package dbengine

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/viniciusdev772/br_panel/internal/docker"
	"github.com/viniciusdev772/br_panel/internal/docker/dockertest"
	"github.com/viniciusdev772/br_panel/internal/node"
	"github.com/viniciusdev772/br_panel/internal/store"
)

// localDocker gives the harness's Manager a Docker daemon of its own (the panel's server), whose
// "engines" write the dump file a local container shares with the host.
type localDocker struct {
	dk     *dockertest.Server
	mu     sync.Mutex
	dump   string // what redis-cli --rdb writes
	tables string // what psql answers to the table list
}

func addLocalDocker(t *testing.T, h *remoteHarness) *localDocker {
	t.Helper()
	l := &localDocker{dk: dockertest.New(t), dump: "RDB-DO-CENTRO", tables: "public.users\npublic.orders\n"}
	for img, spec := range remoteDockerImages {
		l.dk.AddImage(img, spec)
	}
	h.m.Docker = func() *docker.Client { return l.dk.Client() }
	l.dk.ExecHook = func(c string, cmd []string, stdin string) (string, string, int, bool) {
		l.mu.Lock()
		defer l.mu.Unlock()
		if len(cmd) == 0 {
			return "", "", 0, true
		}
		joined := strings.Join(cmd, " ")
		switch {
		case cmd[0] == "redis-cli" && strings.Contains(joined, "--rdb"):
			dst := cmd[len(cmd)-1]
			if err := os.WriteFile(dst, []byte(l.dump), 0o600); err != nil {
				return "", err.Error(), 1, true
			}
		case cmd[0] == "pg_dump":
			for i, a := range cmd {
				if a == "-f" && i+1 < len(cmd) {
					_ = os.WriteFile(cmd[i+1], []byte("PGDUMP-LOCAL"), 0o600)
				}
			}
		case cmd[0] == "psql" && strings.Contains(joined, "FROM pg_database"):
			return "1\n", "", 0, true
		case cmd[0] == "psql" && strings.Contains(joined, "information_schema.tables"):
			return l.tables, "", 0, true
		}
		return "", "", 0, true
	}
	return l
}

func (h *remoteHarness) waitReady(t *testing.T, name string) store.Database {
	t.Helper()
	waitFor(t, "banco pronto", func() bool { g, _ := h.m.Store.GetDatabase(name); return g.Status != store.DBProvisioning })
	g, _ := h.m.Store.GetDatabase(name)
	if g.Status != store.DBReady {
		t.Fatalf("status %q; log:\n%s", g.Status, read(t, h.m.LogPath(name)))
	}
	return g
}

func TestMoveDockerRedisThereAndBack(t *testing.T) {
	h := newRemoteHarness(t)
	m := h.m
	ld := addLocalDocker(t, h)
	ex := &remoteExecs{dump: "RDB-DO-SRV2"}
	h.dk.ExecHook = ex.hook
	if _, err := m.CreateWith("cache", Redis, CreateOpts{Runtime: store.RuntimeDocker}); err != nil {
		t.Fatal(err)
	}
	g := h.waitReady(t, "cache")
	ldir := filepath.Join(m.DBRoot(), "cache")

	rec := &moveRec{}
	if err := m.MoveWait(context.Background(), "cache", "srv2", rec.hooks(m)); err != nil {
		t.Fatalf("%v\n%s", err, read(t, m.LogPath("cache")))
	}
	got, _ := m.Store.GetDatabase("cache")
	if got.Node != "srv2" || got.Runtime != store.RuntimeDocker || got.Image != g.Image || got.Password != g.Password {
		t.Fatalf("registro: %+v", got)
	}
	if e, ok := ex.find(func(e execRec) bool { return e.Stdin == "RDB-DO-CENTRO" }); !ok || !strings.Contains(strings.Join(e.Cmd, " "), "dump.rdb") {
		t.Errorf("os dados do centro deveriam chegar ao Redis do servidor: %+v", e)
	}
	if n := ld.dk.ContainerNames(); len(n) != 0 {
		t.Errorf("o contêiner antigo deveria sumir: %v", n)
	}
	if n := h.dk.ContainerNames(); len(n) != 1 || n[0] != "brpaneldb-cache" {
		t.Errorf("contêiner no servidor: %v", n)
	}
	if _, err := os.Stat(filepath.Join(ldir, "data")); err == nil {
		t.Error("os dados locais deveriam sumir")
	}
	if es, _ := os.ReadDir(filepath.Join(ldir, "backups")); len(es) != 0 {
		t.Errorf("sobrou arquivo temporário: %v", es)
	}
	if m.State(got) != "active" {
		t.Errorf("estado: %s", m.State(got))
	}

	// Coming back.
	rec2 := &moveRec{}
	if err := m.MoveWait(context.Background(), "cache", node.LocalName, rec2.hooks(m)); err != nil {
		t.Fatalf("%v\n%s", err, read(t, m.LogPath("cache")))
	}
	back, _ := m.Store.GetDatabase("cache")
	if back.Node != "" || back.Password != g.Password {
		t.Fatalf("registro: %+v", back)
	}
	if read(t, filepath.Join(ldir, "data", "dump.rdb")) != "RDB-DO-SRV2" {
		t.Error("os dados do servidor deveriam voltar")
	}
	if n := h.dk.ContainerNames(); len(n) != 0 {
		t.Errorf("o contêiner do servidor deveria sumir: %v", n)
	}
	if len(h.dk.CallsTo("DELETE /volumes/brpaneldb-cache-data")) == 0 {
		t.Error("o volume do servidor deveria ser apagado")
	}
	if n := ld.dk.ContainerNames(); len(n) != 1 {
		t.Errorf("contêiner local: %v", n)
	}
}

// The copy is compared with the source before anything is switched: a different list of tables
// aborts the move and leaves the source (and the apps' variables) as they were.
func TestMoveDockerPostgresMismatchKeepsTheSource(t *testing.T) {
	h := newRemoteHarness(t)
	m := h.m
	ld := addLocalDocker(t, h)
	ld.tables = "public.a\npublic.b\npublic.c\n"
	ex := &remoteExecs{dump: "x"}
	h.dk.ExecHook = ex.hook // answers two tables
	if _, err := m.CreateWith("pg", Postgres, CreateOpts{Runtime: store.RuntimeDocker}); err != nil {
		t.Fatal(err)
	}
	g := h.waitReady(t, "pg")

	rec := &moveRec{}
	rec.order = nil
	err := m.MoveWait(context.Background(), "pg", "srv2", MoveHooks{
		Quiesce: func(context.Context, io.Writer) (func(), error) {
			rec.order = append(rec.order, "quiesce")
			return func() { rec.order = append(rec.order, "resume") }, nil
		},
		Switched: func(context.Context, io.Writer) error { rec.order = append(rec.order, "switched"); return nil },
	})
	if err == nil || !strings.Contains(err.Error(), "não confere") {
		t.Fatalf("esperava a conferência falhar: %v", err)
	}
	got, _ := m.Store.GetDatabase("pg")
	if got.Node != "" || got.Port != g.Port {
		t.Errorf("registro mudou: %+v", got)
	}
	if strings.Join(rec.order, ",") != "quiesce,resume" {
		t.Errorf("as apps deveriam parar e voltar: %v", rec.order)
	}
	if n := h.dk.ContainerNames(); len(n) != 0 {
		t.Errorf("a cópia deveria ser apagada no servidor: %v", n)
	}
	if n := ld.dk.ContainerNames(); len(n) != 1 {
		t.Errorf("o contêiner de origem deveria continuar: %v", n)
	}
	if m.State(got) != "active" {
		t.Error("a origem deveria continuar ligada")
	}
}
