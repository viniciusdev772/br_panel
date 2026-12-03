package dbengine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/viniciusdev772/br_panel/internal/node"
	"github.com/viniciusdev772/br_panel/internal/store"
)

// moveFixture is the panel's own server with fake redis programs and a systemctl that says
// "active", next to the remote server of the harness.
type moveFixture struct {
	*remoteHarness
	localBin string
}

func newMoveFixture(t *testing.T) moveFixture {
	t.Helper()
	h := newRemoteHarness(t)
	h.set.DBUser = "nobody" // exists everywhere; the tests run as root and chown to it
	lb := t.TempDir()
	if err := writeFakeBin(lb, map[string]string{
		"redis-server": "#!/bin/sh\nexit 0\n",
		"redis-cli":    fakeRedisCLI(lb),
		"systemctl":    "#!/bin/sh\ncase \"$1\" in is-active) echo active;; esac\nexit 0\n",
	}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", lb+string(os.PathListSeparator)+os.Getenv("PATH"))
	return moveFixture{h, lb}
}

// listenWhen opens a TCP listener on 127.0.0.1:port once cond holds: the panel waits for the
// database it starts to accept connections, and the fake programs do not listen. The returned
// function closes it.
func listenWhen(t *testing.T, port func() int, cond func() bool) (stop func()) {
	t.Helper()
	done := make(chan struct{})
	closed := make(chan struct{})
	go func() {
		defer close(closed)
		for {
			select {
			case <-done:
				return
			case <-time.After(10 * time.Millisecond):
			}
			if !cond() {
				continue
			}
			l, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port()))
			if err != nil {
				return
			}
			<-done
			l.Close()
			return
		}
	}()
	var once bool
	stop = func() {
		if !once {
			once = true
			close(done)
			<-closed
		}
	}
	t.Cleanup(stop)
	return stop
}

func (f moveFixture) createLocal(t *testing.T) (store.Database, func()) {
	t.Helper()
	m := f.m
	var port int
	ready := make(chan struct{})
	stop := listenWhen(t, func() int { <-ready; return port }, func() bool {
		_, err := os.Stat(filepath.Join(m.DBRoot(), "cache", "redis.conf"))
		return err == nil
	})
	d, err := m.Create("cache", Redis)
	if err != nil {
		t.Fatal(err)
	}
	port = d.Port
	close(ready)
	waitFor(t, "banco local pronto", func() bool { g, _ := m.Store.GetDatabase("cache"); return g.Status != store.DBProvisioning })
	g, _ := m.Store.GetDatabase("cache")
	if g.Status != store.DBReady {
		t.Fatalf("status %q; log:\n%s", g.Status, read(t, m.LogPath("cache")))
	}
	return g, stop
}

type moveRec struct{ order []string }

func (r *moveRec) hooks(m *Manager, switchedErrs ...error) MoveHooks {
	calls := 0
	return MoveHooks{
		Quiesce: func(context.Context, io.Writer) (func(), error) {
			r.order = append(r.order, "quiesce")
			return func() { r.order = append(r.order, "resume") }, nil
		},
		Switched: func(context.Context, io.Writer) error {
			g, _ := m.Store.GetDatabase("cache")
			r.order = append(r.order, "switched:"+g.Node)
			var err error
			if calls < len(switchedErrs) {
				err = switchedErrs[calls]
			}
			calls++
			return err
		},
	}
}

func TestMoveRedisThereAndBack(t *testing.T) {
	f := newMoveFixture(t)
	m := f.m
	t.Cleanup(func() {
		if t.Failed() {
			b, _ := os.ReadFile(m.LogPath("cache"))
			t.Logf("log do banco:\n%s", b)
		}
	})
	g, stopLocal := f.createLocal(t)
	if err := os.WriteFile(filepath.Join(f.localBin, "rdb.content"), []byte("DADOS-DO-CENTRO"), 0o644); err != nil {
		t.Fatal(err)
	}
	ldir := filepath.Join(m.DBRoot(), "cache")
	rdir := filepath.Join(f.f.remote, "databases", "cache")

	// Going: the data is dumped here, restored there with the same credentials, the record is
	// switched and the apps redeployed; only then the local copy goes.
	rec := &moveRec{}
	if err := m.MoveWait(context.Background(), "cache", "srv2", rec.hooks(m)); err != nil {
		t.Fatal(err)
	}
	got, _ := m.Store.GetDatabase("cache")
	if got.Node != "srv2" || got.Port != g.Port || got.Password != g.Password || got.Status != store.DBReady {
		t.Fatalf("registro: %+v (era %+v)", got, g)
	}
	if strings.Join(rec.order, ",") != "quiesce,switched:srv2" {
		t.Errorf("ordem: %v", rec.order)
	}
	if read(t, filepath.Join(rdir, "data", "dump.rdb")) != "DADOS-DO-CENTRO" {
		t.Error("os dados não chegaram ao servidor novo")
	}
	if !strings.Contains(read(t, filepath.Join(rdir, "redis.conf")), "requirepass "+g.Password) {
		t.Error("o banco novo deveria ter a mesma senha")
	}
	if m.State(got) != "active" {
		t.Errorf("estado: %s", m.State(got))
	}
	for _, p := range []string{filepath.Join(ldir, "data"), filepath.Join(ldir, "redis.conf"), m.unitFile("cache")} {
		if _, err := os.Stat(p); err == nil {
			t.Errorf("sobrou na origem: %s", p)
		}
	}
	if st, err := os.Stat(filepath.Join(ldir, "backups")); err != nil || !st.IsDir() {
		t.Error("a pasta de backups (do painel) deve continuar")
	}
	if es, _ := os.ReadDir(filepath.Join(ldir, "backups")); len(es) != 0 {
		t.Errorf("o arquivo temporário da cópia deveria ter sido apagado: %v", es)
	}
	if es, _ := os.ReadDir(filepath.Join(rdir, "backups")); len(es) != 0 {
		t.Errorf("sobrou arquivo no servidor: %v", es)
	}
	if m.Busy("cache") != "" {
		t.Error("a operação deveria ter terminado")
	}
	stopLocal()

	// Coming back: dumped there, restored here.
	if err := os.WriteFile(filepath.Join(f.f.bin, "rdb.content"), []byte("DADOS-DO-SRV2"), 0o644); err != nil {
		t.Fatal(err)
	}
	listenWhen(t, func() int { return got.Port }, func() bool {
		_, err := os.Stat(filepath.Join(ldir, "redis.conf"))
		return err == nil
	})
	rec2 := &moveRec{}
	if err := m.MoveWait(context.Background(), "cache", node.LocalName, rec2.hooks(m)); err != nil {
		t.Fatalf("%v\n%s", err, read(t, m.LogPath("cache")))
	}
	back, _ := m.Store.GetDatabase("cache")
	if back.Node != "" || back.Password != g.Password {
		t.Fatalf("registro: %+v", back)
	}
	if strings.Join(rec2.order, ",") != "quiesce,switched:" {
		t.Errorf("ordem na volta: %v", rec2.order)
	}
	if read(t, filepath.Join(ldir, "data", "dump.rdb")) != "DADOS-DO-SRV2" {
		t.Error("os dados não voltaram")
	}
	if _, err := os.Stat(rdir); err == nil {
		t.Error("a pasta do banco deveria sumir do servidor")
	}
	if _, err := os.Stat(filepath.Join(f.f.remote, "units", "brpaneldb-cache.service")); err == nil {
		t.Error("a unit deveria sumir do servidor")
	}
	if _, err := os.Stat(m.unitFile("cache")); err != nil {
		t.Error("a unit local deveria existir de novo")
	}
}

func TestMoveFailureLeavesTheSourceAlone(t *testing.T) {
	f := newMoveFixture(t)
	m := f.m
	g, _ := f.createLocal(t)
	ldir := filepath.Join(m.DBRoot(), "cache")
	intact := func(why string) {
		t.Helper()
		got, _ := m.Store.GetDatabase("cache")
		if got.Node != "" || got.Port != g.Port || got.Status != store.DBReady {
			t.Errorf("%s: registro mudou: %+v", why, got)
		}
		for _, p := range []string{filepath.Join(ldir, "redis.conf"), filepath.Join(ldir, "data"), m.unitFile("cache")} {
			if _, err := os.Stat(p); err != nil {
				t.Errorf("%s: a origem perdeu %s", why, p)
			}
		}
		if _, err := os.Stat(filepath.Join(f.f.remote, "databases", "cache")); err == nil {
			t.Errorf("%s: sobrou a cópia no servidor novo", why)
		}
		if m.Busy("cache") != "" {
			t.Errorf("%s: ainda ocupado", why)
		}
	}

	// The new server answers nothing: nothing is touched, the apps are not even stopped.
	rec := &moveRec{}
	good := m.Servers
	m.Servers = func(string) node.Node { return nil }
	if err := m.MoveWait(context.Background(), "cache", "srv2", rec.hooks(m)); err == nil {
		t.Fatal("servidor sem contato deveria falhar")
	}
	m.Servers = good
	intact("sem contato")
	if len(rec.order) != 0 {
		t.Errorf("as apps não deveriam ser paradas: %v", rec.order)
	}

	// An app that does not come up with the new address: the record goes back, the copy goes away
	// and the apps are redeployed against the old database.
	rec = &moveRec{}
	err := m.MoveWait(context.Background(), "cache", "srv2", rec.hooks(m, errors.New("a app web não subiu")))
	if err == nil || !strings.Contains(err.Error(), "web") {
		t.Fatalf("esperava a falha da app: %v", err)
	}
	intact("app não subiu")
	if strings.Join(rec.order, ",") != "quiesce,switched:srv2,switched:" {
		t.Errorf("ordem: %v", rec.order)
	}

	// The apps cannot be stopped: refused before anything was created there.
	err = m.MoveWait(context.Background(), "cache", "srv2", MoveHooks{Quiesce: func(context.Context, io.Writer) (func(), error) {
		return nil, errors.New("web resiste")
	}})
	if err == nil {
		t.Fatal("deveria falhar")
	}
	intact("não parou")

	// Refusals before anything starts.
	for name, to := range map[string]string{"mesmo servidor": node.LocalName, "inexistente": "nada", "injeção": "srv2;id"} {
		if err := m.MoveWait(context.Background(), "cache", to, MoveHooks{}); err == nil {
			t.Errorf("%s: deveria recusar", name)
		}
	}
	if err := m.MoveWait(context.Background(), "nao-existe", "srv2", MoveHooks{}); err == nil {
		t.Error("banco inexistente")
	}
	intact("recusas")
}

// A database that is not ready or not running is not moved: the dump would be of nothing.
func TestMoveNeedsAReadyRunningDatabase(t *testing.T) {
	f := newMoveFixture(t)
	m := f.m
	_ = m.Store.CreateDatabase(store.Database{Name: "novo", Kind: "redis", Port: 6390, Password: "p"})
	if err := m.Move("novo", "srv2", MoveHooks{}); err == nil || !strings.Contains(err.Error(), "pronto") {
		t.Errorf("provisionando: %v", err)
	}
	m.Store.SetDatabaseStatus("novo", store.DBReady)
	if err := os.WriteFile(filepath.Join(f.localBin, "systemctl"), []byte("#!/bin/sh\ncase \"$1\" in is-active) echo inactive; exit 3;; esac\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := m.Move("novo", "srv2", MoveHooks{}); err == nil || !strings.Contains(err.Error(), "ligado") {
		t.Errorf("parado: %v", err)
	}
}
