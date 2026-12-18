package dbengine

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/viniciusdev772/br_panel/internal/store"
)

// remoteExecs records what the fake daemon of srv2 was asked to exec and answers like the engines.
type remoteExecs struct {
	mu   sync.Mutex
	recs []execRec
	// dump is what a dump program prints.
	dump string
}

func (r *remoteExecs) hook(c string, cmd []string, stdin string) (string, string, int, bool) {
	r.mu.Lock()
	r.recs = append(r.recs, execRec{Container: c, Cmd: cmd, Stdin: stdin})
	dump := r.dump
	r.mu.Unlock()
	if len(cmd) == 0 {
		return "", "", 0, true
	}
	joined := strings.Join(cmd, " ")
	switch {
	case cmd[0] == "psql" && strings.Contains(joined, "FROM pg_database"):
		return "1\n", "", 0, true
	case cmd[0] == "psql" && strings.Contains(joined, "information_schema.tables"):
		return "public.users\npublic.orders\n", "", 0, true
	case cmd[0] == "pg_dump" || cmd[0] == "mongodump" || cmd[0] == "mariadb-dump":
		return dump, "", 0, true
	case cmd[0] == "sh" && strings.Contains(joined, "--rdb"):
		return dump, "", 0, true
	case isRedisCLI(cmd[0]) && strings.Contains(joined, "PING"):
		return "PONG\n", "", 0, true
	case cmd[0] == "mongosh":
		return "[\"clientes\"]\n", "", 0, true
	}
	return "", "", 0, true
}

func (r *remoteExecs) log() []execRec {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]execRec(nil), r.recs...)
}

func (r *remoteExecs) find(pred func(execRec) bool) (execRec, bool) {
	for _, e := range r.log() {
		if pred(e) {
			return e, true
		}
	}
	return execRec{}, false
}

func lastCreate(t *testing.T, h *remoteHarness) map[string]any {
	t.Helper()
	calls := h.dk.CallsTo("POST /containers/create")
	if len(calls) == 0 {
		t.Fatal("nenhum create no servidor")
	}
	var b map[string]any
	if err := json.Unmarshal(calls[len(calls)-1].Body, &b); err != nil {
		t.Fatal(err)
	}
	return b
}

// noSecretInArgv fails when a password shows up in what an exec was asked to run.
func noSecretInArgv(t *testing.T, recs []execRec, secrets ...string) {
	t.Helper()
	for _, e := range recs {
		for _, s := range secrets {
			if s != "" && strings.Contains(strings.Join(e.Cmd, " "), s) {
				t.Errorf("segredo em argv do exec: %v", e.Cmd)
			}
		}
	}
}

func TestRemoteDockerRedisLifecycle(t *testing.T) {
	h := newRemoteHarness(t)
	m := h.m
	ex := &remoteExecs{dump: "RDB-DO-SRV2"}
	h.dk.ExecHook = ex.hook
	g := createRemoteReady(t, h, "cache", Redis, CreateOpts{Runtime: store.RuntimeDocker})
	ip := m.NodeIP("srv2")
	if g.Runtime != store.RuntimeDocker || g.Node != "srv2" || g.Image != "valkey/valkey:8-alpine" {
		t.Fatalf("registro: %+v", g)
	}

	// The container spec the agent accepted: a volume instead of folders of the panel, loopback and
	// the private address (never 0.0.0.0), the password in the command, the panel's network.
	b := lastCreate(t, h)
	hc, _ := b["HostConfig"].(map[string]any)
	if _, has := hc["Binds"]; has {
		t.Error("o agente não aceita Binds")
	}
	ms, _ := hc["Mounts"].([]any)
	if len(ms) != 1 {
		t.Fatalf("mounts: %v", hc["Mounts"])
	}
	mo := ms[0].(map[string]any)
	if mo["Type"] != "volume" || mo["Source"] != "brpaneldb-cache-data" || mo["Target"] != "/data" {
		t.Errorf("mount: %v", mo)
	}
	pb, _ := hc["PortBindings"].(map[string]any)
	var hosts []string
	for _, e := range pb["6379/tcp"].([]any) {
		em := e.(map[string]any)
		hosts = append(hosts, em["HostIp"].(string))
		if em["HostPort"] == "" {
			t.Errorf("porta: %v", em)
		}
	}
	if strings.Join(hosts, ",") != "127.0.0.1,"+ip {
		t.Errorf("publicado em %v", hosts)
	}
	if cmd, _ := b["Cmd"].([]any); len(cmd) == 0 || cmd[0] != "valkey-server" || !strings.Contains(strings.Join(anyStrings(cmd), " "), "--requirepass "+g.Password) {
		t.Errorf("cmd: %v", b["Cmd"])
	}
	if hc["NetworkMode"] != "brpanel-db-cache" {
		t.Errorf("rede: %v", hc["NetworkMode"])
	}
	if got := m.State(g); got != "active" {
		t.Errorf("estado: %q", got)
	}

	// Backup streams the dump through exec into the panel's backup folder.
	if err := m.Backup("cache", "manual"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "backup", func() bool { return len(m.Backups("cache")) == 1 && m.Busy("cache") == "" })
	file := m.Backups("cache")[0].File
	p, _ := m.BackupPath("cache", file)
	if read(t, p) != "RDB-DO-SRV2" {
		t.Errorf("backup: %q", read(t, p))
	}

	// Restore sends the file on stdin; the script swaps it in and restarts the server.
	if err := os.WriteFile(p, []byte("RDB-NOVO"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := m.Restore("cache", file); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "restauração", func() bool { return m.Busy("cache") == "" })
	e, ok := ex.find(func(e execRec) bool { return e.Stdin == "RDB-NOVO" })
	if !ok || !strings.Contains(strings.Join(e.Cmd, " "), "SHUTDOWN NOSAVE") || !strings.Contains(strings.Join(e.Cmd, " "), "/data/dump.rdb") {
		t.Fatalf("exec de restauração: %+v", e)
	}
	if got := m.State(g); got != "active" {
		t.Errorf("o contêiner não deveria ser parado por fora: %q", got)
	}
	noSecretInArgv(t, ex.log(), g.Password)

	// A new password goes on stdin and the container is recreated with it in its command.
	before := len(h.dk.CallsTo("POST /containers/create"))
	if err := m.RegeneratePassword("cache"); err != nil {
		t.Fatal(err)
	}
	g2, _ := m.Store.GetDatabase("cache")
	if g2.Password == g.Password {
		t.Fatal("a senha não mudou")
	}
	if len(h.dk.CallsTo("POST /containers/create")) != before+1 {
		t.Error("o contêiner deveria ser recriado com a senha nova")
	}
	if !strings.Contains(strings.Join(anyStrings(lastCreate(t, h)["Cmd"].([]any)), " "), "--requirepass "+g2.Password) {
		t.Error("a senha nova não está no comando")
	}
	if _, ok := ex.find(func(e execRec) bool { return strings.Contains(e.Stdin, g2.Password) }); !ok {
		t.Error("a senha nova deveria ir por stdin")
	}
	noSecretInArgv(t, ex.log(), g.Password, g2.Password)

	// Outside access publishes on 0.0.0.0 and nothing else.
	if err := m.SetPublic("cache", true); err != nil {
		t.Fatal(err)
	}
	pb, _ = lastCreate(t, h)["HostConfig"].(map[string]any)["PortBindings"].(map[string]any)
	if list := pb["6379/tcp"].([]any); len(list) != 1 || list[0].(map[string]any)["HostIp"] != "0.0.0.0" {
		t.Errorf("acesso externo: %v", pb)
	}

	// Deleting removes the container, the network and the volumes there.
	if err := m.Delete("cache"); err != nil {
		t.Fatal(err)
	}
	if n := h.dk.ContainerNames(); len(n) != 0 {
		t.Errorf("sobrou contêiner: %v", n)
	}
	if len(h.dk.CallsTo("DELETE /volumes/brpaneldb-cache-data")) == 0 {
		t.Error("o volume deveria ser apagado")
	}
	if _, ok := m.Store.GetDatabase("cache"); ok {
		t.Error("o registro deveria sumir")
	}
}

func anyStrings(in []any) []string {
	var out []string
	for _, v := range in {
		s, _ := v.(string)
		out = append(out, s)
	}
	return out
}

func TestRemoteDockerPostgresBackupRestore(t *testing.T) {
	h := newRemoteHarness(t)
	m := h.m
	ex := &remoteExecs{dump: "PGDMP-BYTES"}
	h.dk.ExecHook = ex.hook
	g := createRemoteReady(t, h, "pg", Postgres, CreateOpts{Runtime: store.RuntimeDocker})
	b := lastCreate(t, h)
	env := strings.Join(anyStrings(b["Env"].([]any)), "\n")
	if !strings.Contains(env, "POSTGRES_PASSWORD="+g.Password) || !strings.Contains(env, "PGDATA=/var/lib/postgresql/data/pgdata") {
		t.Errorf("env: %s", env)
	}
	if err := m.Backup("pg", "manual"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "backup", func() bool { return len(m.Backups("pg")) == 1 && m.Busy("pg") == "" })
	// One gzip psql script with every database: the header recreates and connects, the dump follows.
	file := m.Backups("pg")[0].File
	p, _ := m.BackupPath("pg", file)
	if got := readGz(t, p); !strings.HasSuffix(file, ".sql.gz") || !strings.Contains(got, `\connect "`+g.DBName+`"`+"\nPGDMP-BYTES") {
		t.Errorf("backup %s: %q", file, got)
	}
	if e, ok := ex.find(func(e execRec) bool { return e.Cmd[0] == "pg_dump" }); !ok || strings.Contains(strings.Join(e.Cmd, " "), " -f ") {
		t.Errorf("pg_dump deveria escrever em stdout, não em arquivo: %v", e.Cmd)
	}
	if err := m.Restore("pg", file); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "restauração", func() bool { return m.Busy("pg") == "" })
	if e, ok := ex.find(func(e execRec) bool { return e.Cmd[0] == "psql" && strings.Contains(e.Stdin, "PGDMP-BYTES") }); !ok ||
		!strings.Contains(strings.Join(e.Cmd, " "), "-d postgres") || !strings.Contains(e.Stdin, `\connect "`+g.DBName+`"`) {
		t.Errorf("restauração pelo psql: %+v", e)
	}

	// A backup from before every database went in (pg_dump -Fc) still restores through pg_restore.
	old := "20240101-000000.dump"
	if err := os.WriteFile(filepath.Join(filepath.Dir(p), old), []byte("PGDMP-OLD"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := m.Restore("pg", old); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "restauração antiga", func() bool { return m.Busy("pg") == "" })
	if e, ok := ex.find(func(e execRec) bool { return e.Cmd[0] == "pg_restore" }); !ok || e.Stdin != "PGDMP-OLD" {
		t.Errorf("pg_restore: %+v", e)
	}
	items, err := m.Tables(context.Background(), "pg")
	if err != nil || len(items) != 2 {
		t.Errorf("tabelas: %v %v", items, err)
	}
	noSecretInArgv(t, ex.log(), g.Password)
}

// The connection file of mongodump/mongosh (it holds the password) is written into the container
// through stdin, and the dump comes back through stdout.
func TestRemoteDockerMongo(t *testing.T) {
	h := newRemoteHarness(t)
	m := h.m
	ex := &remoteExecs{dump: "ARCHIVE-BYTES"}
	h.dk.ExecHook = ex.hook
	g := createRemoteReady(t, h, "docs", MongoDB, CreateOpts{Runtime: store.RuntimeDocker})
	hc := lastCreate(t, h)["HostConfig"].(map[string]any)
	ms, _ := hc["Mounts"].([]any)
	if len(ms) != 2 { // data and /data/configdb, both volumes
		t.Fatalf("mounts: %v", ms)
	}
	if err := m.Backup("docs", "manual"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "backup", func() bool { return len(m.Backups("docs")) == 1 && m.Busy("docs") == "" })
	p, _ := m.BackupPath("docs", m.Backups("docs")[0].File)
	if read(t, p) != "ARCHIVE-BYTES" {
		t.Errorf("backup: %q", read(t, p))
	}
	put, ok := ex.find(func(e execRec) bool {
		return strings.Contains(e.Stdin, g.Password) && strings.Contains(strings.Join(e.Cmd, " "), "cat >")
	})
	if !ok || !strings.HasPrefix(put.Cmd[len(put.Cmd)-1], "/tmp/cfg-") {
		t.Fatalf("o arquivo de conexão deveria ir para /tmp do contêiner por stdin: %+v", put)
	}
	if _, ok := ex.find(func(e execRec) bool {
		return e.Cmd[0] == "mongodump" && strings.Contains(strings.Join(e.Cmd, " "), "--config=/tmp/cfg-")
	}); !ok {
		t.Error("mongodump deveria ler o arquivo de /tmp")
	}
	if _, ok := ex.find(func(e execRec) bool {
		return e.Cmd[0] == "rm" && strings.Contains(strings.Join(e.Cmd, " "), "/tmp/cfg-")
	}); !ok {
		t.Error("o arquivo de conexão deveria ser apagado")
	}
	noSecretInArgv(t, ex.log(), g.Password)
}

func TestRemoteDockerNeedsDockerThere(t *testing.T) {
	h := newRemoteHarness(t)
	h.dk.FailNext("GET /_ping", 500, "daemon fora")
	if _, err := h.m.CreateWith("cache", Redis, CreateOpts{Node: "srv2", Runtime: store.RuntimeDocker}); err == nil {
		t.Fatal("sem Docker no servidor deveria recusar")
	}
	if _, ok := h.m.Store.GetDatabase("cache"); ok {
		t.Error("a recusa não pode deixar registro")
	}
	if _, err := h.m.CreateWith("cache", Redis, CreateOpts{Node: "srv2", Runtime: store.RuntimeDocker, Version: "7;id"}); err == nil {
		t.Error("versão com injeção")
	}
}
