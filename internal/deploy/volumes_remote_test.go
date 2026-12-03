package deploy

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/viniciusdev772/br_panel/internal/agent"
	"github.com/viniciusdev772/br_panel/internal/githubapp"
	"github.com/viniciusdev772/br_panel/internal/node"
	"github.com/viniciusdev772/br_panel/internal/settings"
	"github.com/viniciusdev772/br_panel/internal/store"
	"github.com/viniciusdev772/br_panel/internal/volume"
)

// rooted is a whole server in a folder: every absolute path the panel names lives under root, so
// two of them (and the panel's own disk) can hold the same app without sharing a file. systemctl
// is recorded (units are "active" until stopped), commands run as the test's user.
type rooted struct {
	node.Local
	name, root, data string
	mu               sync.Mutex
	calls            []string
	stopped          bool
	failRestart      bool
	// hooks on the storage route, to break a copy half way
	extractHook func(r io.Reader) io.Reader
	sumOverride string
}

func (s *rooted) m(p string) string {
	if strings.HasPrefix(p, "/") && s.root != "" {
		return s.root + p
	}
	return p
}
func (s *rooted) rec(x string) { s.mu.Lock(); s.calls = append(s.calls, x); s.mu.Unlock() }
func (s *rooted) text() string { s.mu.Lock(); defer s.mu.Unlock(); return strings.Join(s.calls, "\n") }

func (s *rooted) Systemctl(_ context.Context, _ io.Writer, args ...string) error {
	s.rec("systemctl " + strings.Join(args, " "))
	if len(args) > 0 && args[0] == "restart" && s.failRestart {
		return errors.New("falhou de propósito")
	}
	return nil
}
func (s *rooted) Ctl(args ...string) (string, error) {
	s.rec("ctl " + strings.Join(args, " "))
	s.mu.Lock()
	switch args[0] {
	case "stop", "disable":
		s.stopped = true
	case "start", "restart":
		s.stopped = false
	}
	s.mu.Unlock()
	return "", nil
}
func (s *rooted) UnitsState([]string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped {
		return "inactive"
	}
	return "active"
}
func (s *rooted) EnsureUser(string) error { return nil }
func (s *rooted) WriteFile(p string, b []byte, perm os.FileMode) error {
	return s.Local.WriteFile(s.m(p), b, perm)
}
func (s *rooted) Remove(p string) error    { return s.Local.Remove(s.m(p)) }
func (s *rooted) Exists(p string) bool     { return s.Local.Exists(s.m(p)) }
func (s *rooted) RemoveAll(p string) error { return s.Local.RemoveAll(s.m(p)) }
func (s *rooted) MkdirAll(p, _ string) error {
	return s.Local.MkdirAll(s.m(p), "")
}
func (s *rooted) Listening(context.Context, string, int, time.Duration) bool { return true }
func (s *rooted) Project(src, root string) (node.ProjectInfo, error) {
	return s.Local.Project(s.m(src), root)
}
func (s *rooted) Exec(ctx context.Context, c node.Cmd, out io.Writer) error {
	c.User = ""
	c.Dir = s.m(c.Dir)
	fix := func(x string) string {
		if s.root == "" {
			return x
		}
		return strings.ReplaceAll(x, s.data, s.root+s.data)
	}
	args := make([]string, len(c.Args))
	for i, a := range c.Args {
		args[i] = fix(a)
	}
	c.Args = args
	env := make([]string, len(c.Env))
	for i, e := range c.Env {
		env[i] = fix(e)
	}
	c.Env = env
	return s.Local.Exec(ctx, c, out)
}

func (s *rooted) PrepareVolume(p string, o node.Owner) error { return s.Local.PrepareVolume(s.m(p), o) }
func (s *rooted) PrepareFile(p, c string, o node.Owner) error {
	return s.Local.PrepareFile(s.m(p), c, o)
}
func (s *rooted) PrepareMountPoint(p string, f bool) error {
	return s.Local.PrepareMountPoint(s.m(p), f)
}
func (s *rooted) CheckBind(p string, d bool) error { return s.Local.CheckBind(s.m(p), d) }
func (s *rooted) VolumeArchive(ctx context.Context, r node.VolumeArchiveReq, w io.Writer) (string, error) {
	s.rec("archive " + r.Dir)
	r.Dir = s.m(r.Dir)
	return s.Local.VolumeArchive(ctx, r, w)
}
func (s *rooted) VolumeExtract(ctx context.Context, r node.VolumeExtractReq, in io.Reader) (string, error) {
	s.rec("extract " + r.Dir)
	r.Dir = s.m(r.Dir)
	if s.extractHook != nil {
		in = s.extractHook(in)
	}
	sum, err := s.Local.VolumeExtract(ctx, r, in)
	if err == nil && s.sumOverride != "" {
		sum = s.sumOverride
	}
	return sum, err
}
func (s *rooted) VolumeSwap(dir string) error {
	s.rec("swap " + dir)
	return s.Local.VolumeSwap(s.m(dir))
}

// path is where the panel-space path p really is on the server.
func (s *rooted) path(p string) string { return s.m(p) }

// twoServers is a panel with the servers srv2 and srv3 (and its own disk as "Este servidor"), each
// in its own folder, behind real agent handlers over HTTP.
type twoServers struct {
	d            *Deployer
	st           *store.Store
	here, s2, s3 *rooted
	data         string
	set          *settings.Settings
}

func newTwoServers(t *testing.T) *twoServers {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("precisa do git")
	}
	if os.Getuid() != 0 {
		t.Skip("precisa de root (donos dos arquivos)")
	}
	data := t.TempDir()
	st := openTestStore(t)
	st.UseKey(testBox(t))
	set := settings.Default()
	set.AppUser = "nobody"
	set.UnitDir = filepath.Join(data, "units")
	set.NginxDir = filepath.Join(data, "nginx")
	d := New(st, data, func() settings.Settings { return set }, func() *githubapp.Client { return nil })
	d.gitProtocols = "file:https:ssh"
	if err := os.MkdirAll(filepath.Join(data, "logs"), 0o750); err != nil {
		t.Fatal(err)
	}
	ts := &twoServers{d: d, st: st, data: data, set: &set}
	ts.here = &rooted{name: "local", data: data}
	ts.s2 = &rooted{name: "srv2", root: t.TempDir(), data: data}
	ts.s3 = &rooted{name: "srv3", root: t.TempDir(), data: data}
	d.Server = ts.here
	roots := []string{data, set.UnitDir}
	remotes := map[string]node.Node{}
	for _, s := range []*rooted{ts.s2, ts.s3} {
		hs := httptest.NewServer(agent.Handler(s, agent.Policy{Roots: roots, PanelHost: "192.0.2.1"}))
		t.Cleanup(hs.Close)
		addr := strings.TrimPrefix(hs.URL, "http://")
		remotes[s.name] = node.NewRemote(s.name, func(ctx context.Context) (net.Conn, error) {
			var dl net.Dialer
			return dl.DialContext(ctx, "tcp", addr)
		})
	}
	d.Servers = func(name string) node.Node { return remotes[name] }
	now := time.Now()
	for _, n := range []string{"srv2", "srv3"} {
		if err := st.AddNode(store.Node{Name: n, CertFP: "fp-" + n, Created: now, LastSeen: now}); err != nil {
			t.Fatal(err)
		}
	}
	return ts
}

func (ts *twoServers) server(name string) *rooted {
	switch name {
	case "srv2":
		return ts.s2
	case "srv3":
		return ts.s3
	}
	return ts.here
}

// publish creates the app "api" on server with a volume "dados" (target data), a file mount and a
// host folder, and deploys it.
func (ts *twoServers) publish(t *testing.T, server string) {
	t.Helper()
	repo := gitRepo(t, map[string]string{"brpanel.json": `{"build":"true","start":"echo rodando"}`}, nil)
	if err := ts.st.Create(store.App{Name: "api", Repo: repo, Branch: "main", Replicas: 1, Node: server}); err != nil {
		t.Fatal(err)
	}
	for _, mo := range []store.Mount{
		{App: "api", Name: "dados", Kind: store.MountVolume, Target: "data"},
		{App: "api", Name: "conf", Kind: store.MountFile, Target: "conf.txt", Content: "chave=valor\n"},
	} {
		if _, err := ts.st.AddMount(mo); err != nil {
			t.Fatal(err)
		}
	}
	if !ts.d.Start("api", "teste") {
		t.Fatal("Start")
	}
	waitDeployed(t, ts.d, "api")
}

func (ts *twoServers) volDir(s *rooted) string { return s.path(ts.d.Paths.VolumeDir("api", "dados")) }

// fill writes the sample tree into the volume of s, as the app user.
func (ts *twoServers) fill(t *testing.T, s *rooted) {
	t.Helper()
	dir := ts.volDir(s)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.MkdirAll(filepath.Join(dir, "sub/fundo"), 0o750))
	must(os.WriteFile(filepath.Join(dir, "a.txt"), []byte("conteudo A"), 0o640))
	must(os.WriteFile(filepath.Join(dir, "sub/b.bin"), bytes.Repeat([]byte{7}, 300_000), 0o600))
	must(os.WriteFile(filepath.Join(dir, "sub/fundo/c.txt"), []byte("fundo"), 0o644))
	must(os.Symlink("a.txt", filepath.Join(dir, "atalho")))
	must(volume.ChownTree(dir, "nobody"))
}

// check verifies the sample tree (content, mode and owner) in the volume of s.
func (ts *twoServers) check(t *testing.T, s *rooted) { ts.checkOwner(t, s, 65534) }

func (ts *twoServers) checkOwner(t *testing.T, s *rooted, owner uint32) {
	t.Helper()
	dir := ts.volDir(s)
	want := map[string]struct {
		body string
		mode os.FileMode
	}{
		"a.txt":           {"conteudo A", 0o640},
		"sub/fundo/c.txt": {"fundo", 0o644},
	}
	for rel, w := range want {
		p := filepath.Join(dir, rel)
		b, err := os.ReadFile(p)
		if err != nil || string(b) != w.body {
			t.Fatalf("%s em %s: %q %v", rel, s.name, b, err)
		}
		fi, _ := os.Lstat(p)
		if fi.Mode().Perm() != w.mode {
			t.Errorf("%s em %s: modo %v, queria %v", rel, s.name, fi.Mode().Perm(), w.mode)
		}
		if uid := fi.Sys().(*syscall.Stat_t).Uid; uid != owner {
			t.Errorf("%s em %s: dono %d, queria %d", rel, s.name, uid, owner)
		}
	}
	if b, err := os.ReadFile(filepath.Join(dir, "sub/b.bin")); err != nil || len(b) != 300_000 || b[1234] != 7 {
		t.Errorf("sub/b.bin em %s: %d bytes %v", s.name, len(b), err)
	}
	if l, err := os.Readlink(filepath.Join(dir, "atalho")); err != nil || l != "a.txt" {
		t.Errorf("atalho em %s: %q %v", s.name, l, err)
	}
}

func (ts *twoServers) waitVolumeIdle(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for ts.d.VolumeBusy("api") != "" {
		if time.Now().After(deadline) {
			t.Fatal("a operação de volume não terminou")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func (ts *twoServers) move(t *testing.T, to string) error {
	t.Helper()
	done := make(chan error, 1)
	if err := ts.d.Move("api", to, func(err error) { done <- err }); err != nil {
		return err
	}
	select {
	case err := <-done:
		return err
	case <-time.After(60 * time.Second):
		t.Fatalf("a mudança não terminou:\n%s", TailFile(ts.d.Paths.LogFile("api"), 4000))
		return nil
	}
}

// A systemd app on another server gets its folders, files and mount points there (owner and modes
// as on this server), the unit mounts them, and nothing is created on the panel's own disk.
func TestRemoteAppWithStorageRunsOnTheAppServer(t *testing.T) {
	ts := newTwoServers(t)
	if err := os.MkdirAll(ts.s2.path("/srv/compartilhado"), 0o755); err != nil {
		t.Fatal(err)
	}
	ts.publish(t, "srv2")
	if _, err := ts.st.AddMount(store.Mount{App: "api", Name: "ext", Kind: store.MountBind, Source: "/srv/compartilhado", Target: "/mnt/ext"}); err != nil {
		t.Fatal(err)
	}
	if !ts.d.Start("api", "com a pasta do servidor") {
		t.Fatal("Start")
	}
	waitDeployed(t, ts.d, "api")

	vol := ts.volDir(ts.s2)
	fi, err := os.Stat(vol)
	if err != nil || !fi.IsDir() || fi.Mode().Perm() != 0o750 || fi.Sys().(*syscall.Stat_t).Uid != 65534 {
		t.Fatalf("pasta guardada no servidor: %v %v", fi, err)
	}
	if pi, _ := os.Stat(filepath.Dir(vol)); pi.Mode().Perm() != 0o711 {
		t.Errorf("a pasta do app deve ser só atravessável: %v", pi.Mode().Perm())
	}
	fp := ts.s2.path(ts.d.Paths.FileMount("api", mustMount(t, ts, "conf").ID))
	if b, err := os.ReadFile(fp); err != nil || string(b) != "chave=valor\n" {
		t.Fatalf("arquivo montado: %q %v", b, err)
	}
	if fi, _ := os.Stat(fp); fi.Mode().Perm() != 0o600 || fi.Sys().(*syscall.Stat_t).Uid != 65534 {
		t.Errorf("arquivo montado: modo %v dono %d", fi.Mode().Perm(), fi.Sys().(*syscall.Stat_t).Uid)
	}
	if fi, err := os.Stat(ts.s2.path(filepath.Join(ts.d.ProjectDir(mustApp(t, ts.st, "api")), "data"))); err != nil || !fi.IsDir() {
		t.Errorf("o ponto de montagem relativo devia existir na cópia do código: %v", err)
	}
	if fi, err := os.Stat(ts.s2.path("/mnt/ext")); err != nil || !fi.IsDir() {
		t.Errorf("o ponto de montagem absoluto devia existir no servidor: %v", err)
	}
	unit, err := os.ReadFile(ts.s2.path(ts.d.unitFile("api", 0)))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"BindPaths=" + ts.d.Paths.VolumeDir("api", "dados") + ":", "BindPaths=/srv/compartilhado:/mnt/ext", "BindReadOnlyPaths=" + ts.d.Paths.FileMount("api", mustMount(t, ts, "conf").ID) + ":"} {
		if !strings.Contains(string(unit), want) {
			t.Errorf("a unit devia ter %q:\n%s", want, unit)
		}
	}
	env, _ := os.ReadFile(ts.s2.path(ts.d.Paths.EnvFile("api")))
	if !strings.Contains(string(env), `VOLUME_DADOS="`+ts.d.Paths.VolumeDir("api", "dados")) {
		t.Errorf("env sem VOLUME_DADOS:\n%s", env)
	}
	// Nothing leaked to this server's disk.
	for _, p := range []string{ts.d.Paths.VolumesDir("api"), ts.d.Paths.FilesDir("api"), "/mnt/ext"} {
		if _, err := os.Stat(p); err == nil && p != "/mnt/ext" {
			t.Errorf("%s apareceu no disco do painel", p)
		}
	}
}

func mustMount(t *testing.T, ts *twoServers, name string) store.Mount {
	t.Helper()
	for _, m := range ts.st.ListMounts("api") {
		if m.Name == name {
			return m
		}
	}
	t.Fatalf("montagem %s não existe", name)
	return store.Mount{}
}

// A host folder that does not exist on the server is a clear error, not a silent empty mount.
func TestRemoteBindFolderMustExistThere(t *testing.T) {
	ts := newTwoServers(t)
	ts.publish(t, "srv2")
	if _, err := ts.st.AddMount(store.Mount{App: "api", Name: "ext", Kind: store.MountBind, Source: "/srv/nao-existe", Target: "/mnt/ext"}); err != nil {
		t.Fatal(err)
	}
	if !ts.d.Start("api", "x") {
		t.Fatal("Start")
	}
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		if a := mustApp(t, ts.st, "api"); a.Status == store.StatusFailed {
			if log := TailFile(ts.d.Paths.LogFile("api"), 3000); !strings.Contains(log, "não existe") {
				t.Fatalf("log:\n%s", log)
			}
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("o deploy devia falhar")
}

// Backups are archived on the server and stored on the panel; scheduling, retention and restore
// work like for a local app, and the restore gives the files back to the apps' account there.
func TestRemoteVolumeBackupAndRestore(t *testing.T) {
	ts := newTwoServers(t)
	ts.publish(t, "srv2")
	ts.fill(t, ts.s2)

	if err := ts.d.BackupVolumes("api", "manual"); err != nil {
		t.Fatal(err)
	}
	ts.waitVolumeIdle(t)
	bs := ts.d.VolumeBackups("api")
	if len(bs) != 1 || bs[0].Volume != "dados" || bs[0].Size == 0 {
		t.Fatalf("backups no painel: %+v\n%s", bs, TailFile(ts.d.Paths.VolumeLogFile("api"), 2000))
	}
	// The archive on the panel is a real tar.gz of the server's folder.
	check := t.TempDir()
	f, err := os.Open(filepath.Join(ts.d.Paths.VolumeBackupDir("api"), bs[0].File))
	if err != nil {
		t.Fatal(err)
	}
	if err := volume.Extract(f, check); err != nil {
		t.Fatalf("o arquivo do backup: %v", err)
	}
	f.Close()
	if b, _ := os.ReadFile(filepath.Join(check, "sub/fundo/c.txt")); string(b) != "fundo" {
		t.Errorf("conteúdo do backup: %q", b)
	}
	if _, err := os.Stat(ts.d.Paths.VolumesDir("api")); err == nil {
		t.Error("o painel não pode guardar a pasta do servidor remoto")
	}

	// Damage the folder, then restore.
	dir := ts.volDir(ts.s2)
	_ = os.Remove(filepath.Join(dir, "a.txt"))
	_ = os.WriteFile(filepath.Join(dir, "lixo"), []byte("x"), 0o600)
	if err := ts.d.RestoreVolume("api", bs[0].File); err != nil {
		t.Fatal(err)
	}
	ts.waitVolumeIdle(t)
	ts.check(t, ts.s2)
	if _, err := os.Stat(filepath.Join(dir, "lixo")); err == nil {
		t.Error("a restauração devia trocar a pasta inteira")
	}
	if _, err := os.Stat(dir + node.RestoreSuffix); err == nil {
		t.Error("a pasta temporária devia ter sumido")
	}
	calls := ts.s2.text()
	if i, j := strings.Index(calls, "ctl stop"), strings.LastIndex(calls, "ctl start"); i < 0 || j < i {
		t.Errorf("a app devia parar e voltar em volta da troca:\n%s", calls)
	}

	// The scheduler takes the next one when a daily backup is due.
	if err := ts.st.SetVolumeBackup("api", "daily"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(1100 * time.Millisecond) // backup names have a one-second resolution
	ts.d.scheduledVolumeBackups(time.Now().Add(48 * time.Hour))
	ts.waitVolumeIdle(t)
	if n := len(ts.d.VolumeBackups("api")); n != 2 {
		t.Errorf("o agendamento devia ter feito o segundo backup: %d", n)
	}
	// S3 destination: the file that went to the uploader is the one stored on the panel.
	var sent []string
	ts.d.Upload = func(_ context.Context, target, path, key string) error {
		sent = append(sent, filepath.Base(path))
		return nil
	}
	if _, err := ts.st.AddBackupTarget(store.BackupTarget{Name: "nuvem", Endpoint: "https://s3.example.com", Region: "us-east-1", Bucket: "bucket-x", AccessKey: "a", SecretKey: "b", PathStyle: true}); err != nil {
		t.Fatal(err)
	}
	if err := ts.st.SetAppBackupTarget("api", "nuvem"); err != nil {
		t.Fatal(err)
	}
	if err := ts.d.BackupVolumes("api", "manual"); err != nil {
		t.Fatal(err)
	}
	ts.waitVolumeIdle(t)
	if len(sent) != 1 || !strings.HasSuffix(sent[0], ".tar.gz") {
		t.Errorf("envio ao S3: %v", sent)
	}
}

// A backup that does not unpack leaves the running folder alone.
func TestRemoteRestoreOfBrokenBackupKeepsTheFolder(t *testing.T) {
	ts := newTwoServers(t)
	ts.publish(t, "srv2")
	ts.fill(t, ts.s2)
	bd := ts.d.Paths.VolumeBackupDir("api")
	if err := os.MkdirAll(bd, 0o750); err != nil {
		t.Fatal(err)
	}
	name := volume.FileName("dados", time.Now())
	if err := os.WriteFile(filepath.Join(bd, name), []byte("isto não é um tar.gz"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ts.d.RestoreVolume("api", name); err != nil {
		t.Fatal(err)
	}
	ts.waitVolumeIdle(t)
	ts.check(t, ts.s2)
	if _, err := os.Stat(ts.volDir(ts.s2) + node.RestoreSuffix); err == nil {
		t.Error("a pasta temporária devia ter sido apagada")
	}
	if strings.Contains(ts.s2.text(), "ctl stop") {
		t.Error("a app não devia nem parar por um backup inválido")
	}
}

// The panel only connects the two servers: the volume goes from one to the other and back, with
// content, modes and owners intact; the old server keeps its copy until the new one answers.
func TestMoveWithVolumeAcrossServers(t *testing.T) {
	ts := newTwoServers(t)
	ts.publish(t, "srv2")
	ts.fill(t, ts.s2)

	if err := ts.move(t, "srv3"); err != nil {
		t.Fatalf("srv2 -> srv3: %v\n%s", err, TailFile(ts.d.Paths.LogFile("api"), 4000))
	}
	ts.check(t, ts.s3)
	if _, err := os.Stat(ts.volDir(ts.s2)); err == nil {
		t.Error("o servidor antigo devia ter perdido a pasta depois do sucesso")
	}
	if _, err := os.Stat(ts.s2.path(ts.d.Paths.FilesDir("api"))); err == nil {
		t.Error("o servidor antigo devia ter perdido os arquivos montados")
	}
	if a := mustApp(t, ts.st, "api"); a.Node != "srv3" || a.Status != store.StatusDeployed {
		t.Fatalf("depois da mudança: %+v", a)
	}
	// Order on the old server: stop, read the folder; it is erased only at the end.
	c2 := ts.s2.text()
	if i, j := strings.Index(c2, "ctl stop"), strings.Index(c2, "archive "); i < 0 || j < 0 || i > j {
		t.Errorf("a app antiga devia parar antes de a pasta ser lida:\n%s", c2)
	}
	if strings.Contains(ts.s3.text(), "archive") {
		t.Error("o destino não devia ser lido")
	}
	if _, err := os.Stat(ts.s3.path(ts.d.Paths.FileMount("api", mustMount(t, ts, "conf").ID))); err != nil {
		t.Errorf("o arquivo montado devia existir no destino: %v", err)
	}
	if _, err := os.Stat(ts.d.Paths.VolumesDir("api")); err == nil {
		t.Error("o painel não pode guardar a pasta")
	}

	// Back to the panel's own server (a local deploy).
	ts.set.AppUser = "" // the local deploy runs as root here: the test folders are not readable by "nobody"
	if err := ts.move(t, node.LocalName); err != nil {
		t.Fatalf("srv3 -> local: %v\n%s", err, TailFile(ts.d.Paths.LogFile("api"), 4000))
	}
	ts.checkOwner(t, ts.here, 0)
	if _, err := os.Stat(ts.volDir(ts.s3)); err == nil {
		t.Error("srv3 devia ter perdido a pasta")
	}
	if a := mustApp(t, ts.st, "api"); a.Node != "" {
		t.Fatalf("devia estar neste servidor: %q", a.Node)
	}

	// And from the panel's server to another (the apps' account is needed again, and files get its owner).
	ts.set.AppUser = "nobody"
	if err := ts.move(t, "srv2"); err != nil {
		t.Fatalf("local -> srv2: %v\n%s", err, TailFile(ts.d.Paths.LogFile("api"), 4000))
	}
	ts.check(t, ts.s2)
	if _, err := os.Stat(ts.volDir(ts.here)); err == nil {
		t.Error("este servidor devia ter perdido a pasta")
	}
}

// A copy that breaks half way, a checksum that disagrees, a destination that cannot start the app:
// each ends with the app back on its old server, running, with every file still there.
func TestMoveWithVolumeFailureKeepsTheOrigin(t *testing.T) {
	cases := map[string]func(ts *twoServers){
		"o destino perde a conexão no meio": func(ts *twoServers) {
			ts.s3.extractHook = func(r io.Reader) io.Reader {
				return io.MultiReader(io.LimitReader(r, 20_000), errReader{errors.New("a conexão caiu")})
			}
		},
		"os checksums não batem": func(ts *twoServers) { ts.s3.sumOverride = strings.Repeat("0", 64) },
		"o destino não consegue iniciar a app": func(ts *twoServers) {
			ts.s3.failRestart = true
		},
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			ts := newTwoServers(t)
			ts.publish(t, "srv2")
			ts.fill(t, ts.s2)
			setup(ts)
			err := ts.move(t, "srv3")
			if err == nil {
				t.Fatal("a mudança devia falhar")
			}
			a := mustApp(t, ts.st, "api")
			if a.Node != "srv2" {
				t.Fatalf("a app devia continuar em srv2: %q (%v)", a.Node, err)
			}
			ts.check(t, ts.s2)
			if _, err := os.Stat(ts.s2.path(ts.d.Paths.FileMount("api", mustMount(t, ts, "conf").ID))); err != nil {
				t.Errorf("o arquivo montado da origem sumiu: %v", err)
			}
			if ts.s2.UnitsState(nil) != "active" {
				t.Errorf("a app devia estar rodando de novo na origem:\n%s", ts.s2.text())
			}
			if _, err := os.Stat(ts.s3.path(ts.d.Paths.VolumesDir("api"))); err == nil {
				t.Error("o destino não devia ficar com cópia parcial")
			}
			entries, _ := os.ReadDir(filepath.Dir(ts.volDir(ts.s3)))
			if len(entries) > 0 {
				t.Errorf("sobrou lixo no destino: %v", entries)
			}
		})
	}
}

type errReader struct{ err error }

func (e errReader) Read([]byte) (int, error) { return 0, e.err }

// An unreachable origin: nothing is stopped or copied, and the volume stays where it is.
func TestMoveWithVolumeOriginUnreachable(t *testing.T) {
	ts := newTwoServers(t)
	ts.publish(t, "srv2")
	ts.fill(t, ts.s2)
	real := ts.d.Servers
	ts.d.Servers = func(name string) node.Node {
		if name == "srv2" {
			return offline("srv2")
		}
		return real(name)
	}
	if err := ts.move(t, "srv3"); err == nil {
		t.Fatal("devia falhar")
	}
	ts.d.Servers = real
	ts.check(t, ts.s2)
	if _, err := os.Stat(ts.volDir(ts.s3)); err == nil {
		t.Error("nada devia ter chegado ao destino")
	}
}
