package dbengine

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/viniciusdev772/br_panel/internal/store"
)

func createRemoteReady(t *testing.T, h *remoteHarness, name string, k Kind, o CreateOpts) store.Database {
	t.Helper()
	o.Node = "srv2"
	if _, err := h.m.CreateWith(name, k, o); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "banco pronto", func() bool { g, _ := h.m.Store.GetDatabase(name); return g.Status != store.DBProvisioning })
	g, _ := h.m.Store.GetDatabase(name)
	if g.Status != store.DBReady {
		t.Fatalf("status %q; log:\n%s", g.Status, read(t, h.m.LogPath(name)))
	}
	return g
}

func TestRemoteMongoLifecycle(t *testing.T) {
	h := newRemoteHarness(t)
	m, f := h.m, h.f
	g := createRemoteReady(t, h, "docs", MongoDB, CreateOpts{})
	ip := m.NodeIP("srv2")
	rdir := filepath.Join(f.remote, "databases", "docs")

	// The engine came through the typed package route (the agent adds the vendor repository there).
	if len(f.pkgs) != 1 || strings.Join(f.pkgs[0], ",") != "mongodb-org" {
		t.Errorf("pacotes: %v", f.pkgs)
	}
	unit := read(t, filepath.Join(f.remote, "units", "brpaneldb-docs.service"))
	for _, want := range []string{"--bind_ip 127.0.0.1," + ip, "--auth", "--dbpath " + filepath.Join(f.center, "databases", "docs", "data"), "User=brdbtest", "After=wg-quick@brpanel.service"} {
		if !strings.Contains(unit, want) {
			t.Errorf("unit sem %q:\n%s", want, unit)
		}
	}
	if strings.Contains(unit, "0.0.0.0") {
		t.Errorf("privado por padrão:\n%s", unit)
	}

	// Data tab: the collections come from mongosh on the server, through a script file.
	items, err := m.Tables(context.Background(), "docs")
	if err != nil || strings.Join(items, ",") != "clientes,pedidos" {
		t.Fatalf("coleções: %v %v", items, err)
	}

	// Backup: mongodump on the server, the file pulled here, nothing left there.
	if err := m.Backup("docs", "manual"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "backup", func() bool { return len(m.Backups("docs")) == 1 && m.Busy("docs") == "" })
	p, _ := m.BackupPath("docs", m.Backups("docs")[0].File)
	if read(t, p) != "MONGODATA" {
		t.Errorf("backup: %q", read(t, p))
	}
	if es, _ := os.ReadDir(filepath.Join(rdir, "backups")); len(es) != 0 {
		t.Errorf("sobrou backup no servidor: %v", es)
	}
	if es, _ := os.ReadDir(filepath.Join(rdir, "run")); len(es) != 0 {
		t.Errorf("sobraram arquivos de conexão (têm a senha) em run/: %v", es)
	}

	// Restore: the archive goes there and mongorestore reads it; the config is a 0600 file.
	if err := m.Restore("docs", m.Backups("docs")[0].File); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "restauração", func() bool { return m.Busy("docs") == "" && fileHas(filepath.Join(rdir, "restored.archive")) })
	if read(t, filepath.Join(rdir, "restored.archive")) != "MONGODATA" {
		t.Error("o archive não chegou ao mongorestore")
	}

	// The password is never in argv; it only travels on stdin (the connection files).
	sawStdin := false
	for _, c := range f.execs {
		for _, pw := range []string{g.Password} {
			if strings.Contains(strings.Join(c.Args, " "), pw) {
				t.Errorf("senha em argv: %s %v", c.Name, c.Args)
			}
			if strings.Contains(string(c.Stdin), pw) {
				sawStdin = true
			}
		}
		if c.User != "brdbtest" {
			t.Errorf("todo comando roda como o usuário dos bancos: %+v", c)
		}
	}
	if !sawStdin {
		t.Error("a senha deveria ir por stdin (arquivo de conexão)")
	}

	// Connections: the private-network URL and the loopback one for apps on that server.
	var urls []string
	for _, c := range m.Connections(g) {
		urls = append(urls, c.Value)
	}
	all := strings.Join(urls, "\n")
	if !strings.Contains(all, "@"+ip+":") || !strings.Contains(all, "@127.0.0.1:") {
		t.Errorf("conexões:\n%s", all)
	}
	if err := m.Delete("docs"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(rdir); err == nil {
		t.Error("a pasta do banco deveria sumir do servidor")
	}
}

// MongoDB 5.0+ needs AVX: a server without it is told so before anything is installed.
func TestRemoteMongoNeedsAVX(t *testing.T) {
	h := newRemoteHarness(t)
	if err := writeFakeBin(h.f.bin, map[string]string{
		"uname": "#!/bin/sh\necho x86_64\n",
		"grep":  "#!/bin/sh\ncase \"$*\" in *avx*) exit 1;; esac\nexec /bin/grep \"$@\"\n",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.m.CreateWith("docs", MongoDB, CreateOpts{Node: "srv2"}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "falha", func() bool { g, _ := h.m.Store.GetDatabase("docs"); return g.Status == store.DBFailed })
	if log := read(t, h.m.LogPath("docs")); !strings.Contains(log, "AVX") {
		t.Errorf("o log deveria explicar o AVX:\n%s", log)
	}
	if len(h.f.pkgs) != 0 {
		t.Errorf("nada deveria ser instalado: %v", h.f.pkgs)
	}
}
