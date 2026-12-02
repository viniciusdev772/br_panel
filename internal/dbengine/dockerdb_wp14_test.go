package dbengine

import (
	"compress/gzip"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// waitIdle waits for a background backup/restore to finish.
func (f dockerFix) waitIdle(t *testing.T, name string) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); f.m.Busy(name) != "" && time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
	}
	if f.m.Busy(name) != "" {
		t.Fatal("a operação não terminou")
	}
}

// lastExec returns the newest exec of program (cmd[0]).
func (f dockerFix) lastExec(t *testing.T, program string) execRec {
	t.Helper()
	var got *execRec
	for _, e := range f.execLog() {
		if len(e.Cmd) > 0 && e.Cmd[0] == program {
			e := e
			got = &e
		}
	}
	if got == nil {
		t.Fatalf("nenhum %s no contêiner: %v", program, f.execLog())
	}
	return *got
}

// execEnvOf lists the Env of every exec the fake daemon was asked to create.
func (f dockerFix) execEnvs() string {
	var b strings.Builder
	for _, c := range f.dk.CallsTo("POST /containers/") {
		if strings.HasSuffix(c.Path, "/exec") {
			b.Write(c.Body)
			b.WriteByte('\n')
		}
	}
	return b.String()
}

func readGz(t *testing.T, path string) string {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	zr, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	b, err := io.ReadAll(zr)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestCreateDockerMySQLUsesMariaDBImageWithEnvAndNoPostStart(t *testing.T) {
	f := newDockerFix(t)
	d := f.create(t, "my1", MySQL)
	if d.Runtime != "docker" || d.Image != "mariadb:11.8" || d.Username != "root" || d.DBName == "" {
		t.Fatalf("registro: %+v", d)
	}
	body := f.createBody(t)
	env := strings.Join(toStrings(body["Env"]), "\n")
	for _, want := range []string{"MARIADB_ROOT_PASSWORD=" + d.Password, "MARIADB_ROOT_HOST=%", "MARIADB_DATABASE=" + d.DBName} {
		if !strings.Contains(env, want) {
			t.Errorf("env sem %q:\n%s", want, env)
		}
	}
	cmd := toStrings(body["Cmd"])
	if len(cmd) == 0 || cmd[0] != "mariadbd" {
		t.Errorf("cmd = %v", cmd)
	}
	for _, a := range cmd {
		if strings.Contains(a, d.Password) {
			t.Error("senha na linha de comando do contêiner")
		}
	}
	hc := body["HostConfig"].(map[string]any)
	pb := hc["PortBindings"].(map[string]any)["3306/tcp"].([]any)[0].(map[string]any)
	if pb["HostIp"] != "127.0.0.1" {
		t.Errorf("HostIp = %v", pb["HostIp"])
	}
	var data bool
	for _, mt := range hc["Mounts"].([]any) {
		if mt.(map[string]any)["Target"] == "/var/lib/mysql" {
			data = true
		}
	}
	if !data {
		t.Errorf("dados não montados em /var/lib/mysql: %v", hc["Mounts"])
	}
	hcCheck := body["Healthcheck"].(map[string]any)["Test"].([]any)
	if hcCheck[1] != "healthcheck.sh" {
		t.Errorf("healthcheck = %v", hcCheck)
	}
	// the entrypoint created the database and the account: nothing is run in the container
	if n := len(f.execLog()); n != 0 {
		t.Errorf("o provisionamento não deveria usar exec: %v", f.execLog())
	}
	if f.m.State(d) != "active" {
		t.Errorf("estado = %q", f.m.State(d))
	}
}

func TestCreateDockerMongoUsesImageAccountAndConfigdbMount(t *testing.T) {
	f := newDockerFix(t)
	d := f.create(t, "mg1", MongoDB)
	if d.Image != "mongo:8" || d.Username != "admin" {
		t.Fatalf("registro: %+v", d)
	}
	body := f.createBody(t)
	env := strings.Join(toStrings(body["Env"]), "\n")
	for _, want := range []string{"MONGO_INITDB_ROOT_USERNAME=" + d.Username, "MONGO_INITDB_ROOT_PASSWORD=" + d.Password} {
		if !strings.Contains(env, want) {
			t.Errorf("env sem %q:\n%s", want, env)
		}
	}
	for _, a := range toStrings(body["Cmd"]) {
		if strings.Contains(a, d.Password) {
			t.Error("senha na linha de comando do contêiner")
		}
	}
	hc := body["HostConfig"].(map[string]any)
	targets := map[string]bool{}
	for _, mt := range hc["Mounts"].([]any) {
		targets[mt.(map[string]any)["Target"].(string)] = true
	}
	for _, want := range []string{"/data/db", "/data/configdb"} {
		if !targets[want] {
			t.Errorf("sem mount em %s: %v", want, targets)
		}
	}
	if hc["PortBindings"].(map[string]any)["27017/tcp"] == nil {
		t.Errorf("porta 27017 não publicada: %v", hc["PortBindings"])
	}
	// the root user comes from the image's entrypoint: the localhost exception must not be tried
	if n := len(f.execLog()); n != 0 {
		t.Errorf("o provisionamento não deveria usar exec: %v", f.execLog())
	}
	if hc, _ := body["Healthcheck"].(map[string]any); hc == nil || !strings.Contains(strings.Join(toStrings(hc["Test"]), " "), "getent hosts") {
		t.Errorf("healthcheck: %v", body["Healthcheck"])
	}
}

func toStrings(v any) []string {
	var out []string
	if l, ok := v.([]any); ok {
		for _, x := range l {
			if s, ok := x.(string); ok {
				out = append(out, s)
			}
		}
	}
	return out
}

func TestDockerMySQLBackupStreamsDumpWithoutSecretsInArgv(t *testing.T) {
	f := newDockerFix(t)
	d := f.create(t, "my1", MySQL)
	if err := f.m.Backup("my1", "manual"); err != nil {
		t.Fatal(err)
	}
	f.waitIdle(t, "my1")
	b := f.m.Backups("my1")
	if len(b) != 1 || !strings.HasSuffix(b[0].File, ".sql.gz") {
		t.Fatalf("backups = %+v", b)
	}
	if got := readGz(t, filepath.Join(f.m.DBRoot(), "my1", "backups", b[0].File)); !strings.Contains(got, "CREATE TABLE t") {
		t.Errorf("conteúdo = %q", got)
	}
	e := f.lastExec(t, "mariadb-dump")
	joined := strings.Join(e.Cmd, " ")
	for _, want := range []string{"-h 127.0.0.1", "-P 3306", "-u root", "--single-transaction", "--routines", "--triggers", d.DBName} {
		if !strings.Contains(joined, want) {
			t.Errorf("mariadb-dump sem %q: %s", want, joined)
		}
	}
	if strings.Contains(joined, d.Password) || strings.Contains(joined, "--result-file") {
		t.Errorf("mariadb-dump: %s", joined)
	}
	if !strings.Contains(f.execEnvs(), "MYSQL_PWD="+d.Password) {
		t.Error("MYSQL_PWD deveria ir no ambiente do exec")
	}
	if st, err := os.Stat(filepath.Join(f.m.DBRoot(), "my1", "backups", b[0].File)); err != nil || st.Mode().Perm() != 0o600 {
		t.Errorf("modo do arquivo: %v %v", st, err)
	}
}

func TestDockerMySQLRestoreSendsDumpOnStdin(t *testing.T) {
	f := newDockerFix(t)
	d := f.create(t, "my1", MySQL)
	file := "20261201-100000.sql.gz"
	path := filepath.Join(f.m.DBRoot(), "my1", "backups", file)
	if err := gzipTo(strings.NewReader("INSERT INTO t VALUES (1);\n"), path); err != nil {
		t.Fatal(err)
	}
	if err := f.m.Restore("my1", file); err != nil {
		t.Fatal(err)
	}
	f.waitIdle(t, "my1")
	e := f.lastExec(t, "mariadb")
	if e.Stdin != "INSERT INTO t VALUES (1);\n" {
		t.Errorf("stdin = %q", e.Stdin)
	}
	joined := strings.Join(e.Cmd, " ")
	if !strings.HasSuffix(joined, d.DBName) || strings.Contains(joined, d.Password) || strings.Contains(joined, file) {
		t.Errorf("mariadb: %s", joined)
	}
	if got, _ := f.m.Store.GetDatabase("my1"); got.Status != "ready" {
		t.Errorf("status = %q", got.Status)
	}
}

func TestDockerMySQLRestoreOfCorruptFileFails(t *testing.T) {
	f := newDockerFix(t)
	f.create(t, "my1", MySQL)
	file := "20261201-100000.sql.gz"
	if err := os.WriteFile(filepath.Join(f.m.DBRoot(), "my1", "backups", file), []byte("não é gzip"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := f.m.Restore("my1", file); err != nil {
		t.Fatal(err)
	}
	f.waitIdle(t, "my1")
	for _, e := range f.execLog() {
		if len(e.Cmd) > 0 && e.Cmd[0] == "mariadb" {
			t.Errorf("um arquivo corrompido não pode chegar ao banco: %v", e)
		}
	}
	if log, _ := os.ReadFile(f.m.LogPath("my1")); !strings.Contains(string(log), "FALHOU") {
		t.Errorf("log:\n%s", log)
	}
}

func TestDockerMySQLPasswordChangeUsesStdinForBothAccounts(t *testing.T) {
	f := newDockerFix(t)
	d := f.create(t, "my1", MySQL)
	if err := f.m.RegeneratePassword("my1"); err != nil {
		t.Fatal(err)
	}
	nd, _ := f.m.Store.GetDatabase("my1")
	if nd.Password == d.Password {
		t.Fatal("senha não mudou")
	}
	e := f.lastExec(t, "mariadb")
	for _, want := range []string{"ALTER USER 'root'@'%' IDENTIFIED BY '" + nd.Password + "'", "ALTER USER IF EXISTS 'root'@'localhost' IDENTIFIED BY '" + nd.Password + "'"} {
		if !strings.Contains(e.Stdin, want) {
			t.Errorf("stdin sem %q:\n%s", want, e.Stdin)
		}
	}
	if joined := strings.Join(e.Cmd, " "); strings.Contains(joined, nd.Password) || strings.Contains(joined, d.Password) {
		t.Errorf("senha na linha de comando: %s", joined)
	}
	if !strings.Contains(f.execEnvs(), "MYSQL_PWD="+d.Password) {
		t.Error("a conexão deveria usar a senha antiga no ambiente")
	}
}

func TestDockerMySQLTablesPreviewAndCreateUseExec(t *testing.T) {
	f := newDockerFix(t)
	f.create(t, "my1", MySQL)
	tabs, err := f.m.Tables(t.Context(), "my1")
	if err != nil || len(tabs) != 2 || tabs[0] != "users" {
		t.Fatalf("tabelas = %v, %v", tabs, err)
	}
	if err := f.m.CreateItem(t.Context(), "my1", "pessoas", "nome texto"); err != nil {
		t.Fatal(err)
	}
	e := f.lastExec(t, "mariadb")
	joined := strings.Join(e.Cmd, " ")
	if !strings.Contains(joined, "CREATE TABLE `pessoas` (`nome` TEXT)") || !strings.Contains(joined, "-P 3306") {
		t.Errorf("CREATE TABLE: %s", joined)
	}
	if _, err := f.m.Preview(t.Context(), "my1", "users; DROP TABLE x"); err == nil {
		t.Error("nome de tabela inválido aceito")
	}
}

func TestDockerMongoBackupStreamsArchiveWithConfigFile(t *testing.T) {
	f := newDockerFix(t)
	d := f.create(t, "mg1", MongoDB)
	if err := f.m.Backup("mg1", "manual"); err != nil {
		t.Fatal(err)
	}
	f.waitIdle(t, "mg1")
	b := f.m.Backups("mg1")
	if len(b) != 1 || !strings.HasSuffix(b[0].File, ".archive.gz") {
		t.Fatalf("backups = %+v", b)
	}
	if got, _ := os.ReadFile(filepath.Join(f.m.DBRoot(), "mg1", "backups", b[0].File)); string(got) != "ARCHIVE-BYTES" {
		t.Errorf("conteúdo = %q", got)
	}
	e := f.lastExec(t, "mongodump")
	joined := strings.Join(e.Cmd, " ")
	run := filepath.Join(f.m.DBRoot(), "mg1", "run")
	if !strings.Contains(joined, "--config="+run+"/cfg-") || !strings.Contains(joined, "--archive --gzip") {
		t.Errorf("mongodump: %s", joined)
	}
	if strings.Contains(joined, d.Password) || strings.Contains(joined, "mongodb://") {
		t.Errorf("a URI/senha foi para a linha de comando: %s", joined)
	}
	if !strings.Contains(e.Cfg, d.Password) || !strings.Contains(e.Cfg, "authSource=admin") || e.CfgMode != 0o600 {
		t.Errorf("arquivo de configuração: modo %v\n%s", e.CfgMode, e.Cfg)
	}
	if left, _ := filepath.Glob(filepath.Join(run, "cfg-*")); len(left) != 0 {
		t.Errorf("arquivos de configuração esquecidos: %v", left)
	}
}

func TestDockerMongoRestoreStreamsArchiveAndKeepsAccounts(t *testing.T) {
	f := newDockerFix(t)
	d := f.create(t, "mg1", MongoDB)
	file := "20261201-100000.archive.gz"
	if err := os.WriteFile(filepath.Join(f.m.DBRoot(), "mg1", "backups", file), []byte("GZ-ARCHIVE"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := f.m.Restore("mg1", file); err != nil {
		t.Fatal(err)
	}
	f.waitIdle(t, "mg1")
	e := f.lastExec(t, "mongorestore")
	if e.Stdin != "GZ-ARCHIVE" {
		t.Errorf("stdin = %q", e.Stdin)
	}
	joined := strings.Join(e.Cmd, " ")
	for _, want := range []string{"--archive --gzip --drop", "--nsExclude=admin.system.users", "--nsExclude=admin.system.roles"} {
		if !strings.Contains(joined, want) {
			t.Errorf("mongorestore sem %q: %s", want, joined)
		}
	}
	if strings.Contains(joined, d.Password) || strings.Contains(joined, file) {
		t.Errorf("mongorestore: %s", joined)
	}
	if !strings.Contains(e.Cfg, d.Password) || e.CfgMode != 0o600 {
		t.Errorf("arquivo de configuração: modo %v\n%s", e.CfgMode, e.Cfg)
	}
	if got, _ := f.m.Store.GetDatabase("mg1"); got.Status != "ready" {
		t.Errorf("status = %q", got.Status)
	}
}

func TestDockerMongoPasswordTablesAndCreate(t *testing.T) {
	f := newDockerFix(t)
	d := f.create(t, "mg1", MongoDB)
	tabs, err := f.m.Tables(t.Context(), "mg1")
	if err != nil || len(tabs) != 1 || tabs[0] != "clientes" {
		t.Fatalf("coleções = %v, %v", tabs, err)
	}
	if err := f.m.CreateItem(t.Context(), "mg1", "pedidos", `{"n": 1}`); err != nil {
		t.Fatal(err)
	}
	if err := f.m.RegeneratePassword("mg1"); err != nil {
		t.Fatal(err)
	}
	nd, _ := f.m.Store.GetDatabase("mg1")
	if nd.Password == d.Password {
		t.Fatal("senha não mudou")
	}
	for _, e := range f.execLog() {
		if len(e.Cmd) == 0 || e.Cmd[0] != "mongosh" {
			continue
		}
		joined := strings.Join(e.Cmd, " ")
		if strings.Contains(joined, nd.Password) || strings.Contains(joined, d.Password) || strings.Contains(joined, "mongodb://") {
			t.Errorf("segredo na linha de comando do mongosh: %s", joined)
		}
		if !strings.Contains(joined, "--file "+filepath.Join(f.m.DBRoot(), "mg1", "run")+"/eval-") {
			t.Errorf("o script deveria estar na pasta run: %s", joined)
		}
	}
}

// The streamed backups land in the same folder under the same naming rules as the host ones (the
// fake daemon cannot write the files pg_dump and redis-cli create inside the container).
func TestDockerBackupFileExtensionsPerKind(t *testing.T) {
	f := newDockerFix(t)
	for name, c := range map[string]struct {
		k   Kind
		ext string
	}{"my1": {MySQL, ".sql.gz"}, "mg1": {MongoDB, ".archive.gz"}} {
		f.create(t, name, c.k)
		if err := f.m.Backup(name, "manual"); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		f.waitIdle(t, name)
		b := f.m.Backups(name)
		if len(b) != 1 || !strings.HasSuffix(b[0].File, c.ext) || !ValidBackupFile(b[0].File) {
			t.Errorf("%s: %+v", name, b)
		}
	}
}
