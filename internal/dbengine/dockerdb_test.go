package dbengine

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/viniciusdev772/br_panel/internal/docker"
	"github.com/viniciusdev772/br_panel/internal/docker/dockertest"
	"github.com/viniciusdev772/br_panel/internal/store"
)

type execRec struct {
	Container string
	Cmd       []string
	Stdin     string
	// Cfg is the content of the --config file an exec was given (read while the exec ran: the
	// panel removes it right after); CfgMode its permission bits.
	Cfg     string
	CfgMode os.FileMode
}

type dockerFix struct {
	m     *Manager
	dk    *dockertest.Server
	mu    *sync.Mutex
	execs *[]execRec
}

func (f dockerFix) execLog() []execRec {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]execRec(nil), *f.execs...)
}

func newDockerFix(t *testing.T) dockerFix {
	t.Helper()
	fakeSystemctl(t, "")
	m := newTestManager(t)
	_ = os.MkdirAll(filepath.Join(m.DataDir, "logs"), 0o755)
	dk := dockertest.New(t)
	m.Docker = func() *docker.Client { return dk.Client() }
	dk.AddImage("postgres:17", dockertest.ImageSpec{User: "999:999", ExposedPorts: []string{"5432/tcp"}, Healthcheck: []string{"CMD-SHELL", "true"}, Cmd: []string{"postgres"}})
	dk.AddImage("postgres:18", dockertest.ImageSpec{User: "999:999", ExposedPorts: []string{"5432/tcp"}, Healthcheck: []string{"CMD-SHELL", "true"}, Cmd: []string{"postgres"}})
	dk.AddImage("valkey/valkey:8-alpine", dockertest.ImageSpec{User: "999:999", ExposedPorts: []string{"6379/tcp"}, Healthcheck: []string{"CMD-SHELL", "true"}, Cmd: []string{"valkey-server"}})
	dk.AddImage("redis:7-alpine", dockertest.ImageSpec{User: "999:999", ExposedPorts: []string{"6379/tcp"}, Healthcheck: []string{"CMD-SHELL", "true"}, Cmd: []string{"redis-server"}})
	dk.AddImage("mariadb:11.8", dockertest.ImageSpec{User: "999:999", ExposedPorts: []string{"3306/tcp"}, Healthcheck: []string{"CMD", "true"}, Cmd: []string{"mariadbd"}})
	dk.AddImage("mongo:8", dockertest.ImageSpec{User: "999:999", ExposedPorts: []string{"27017/tcp"}, Healthcheck: []string{"CMD-SHELL", "true"}, Cmd: []string{"mongod"}})
	dk.AddImage(dockertest.Alpine, dockertest.ImageSpec{})
	var mu sync.Mutex
	var execs []execRec
	dk.ExecHook = func(c string, cmd []string, stdin string) (string, string, int, bool) {
		rec := execRec{Container: c, Cmd: cmd, Stdin: stdin}
		for _, a := range cmd {
			if p, ok := strings.CutPrefix(a, "--config="); ok {
				if raw, err := os.ReadFile(p); err == nil {
					rec.Cfg = string(raw)
				}
				if st, err := os.Stat(p); err == nil {
					rec.CfgMode = st.Mode().Perm()
				}
			}
		}
		mu.Lock()
		execs = append(execs, rec)
		mu.Unlock()
		if len(cmd) == 0 {
			return "", "", 0, true
		}
		joined := strings.Join(cmd, " ")
		switch cmd[0] {
		case "psql":
			if strings.Contains(joined, "FROM pg_database") {
				return "1\n", "", 0, true
			}
		case "mariadb-dump":
			return "-- dump\nCREATE TABLE t (id INT);\n", "", 0, true
		case "mariadb":
			if strings.Contains(joined, "SHOW TABLES") {
				return "Tables_in_app\nusers\norders\n", "", 0, true
			}
		case "mongodump":
			return "ARCHIVE-BYTES", "", 0, true
		case "mongosh":
			return "[\"clientes\"]\n", "", 0, true
		}
		return "", "", 0, true
	}
	return dockerFix{m: m, dk: dk, mu: &mu, execs: &execs}
}

func (f dockerFix) create(t *testing.T, name string, k Kind) store.Database {
	t.Helper()
	d, err := f.m.CreateWith(name, k, CreateOpts{Runtime: store.RuntimeDocker})
	if err != nil {
		t.Fatal(err)
	}
	f.waitStatus(t, name, store.DBReady)
	got, _ := f.m.Store.GetDatabase(name)
	_ = d
	return got
}

func (f dockerFix) waitStatus(t *testing.T, name, want string) {
	t.Helper()
	for end := time.Now().Add(15 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if d, ok := f.m.Store.GetDatabase(name); ok && d.Status == want {
			return
		}
	}
	d, _ := f.m.Store.GetDatabase(name)
	log, _ := os.ReadFile(f.m.LogPath(name))
	t.Fatalf("status de %s = %q, esperado %q\n%s", name, d.Status, want, log)
}

// createBody decodes the last create call of the fake (the container spec the panel sent).
func (f dockerFix) createBody(t *testing.T) map[string]any {
	t.Helper()
	calls := f.dk.CallsTo("POST /containers/create")
	if len(calls) == 0 {
		t.Fatal("nenhum create")
	}
	var b map[string]any
	if err := json.Unmarshal(calls[len(calls)-1].Body, &b); err != nil {
		t.Fatal(err)
	}
	return b
}

func TestDockerImage(t *testing.T) {
	for _, c := range []struct {
		k       Kind
		version string
		want    string
		bad     bool
	}{
		{Postgres, "", "postgres:18", false},
		{Postgres, "17", "postgres:17", false},
		{Postgres, "16.4", "postgres:16.4", false},
		{Redis, "", "valkey/valkey:8-alpine", false},
		{Redis, "valkey", "valkey/valkey:8-alpine", false},
		{Redis, "redis", "redis:7-alpine", false},
		{Redis, "7.4", "redis:7.4-alpine", false},
		{Redis, "7.4-bookworm", "redis:7.4-bookworm", false},
		{Postgres, "17 --privileged", "", true},
		{Postgres, "evil/image:1", "", true},
		{Postgres, "a@sha256:x", "", true},
		{MongoDB, "", "mongo:8", false},
		{MongoDB, "7.0", "mongo:7.0", false},
		{MySQL, "", "mariadb:11.8", false},
		{MySQL, "10.11", "mariadb:10.11", false},
		{MySQL, "11; rm", "", true},
		{Kind("oracle"), "", "", true},
	} {
		got, err := DockerImage(c.k, c.version)
		if (err != nil) != c.bad || got != c.want {
			t.Errorf("DockerImage(%s, %q) = %q, %v", c.k, c.version, got, err)
		}
	}
}

func TestParseOwner(t *testing.T) {
	for in, want := range map[string]owner{"70": {70, 70}, "999:998": {999, 998}} {
		if got, ok := parseOwner(in); !ok || got != want {
			t.Errorf("%q = %+v %v", in, got, ok)
		}
	}
	for _, bad := range []string{"", "postgres", "redis:redis", "-1", "1:x"} {
		if _, ok := parseOwner(bad); ok {
			t.Errorf("%q deveria exigir consulta", bad)
		}
	}
}

func TestContainerSpecIsHardenedAndPublishesLoopback(t *testing.T) {
	m := newTestManager(t)
	inst := m.Instance(store.Database{Name: "pg", Kind: "postgres", Port: 5433, Username: "postgres", Password: "pw", DBName: "app", Runtime: "docker", Image: "postgres:17"})
	k, err := kindOf(inst)
	if err != nil {
		t.Fatal(err)
	}
	s := m.containerSpec(inst, k)
	if s.Name != "brpaneldb-pg" || s.Network != "brpanel-db-pg" || len(s.Aliases) != 1 || s.Aliases[0] != "pg" {
		t.Errorf("nome/rede: %+v", s)
	}
	if len(s.Publish) != 1 || s.Publish[0].HostIP != "127.0.0.1" || s.Publish[0].Public || s.Publish[0].HostPort != 5433 || s.Publish[0].ContainerPort != 5432 {
		t.Errorf("publicação: %+v", s.Publish)
	}
	if s.Restart != "unless-stopped" || !s.Init || s.PidsLimit == nil || *s.PidsLimit <= 0 || s.StopTimeout == nil || *s.StopTimeout != 60 {
		t.Errorf("ciclo de vida/limites: %+v", s)
	}
	if len(s.CapDrop) != 1 || s.CapDrop[0] != "ALL" || len(s.SecurityOpt) != 1 || s.SecurityOpt[0] != "no-new-privileges:true" {
		t.Errorf("privilégios: drop=%v opt=%v", s.CapDrop, s.SecurityOpt)
	}
	for _, c := range s.CapAdd {
		if c == "SYS_ADMIN" || c == "NET_ADMIN" {
			t.Errorf("capability perigosa %s", c)
		}
	}
	if s.LogType != "local" || s.Healthcheck == nil {
		t.Errorf("logs/saúde: %+v", s)
	}
	// data goes to the image's path; backups and run are mounted at their own absolute path
	want := map[string]string{inst.DataDir(): "/var/lib/postgresql/data", inst.BackupDir(): inst.BackupDir(), inst.RunDir(): inst.RunDir()}
	for _, mt := range s.Mounts {
		if want[mt.Source] != mt.Target || mt.Type != "bind" {
			t.Errorf("mount inesperado %+v", mt)
		}
		delete(want, mt.Source)
	}
	if len(want) != 0 {
		t.Errorf("mounts ausentes: %v", want)
	}
	if !contains(s.Env, "POSTGRES_PASSWORD=pw") || !contains(s.Env, "PGDATA=/var/lib/postgresql/data/pgdata") {
		t.Errorf("env: %v", s.Env)
	}

	inst.Public = true
	if p := m.containerSpec(inst, k).Publish[0]; p.HostIP != "0.0.0.0" || !p.Public {
		t.Errorf("público: %+v", p)
	}
}

func contains(l []string, v string) bool {
	for _, x := range l {
		if x == v {
			return true
		}
	}
	return false
}

func TestCreateDockerPostgresProvisions(t *testing.T) {
	f := newDockerFix(t)
	d := f.create(t, "pg1", Postgres)
	if d.Runtime != "docker" || d.Image != "postgres:18" || d.Port == 0 {
		t.Fatalf("registro: %+v", d)
	}
	if got := f.dk.ContainerNames(); len(got) != 1 || got[0] != "brpaneldb-pg1" {
		t.Fatalf("contêineres: %v", got)
	}
	// the folders of the shared tree exist and the first start went through the network of the db
	for _, sub := range []string{"data", "backups", "conf", "run"} {
		if st, err := os.Stat(filepath.Join(f.m.DBRoot(), "pg1", sub)); err != nil || !st.IsDir() {
			t.Errorf("pasta %s: %v", sub, err)
		}
	}
	if len(f.dk.CallsTo("POST /networks/create")) == 0 {
		t.Error("a rede brpanel-db-pg1 não foi criada")
	}
	body := f.createBody(t)
	hc := body["HostConfig"].(map[string]any)
	pb := hc["PortBindings"].(map[string]any)["5432/tcp"].([]any)[0].(map[string]any)
	if pb["HostIp"] != "127.0.0.1" {
		t.Errorf("HostIp = %v", pb["HostIp"])
	}
	if hc["RestartPolicy"].(map[string]any)["Name"] != "unless-stopped" {
		t.Errorf("restart: %v", hc["RestartPolicy"])
	}
	lab := body["Labels"].(map[string]any)
	if lab["brpanel.kind"] != "db" || lab["brpanel.db"] != "pg1" || lab["brpanel.managed"] != "1" {
		t.Errorf("rótulos: %v", lab)
	}
	if st, state := f.m.State(d), ""; st != "active" {
		t.Errorf("estado = %q %s", st, state)
	}
	// postStart asked the engine whether the database exists, through exec, not through the host
	found := false
	for _, e := range f.execLog() {
		if e.Container == "brpaneldb-pg1" && len(e.Cmd) > 0 && e.Cmd[0] == "psql" {
			found = true
		}
	}
	if !found {
		t.Errorf("nenhum psql no contêiner: %v", f.execLog())
	}
}

func TestCreateDockerRedisWritesConfOutsideArgv(t *testing.T) {
	f := newDockerFix(t)
	d := f.create(t, "cache", Redis)
	conf := filepath.Join(f.m.DBRoot(), "cache", "conf", "redis.conf")
	raw, err := os.ReadFile(conf)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "requirepass "+d.Password) || !strings.Contains(string(raw), "dir /data") {
		t.Errorf("redis.conf:\n%s", raw)
	}
	if st, _ := os.Stat(conf); st.Mode().Perm() != 0o600 {
		t.Errorf("modo %v", st.Mode().Perm())
	}
	body := f.createBody(t)
	if strings.Contains(string(f.dk.CallsTo("POST /containers/create")[0].Body), `"Cmd":["valkey-server","/conf/redis.conf"`) == false {
		t.Errorf("cmd: %v", body["Cmd"])
	}
	for _, a := range body["Cmd"].([]any) {
		if strings.Contains(a.(string), d.Password) {
			t.Error("senha na linha de comando do contêiner")
		}
	}
	hc := body["HostConfig"].(map[string]any)
	var hasConf bool
	for _, mt := range hc["Mounts"].([]any) {
		m := mt.(map[string]any)
		if m["Target"] == "/conf" && m["ReadOnly"] == true {
			hasConf = true
		}
	}
	if !hasConf {
		t.Errorf("conf somente leitura ausente: %v", hc["Mounts"])
	}
}

func TestDockerControlStopStartRestartAndRecreate(t *testing.T) {
	f := newDockerFix(t)
	d := f.create(t, "pg1", Postgres)
	for action, want := range map[string]string{"stop": "inactive", "start": "active", "restart": "active"} {
		if err := f.m.Control("pg1", action); err != nil {
			t.Fatalf("%s: %v", action, err)
		}
		if got := f.m.State(d); got != want {
			t.Errorf("depois de %s: %q, esperado %q", action, got, want)
		}
	}
	if err := f.m.Control("pg1", "apague-tudo"); err == nil {
		t.Error("ação inválida aceita")
	}
	// the container vanished (a manual prune): start builds it again from the record
	cli := f.dk.Client()
	if err := cli.RemoveContainer(context.Background(), "brpaneldb-pg1", true, false); err != nil {
		t.Fatal(err)
	}
	if got := f.m.State(d); got != "inactive" {
		t.Errorf("sem contêiner = %q", got)
	}
	if err := f.m.Control("pg1", "start"); err != nil {
		t.Fatal(err)
	}
	if got := f.m.State(d); got != "active" {
		t.Errorf("recriado = %q", got)
	}
}

func TestDockerSetPublicRecreatesWithNewHostIP(t *testing.T) {
	f := newDockerFix(t)
	f.create(t, "pg1", Postgres)
	before := len(f.dk.CallsTo("POST /containers/create"))
	if err := f.m.SetPublic("pg1", true); err != nil {
		t.Fatal(err)
	}
	if len(f.dk.CallsTo("POST /containers/create")) != before+1 {
		t.Fatal("o contêiner deveria ser recriado")
	}
	hc := f.createBody(t)["HostConfig"].(map[string]any)
	pb := hc["PortBindings"].(map[string]any)["5432/tcp"].([]any)[0].(map[string]any)
	if pb["HostIp"] != "0.0.0.0" {
		t.Errorf("HostIp = %v", pb["HostIp"])
	}
	if d, _ := f.m.Store.GetDatabase("pg1"); !d.Public {
		t.Error("registro não ficou público")
	}
	if err := f.m.SetPublic("pg1", false); err != nil {
		t.Fatal(err)
	}
	hc = f.createBody(t)["HostConfig"].(map[string]any)
	if hc["PortBindings"].(map[string]any)["5432/tcp"].([]any)[0].(map[string]any)["HostIp"] != "127.0.0.1" {
		t.Error("voltou a publicar fora do loopback")
	}
	if got := f.dk.ContainerNames(); len(got) != 1 {
		t.Errorf("contêineres: %v", got)
	}
}

func TestDockerDeleteRefusedWhileAppsAttached(t *testing.T) {
	f := newDockerFix(t)
	f.create(t, "pg1", Postgres)
	cli := f.dk.Client()
	ctx := context.Background()
	c, err := cli.CreateContainer(ctx, docker.ContainerSpec{Name: "brp-web-r1-0", Image: dockertest.Alpine, Network: "brpanel-db-pg1",
		Labels: map[string]string{"brpanel.kind": "app", "brpanel.app": "web"}})
	if err != nil {
		t.Fatal(err)
	}
	err = f.m.Delete("pg1")
	if err == nil || !strings.Contains(err.Error(), "web") {
		t.Fatalf("exclusão deveria citar o app web: %v", err)
	}
	if _, ok := f.m.Store.GetDatabase("pg1"); !ok {
		t.Error("o registro foi apagado apesar da recusa")
	}
	if err := cli.RemoveContainer(ctx, c.ID, true, false); err != nil {
		t.Fatal(err)
	}
	if err := f.m.Delete("pg1"); err != nil {
		t.Fatal(err)
	}
	if names := f.dk.ContainerNames(); len(names) != 0 {
		t.Errorf("sobrou contêiner: %v", names)
	}
	if _, err := cli.InspectNetwork(ctx, "brpanel-db-pg1"); !docker.IsNotFound(err) {
		t.Errorf("a rede deveria ter sido removida: %v", err)
	}
	if _, err := os.Stat(filepath.Join(f.m.DBRoot(), "pg1")); !os.IsNotExist(err) {
		t.Errorf("os dados deveriam ter sido removidos: %v", err)
	}
	if _, ok := f.m.Store.GetDatabase("pg1"); ok {
		t.Error("registro continua")
	}
}

func TestDockerDeleteForceDetachesApps(t *testing.T) {
	f := newDockerFix(t)
	f.create(t, "pg1", Postgres)
	cli := f.dk.Client()
	if _, err := cli.CreateContainer(context.Background(), docker.ContainerSpec{Name: "brp-web-r1-0", Image: dockertest.Alpine, Network: "brpanel-db-pg1",
		Labels: map[string]string{"brpanel.kind": "app", "brpanel.app": "web"}}); err != nil {
		t.Fatal(err)
	}
	if err := f.m.DeleteForce("pg1", true); err != nil {
		t.Fatal(err)
	}
	if _, ok := f.m.Store.GetDatabase("pg1"); ok {
		t.Error("registro continua")
	}
}

// Backups and the data browser run the engine's own client inside the container; secrets travel
// in the exec environment or on stdin, never in the command line.
func TestDockerBackupAndPasswordUseExecWithoutSecretsInArgv(t *testing.T) {
	f := newDockerFix(t)
	d := f.create(t, "pg1", Postgres)
	if err := f.m.Backup("pg1", "manual"); err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(5 * time.Second); f.m.Busy("pg1") != "" && time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
	}
	var dump *execRec
	for _, e := range f.execLog() {
		if len(e.Cmd) > 0 && e.Cmd[0] == "pg_dump" {
			e := e
			dump = &e
		}
	}
	if dump == nil {
		t.Fatalf("pg_dump não rodou no contêiner: %v", f.execLog())
	}
	// The dump streams out of the container (no file there), one pg_dump per database, each after
	// the header that recreates and connects to it.
	joined := strings.Join(dump.Cmd, " ")
	if !strings.Contains(joined, "-p 5432") || strings.Contains(joined, " -f ") || dump.Cmd[len(dump.Cmd)-1] != d.DBName || strings.Contains(joined, d.Password) {
		t.Errorf("pg_dump: %s", joined)
	}
	if b := f.m.Backups("pg1"); len(b) != 1 || !strings.HasSuffix(b[0].File, ".sql.gz") {
		t.Errorf("backups = %+v", b)
	} else if got := readGz(t, filepath.Join(f.m.DBRoot(), "pg1", "backups", b[0].File)); !strings.Contains(got, `\connect "`+d.DBName+`"`) {
		t.Errorf("conteúdo = %q", got)
	}
	execBody := f.dk.CallsTo("POST /containers/")
	var sawEnv bool
	for _, c := range execBody {
		if strings.HasSuffix(c.Path, "/exec") && strings.Contains(string(c.Body), "PGPASSWORD="+d.Password) {
			sawEnv = true
		}
	}
	if !sawEnv {
		t.Error("PGPASSWORD deveria ir no ambiente do exec")
	}

	if err := f.m.RegeneratePassword("pg1"); err != nil {
		t.Fatal(err)
	}
	nd, _ := f.m.Store.GetDatabase("pg1")
	if nd.Password == d.Password {
		t.Error("senha não mudou")
	}
	var alter *execRec
	for _, e := range f.execLog() {
		if strings.Contains(e.Stdin, "ALTER USER") {
			e := e
			alter = &e
		}
	}
	if alter == nil || !strings.Contains(alter.Stdin, nd.Password) {
		t.Fatalf("ALTER USER deveria vir por stdin: %v", f.execLog())
	}
	if strings.Contains(strings.Join(alter.Cmd, " "), nd.Password) {
		t.Error("nova senha na linha de comando do exec")
	}
}

func TestDockerRedisRestoreReplacesDump(t *testing.T) {
	f := newDockerFix(t)
	f.create(t, "cache", Redis)
	root := filepath.Join(f.m.DBRoot(), "cache")
	_ = os.MkdirAll(filepath.Join(root, "data", "appendonlydir"), 0o750)
	backup := filepath.Join(root, "backups", "20261201-100000.rdb")
	if err := os.WriteFile(backup, []byte("REDIS0011-snapshot"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := f.m.Restore("cache", "20261201-100000.rdb"); err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(5 * time.Second); f.m.Busy("cache") != "" && time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
	}
	got, err := os.ReadFile(filepath.Join(root, "data", "dump.rdb"))
	if err != nil || string(got) != "REDIS0011-snapshot" {
		t.Fatalf("dump.rdb = %q, %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(root, "data", "appendonlydir")); !os.IsNotExist(err) {
		t.Error("o diretório append-only deveria ter sido removido")
	}
	d, _ := f.m.Store.GetDatabase("cache")
	if f.m.State(d) != "active" {
		t.Error("o contêiner deveria ter sido religado depois da restauração")
	}
}

func TestDockerStatusWithoutDaemonIsUnknown(t *testing.T) {
	m := newTestManager(t)
	d := store.Database{Name: "pg1", Kind: "postgres", Runtime: "docker"}
	if st, info := m.Status(d); st != "unknown" || info.SubState == "" {
		t.Errorf("sem cliente: %q %+v", st, info)
	}
	if got := m.Logs(d, 10); !strings.Contains(got, "Docker") {
		t.Errorf("logs: %q", got)
	}
}

func TestDockerLogsAndStatusInfo(t *testing.T) {
	f := newDockerFix(t)
	d := f.create(t, "pg1", Postgres)
	st, info := f.m.Status(d)
	if st != "active" || info.PID == 0 {
		t.Errorf("%q %+v", st, info)
	}
	_ = f.m.Logs(d, 20) // must not panic or hang
}

func TestCreateWithRejectsBadInput(t *testing.T) {
	f := newDockerFix(t)
	for _, o := range []CreateOpts{{Runtime: "vm"}, {Runtime: "docker", Version: "17;rm"}, {Version: "17"}} {
		if _, err := f.m.CreateWith("pgx", Postgres, o); err == nil {
			t.Errorf("%+v deveria falhar", o)
		}
	}
	if _, err := f.m.CreateWith("pgx", Kind("oracle"), CreateOpts{Runtime: "docker"}); err == nil {
		t.Error("motor desconhecido não roda em contêiner")
	}
	if _, err := f.m.CreateWith("Bad Name", Postgres, CreateOpts{Runtime: "docker"}); err == nil {
		t.Error("nome inválido")
	}
	if len(f.m.Store.ListDatabases()) != 0 {
		t.Error("nada deveria ter sido gravado")
	}
	m := newTestManager(t) // no daemon configured
	if _, err := m.CreateWith("pgx", Postgres, CreateOpts{Runtime: "docker"}); err == nil {
		t.Error("sem Docker deveria falhar")
	}
}

// A failing container start leaves the database "failed", with the daemon's reason in its log.
func TestDockerProvisionFailureMarksFailed(t *testing.T) {
	f := newDockerFix(t)
	f.dk.FailNext("POST /containers/create", 500, "sem espaço")
	if _, err := f.m.CreateWith("pg1", Postgres, CreateOpts{Runtime: "docker"}); err != nil {
		t.Fatal(err)
	}
	f.waitStatus(t, "pg1", store.DBFailed)
	if log, _ := os.ReadFile(f.m.LogPath("pg1")); !strings.Contains(string(log), "sem espaço") {
		t.Errorf("log:\n%s", log)
	}
}

func TestResolveOwnerFromImageUser(t *testing.T) {
	f := newDockerFix(t)
	o, err := resolveOwner(context.Background(), f.dk.Client(), "postgres:17", "postgres", nil, os.Stderr)
	if err != nil || o != (owner{999, 999}) {
		t.Fatalf("%+v %v", o, err)
	}
	if len(f.dk.CallsTo("POST /containers/create")) != 0 {
		t.Error("com User numérico não precisa de contêiner de consulta")
	}
}

func TestConnectionsOfDockerDBListsContainerURL(t *testing.T) {
	m := newTestManager(t)
	d := store.Database{Name: "pg1", Kind: "postgres", Port: 5433, Username: "postgres", Password: "pw", DBName: "app", Runtime: "docker"}
	var internal string
	for _, c := range m.Connections(d) {
		if strings.Contains(c.Label, "contêiner") {
			internal = c.Value
		}
	}
	if internal != "postgresql://postgres:pw@pg1:5432/app" {
		t.Errorf("url interna = %q", internal)
	}
}

// An app that references a Docker database gets the database's network back even when a prune
// removed it, and the database container is attached to it.
func TestEnsureDBNetworkRepairsNetwork(t *testing.T) {
	f := newDockerFix(t)
	f.create(t, "pg1", Postgres)
	cli := f.dk.Client()
	ctx := context.Background()
	if err := cli.DisconnectNetwork(ctx, "brpanel-db-pg1", "brpaneldb-pg1", true); err != nil {
		t.Fatal(err)
	}
	if err := f.m.EnsureDBNetwork(ctx, "pg1"); err != nil {
		t.Fatal(err)
	}
	n, err := cli.InspectNetwork(ctx, "brpanel-db-pg1")
	if err != nil || len(n.Containers) != 1 {
		t.Fatalf("o contêiner do banco deveria voltar à rede: %+v %v", n, err)
	}
	if err := f.m.EnsureDBNetwork(ctx, "pg1"); err != nil { // idempotent
		t.Fatal(err)
	}
}
