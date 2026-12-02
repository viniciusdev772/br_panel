package deploy

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/viniciusdev772/br_panel/internal/docker"
	"github.com/viniciusdev772/br_panel/internal/docker/dockertest"
	"github.com/viniciusdev772/br_panel/internal/githubapp"
	"github.com/viniciusdev772/br_panel/internal/settings"
	"github.com/viniciusdev772/br_panel/internal/store"
)

// The daemon reports a command it could not start in the output (exit 126/127), not as an error;
// a script whose own command is missing (sh: not found, 127) is an ordinary failure.
func TestExecNotFound(t *testing.T) {
	oci := "OCI runtime exec failed: exec failed: unable to start container process: exec: \"sh\": executable file not found in $PATH: unknown\r\n"
	for _, c := range []struct {
		code int
		out  string
		want bool
	}{{127, oci, true}, {126, oci, true}, {127, "sh: 1: foo: not found\n", false}, {1, oci, false}, {0, "", false}} {
		if got := execNotFound(c.code, c.out); got != c.want {
			t.Errorf("execNotFound(%d, %q) = %v", c.code, c.out, got)
		}
	}
}

// jobDeployer is a Deployer over a temp data dir with one systemd app whose code folder exists.
func jobDeployer(t *testing.T, user string) (*Deployer, store.App) {
	t.Helper()
	st := openTestStore(t)
	a := store.App{Name: "web", Repo: "https://github.com/o/r", Branch: "main", StartCmd: "x", Port: 3000, Env: "GREETING=ola"}
	if err := st.Create(a); err != nil {
		t.Fatal(err)
	}
	set := settings.Default()
	set.AppUser = user
	d := New(st, t.TempDir(), func() settings.Settings { return set }, func() *githubapp.Client { return nil })
	if err := os.MkdirAll(d.ProjectDir(a), 0o755); err != nil {
		t.Fatal(err)
	}
	a, _ = st.Get("web")
	return d, a
}

func addJob(t *testing.T, d *Deployer, j store.Job) store.Job {
	t.Helper()
	j.Enabled = true
	if j.App == "" {
		j.App = "web"
	}
	if j.Schedule == "" {
		j.Schedule = "* * * * *"
	}
	id, err := d.Store.AddJob(j)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := d.Store.GetJob(j.App, id)
	return got
}

func waitJobDone(t *testing.T, d *Deployer, j store.Job, runs int) []store.JobRun {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		rs := d.Store.ListJobRuns(j.ID, 100)
		if len(rs) >= runs && !d.JobRunning(j.ID) {
			return rs
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("a tarefa %s não terminou (%d runs)", j.Name, len(d.Store.ListJobRuns(j.ID, 100)))
	return nil
}

func tm(s string) time.Time {
	v, err := time.ParseInLocation("2006-01-02 15:04:05", s, time.Local)
	if err != nil {
		panic(err)
	}
	return v
}

func TestSchedulerFiresExactlyOncePerMatch(t *testing.T) {
	d, a := jobDeployer(t, "")
	j := addJob(t, d, store.Job{Name: "conta", Command: "echo x >> " + filepath.Join(d.ProjectDir(a), "count")})

	// 30 s ticks around a minute boundary: only the tick that crosses 12:01:00 fires.
	ticks := []string{"12:00:10", "12:00:40", "12:01:10", "12:01:40", "12:02:10"}
	prev := tm("2026-03-10 12:00:10")
	fired := 0
	for _, s := range ticks[1:] {
		now := tm("2026-03-10 " + s)
		d.fireDueJobs(prev, now)
		prev = now
		if len(d.Store.ListJobRuns(j.ID, 100)) > fired {
			fired = len(d.Store.ListJobRuns(j.ID, 100))
		}
		waitJobDone(t, d, j, fired)
	}
	rs := d.Store.ListJobRuns(j.ID, 100)
	if len(rs) != 2 { // 12:01 and 12:02
		t.Fatalf("runs = %d, quero 2", len(rs))
	}
	raw, _ := os.ReadFile(filepath.Join(d.ProjectDir(a), "count"))
	if n := strings.Count(string(raw), "x"); n != 2 {
		t.Errorf("o comando rodou %d vezes", n)
	}

	// A disabled job and an unparsable schedule never fire.
	if err := d.Store.SetJobEnabled("web", j.ID, false); err != nil {
		t.Fatal(err)
	}
	d.fireDueJobs(tm("2026-03-10 12:02:10"), tm("2026-03-10 12:05:10"))
	time.Sleep(100 * time.Millisecond)
	if n := len(d.Store.ListJobRuns(j.ID, 100)); n != 2 {
		t.Errorf("job desligado rodou: %d", n)
	}
}

func TestSchedulerSkipsAJobStillRunning(t *testing.T) {
	d, a := jobDeployer(t, "")
	j := addJob(t, d, store.Job{Name: "lenta", Command: "sleep 1"})
	if err := d.StartJob(a, j); err != nil {
		t.Fatal(err)
	}
	if err := d.StartJob(a, j); err != ErrJobRunning {
		t.Fatalf("segunda partida = %v, quero ErrJobRunning", err)
	}
	d.fireDueJobs(tm("2026-03-10 12:00:10"), tm("2026-03-10 12:01:10"))
	rs := waitJobDone(t, d, j, 1)
	time.Sleep(50 * time.Millisecond)
	if rs = d.Store.ListJobRuns(j.ID, 100); len(rs) != 1 {
		t.Errorf("runs = %d: a sobreposição deveria ter sido ignorada", len(rs))
	}
	// Once finished, the next match runs again.
	d.fireDueJobs(tm("2026-03-10 12:01:10"), tm("2026-03-10 12:02:10"))
	waitJobDone(t, d, j, 2)
}

func TestJobRecordsExitOutputAndFailureEvent(t *testing.T) {
	d, a := jobDeployer(t, "")
	j := addJob(t, d, store.Job{Name: "falha", Command: "echo saida; echo erro >&2; echo $GREETING $PORT $BRPANEL_JOB; exit 3"})
	if err := d.StartJob(a, j); err != nil {
		t.Fatal(err)
	}
	rs := waitJobDone(t, d, j, 1)
	r := rs[0]
	if r.Exit != 3 || r.Running() {
		t.Fatalf("exit=%d ended=%v", r.Exit, r.Ended)
	}
	for _, want := range []string{"saida", "erro", "ola 3000 falha"} {
		if !strings.Contains(r.Output, want) {
			t.Errorf("saída sem %q: %q", want, r.Output)
		}
	}
	got, _ := d.Store.GetJob("web", j.ID)
	if got.LastOK || got.LastRun.IsZero() {
		t.Errorf("job: %+v", got)
	}
	found := false
	for _, e := range d.Store.Events(20) {
		if e.Topic == store.TopicJobFail && e.Resource == "web" && strings.Contains(e.Message, "falha") {
			found = true
		}
	}
	if !found {
		t.Error("faltou o evento job_fail")
	}

	// Only the last 16 KiB are kept.
	big := addJob(t, d, store.Job{Name: "grande", Command: "yes abcdefghij | head -c 100000; echo FIM"})
	if err := d.StartJob(a, big); err != nil {
		t.Fatal(err)
	}
	r = waitJobDone(t, d, big, 1)[0]
	if r.Exit != 0 || len(r.Output) > store.JobOutputMax+16 || !strings.HasSuffix(strings.TrimSpace(r.Output), "FIM") {
		t.Errorf("saída grande: exit=%d len=%d", r.Exit, len(r.Output))
	}
}

func TestJobTimeoutKillsTheProcess(t *testing.T) {
	d, a := jobDeployer(t, "")
	pidFile := filepath.Join(d.ProjectDir(a), "pid")
	j := addJob(t, d, store.Job{Name: "trava", Timeout: 1, Command: "sleep 60 & echo $! > " + pidFile + "; wait"})
	start := time.Now()
	if err := d.StartJob(a, j); err != nil {
		t.Fatal(err)
	}
	r := waitJobDone(t, d, j, 1)[0]
	if r.Exit != 124 || !strings.Contains(r.Output, "tempo esgotado") {
		t.Fatalf("exit=%d output=%q", r.Exit, r.Output)
	}
	if time.Since(start) > 10*time.Second {
		t.Errorf("demorou %v para encerrar", time.Since(start))
	}
	raw, _ := os.ReadFile(pidFile)
	pid := 0
	for _, c := range strings.TrimSpace(string(raw)) {
		pid = pid*10 + int(c-'0')
	}
	if pid == 0 {
		t.Fatal("sem pid")
	}
	deadline := time.Now().Add(3 * time.Second)
	for syscall.Kill(pid, 0) == nil && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	if syscall.Kill(pid, 0) == nil {
		_ = syscall.Kill(pid, syscall.SIGKILL)
		t.Errorf("o processo %d continua vivo", pid)
	}
}

// The command goes through runuser -u <app user> -m: a shim stands in for it.
func TestJobRunsAsTheAppUserThroughRunuser(t *testing.T) {
	shim := t.TempDir()
	log := filepath.Join(shim, "args")
	script := "#!/bin/sh\necho \"$@\" > " + log + "\nwhile [ \"$1\" != \"--\" ]; do shift; done\nshift\nexec \"$@\"\n"
	if err := os.WriteFile(filepath.Join(shim, "runuser"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", shim+":"+os.Getenv("PATH"))
	d, a := jobDeployer(t, "brapps")
	j := addJob(t, d, store.Job{Name: "usuario", Command: "echo roda em $(pwd)"})
	if err := d.StartJob(a, j); err != nil {
		t.Fatal(err)
	}
	r := waitJobDone(t, d, j, 1)[0]
	args, _ := os.ReadFile(log)
	if !strings.HasPrefix(string(args), "-u brapps -m -- sh -c") {
		t.Errorf("runuser recebeu %q", args)
	}
	if r.Exit != 0 || !strings.Contains(r.Output, d.ProjectDir(a)) {
		t.Errorf("exit=%d output=%q (esperava rodar em %s)", r.Exit, r.Output, d.ProjectDir(a))
	}
}

func TestJobWithoutCodeFolderIsRecordedAsNotRun(t *testing.T) {
	d, a := jobDeployer(t, "")
	if err := os.RemoveAll(d.ProjectDir(a)); err != nil {
		t.Fatal(err)
	}
	j := addJob(t, d, store.Job{Name: "sem-codigo", Command: "true"})
	_ = d.StartJob(a, j)
	r := waitJobDone(t, d, j, 1)[0]
	if r.Exit != -1 || !strings.Contains(r.Output, "deploy") {
		t.Errorf("exit=%d output=%q", r.Exit, r.Output)
	}
}

// ---- docker apps ----

func dockerJobApp(t *testing.T, d *Deployer, name string) store.App {
	t.Helper()
	a := store.App{Name: name, Repo: "template:x", Branch: "main", Runtime: store.RuntimeDocker, Port: 3100, Docker: store.DockerSpec{Source: "image", Image: "alpine:3.20"}}
	if err := d.Store.Create(a); err != nil {
		t.Fatal(err)
	}
	a, _ = d.Store.Get(name)
	return a
}

// activeRelease gives the app a live release (the docker backend looks containers up by it) and
// returns its sequence number.
func activeRelease(t *testing.T, d *Deployer, app string) int {
	t.Helper()
	rel, err := d.Store.BeginRelease(app, "deploy", "", "", store.ReleaseSnapshot{})
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Store.FinishRelease(rel.ID, store.ReleaseRetired, "brpanel/"+app+":r1", "sha256:x", ""); err != nil {
		t.Fatal(err)
	}
	if err := d.Store.ActivateRelease(app, rel.ID, 0, 1, 1); err != nil {
		t.Fatal(err)
	}
	return rel.Seq
}

func TestJobExecInDockerContainerFake(t *testing.T) {
	srv := dockertest.New(t)
	srv.AddImage(dockertest.Alpine, dockertest.ImageSpec{Cmd: []string{"sleep", "300"}})
	dk := srv.Client()
	d, _ := jobDeployer(t, "")
	d.Docker = func() *docker.Client { return dk }
	a := dockerJobApp(t, d, "box")
	rel := strconv.Itoa(activeRelease(t, d, "box"))
	ctx := context.Background()
	mk := func(name, instance string) {
		c, err := dk.CreateContainer(ctx, docker.ContainerSpec{Name: name, Image: dockertest.Alpine,
			Labels: map[string]string{"brpanel.app": "box", "brpanel.kind": "app", "brpanel.release": rel, "brpanel.instance": instance}})
		if err != nil {
			t.Fatal(err)
		}
		if err := dk.StartContainer(ctx, c.ID); err != nil {
			t.Fatal(err)
		}
	}
	var seen []string
	srv.ExecHook = func(container string, cmd []string, stdin string) (string, string, int, bool) {
		seen = append(seen, container)
		return "", "", 0, false
	}

	j := addJob(t, d, store.Job{App: "box", Name: "oi", Command: "echo oi"})
	// No container yet: recorded as not run, with a hint.
	if err := d.StartJob(a, j); err != nil {
		t.Fatal(err)
	}
	if r := waitJobDone(t, d, j, 1)[0]; r.Exit != -1 || !strings.Contains(r.Output, "contêiner") {
		t.Fatalf("sem contêiner: exit=%d %q", r.Exit, r.Output)
	}

	mk("brp-box-r1-1", "1")
	mk("brp-box-r1-0", "0")
	if err := d.StartJob(a, j); err != nil {
		t.Fatal(err)
	}
	r := waitJobDone(t, d, j, 2)[0]
	if r.Exit != 0 || !strings.Contains(r.Output, "oi") {
		t.Fatalf("exit=%d output=%q", r.Exit, r.Output)
	}
	if len(seen) != 1 || seen[0] != "brp-box-r1-0" {
		t.Errorf("rodou em %v, quero a instância 0", seen)
	}

	// Timeout: the exec is killed through the context.
	slow := addJob(t, d, store.Job{App: "box", Name: "lenta", Timeout: 1, Command: "sleep 120"})
	if err := d.StartJob(a, slow); err != nil {
		t.Fatal(err)
	}
	if r := waitJobDone(t, d, slow, 1)[0]; r.Exit != 124 {
		t.Errorf("timeout: exit=%d %q", r.Exit, r.Output)
	}

	// A service on a non-compose app is refused.
	svc := addJob(t, d, store.Job{App: "box", Name: "svc", Service: "db", Command: "true"})
	_ = d.StartJob(a, svc)
	if r := waitJobDone(t, d, svc, 1)[0]; r.Exit != -1 || !strings.Contains(r.Output, "compose") {
		t.Errorf("service: exit=%d %q", r.Exit, r.Output)
	}
}

func TestJobComposeServicePicksTheLabelledContainer(t *testing.T) {
	srv := dockertest.New(t)
	srv.AddImage(dockertest.Alpine, dockertest.ImageSpec{Cmd: []string{"sleep", "300"}})
	dk := srv.Client()
	d, _ := jobDeployer(t, "")
	d.Docker = func() *docker.Client { return dk }
	a := store.App{Name: "stack", Repo: "template:x", Branch: "main", Runtime: store.RuntimeDocker, Port: 3200,
		Docker: store.DockerSpec{Source: "compose", ComposeService: "web"}}
	if err := d.Store.Create(a); err != nil {
		t.Fatal(err)
	}
	a, _ = d.Store.Get("stack")
	ctx := context.Background()
	for _, svc := range []string{"db", "web"} {
		c, err := dk.CreateContainer(ctx, docker.ContainerSpec{Name: "brp-stack-" + svc, Image: dockertest.Alpine,
			Labels: map[string]string{"brpanel.app": "stack", "brpanel.kind": "app", "com.docker.compose.project": "brp-stack", "com.docker.compose.service": svc}})
		if err != nil {
			t.Fatal(err)
		}
		_ = dk.StartContainer(ctx, c.ID)
	}
	for _, tc := range []struct{ service, want string }{{"", "brp-stack-web"}, {"db", "brp-stack-db"}} {
		id, err := d.jobContainer(ctx, dk, a, tc.service)
		if err != nil {
			t.Fatal(err)
		}
		ci, err := dk.InspectContainer(ctx, id)
		if err != nil || strings.TrimPrefix(ci.Name, "/") != tc.want {
			t.Errorf("service %q -> %v (%v), quero %s", tc.service, ci.Name, err, tc.want)
		}
	}
}

// Real daemon: the job runs inside the container and a timeout leaves no process behind.
func TestRealJobInContainer(t *testing.T) {
	dk := dockertest.RequireDaemon(t)
	dockertest.RealImage(t, dk, dockertest.Alpine)
	dockertest.Cleanup(t, dk)
	d, _ := jobDeployer(t, "")
	d.Docker = func() *docker.Client { return dk }
	name := dockertest.Unique("jobreal")
	a := dockerJobApp(t, d, name)
	ctx := context.Background()
	labels := dockertest.Labels(t)
	labels["brpanel.app"], labels["brpanel.kind"], labels["brpanel.release"] = name, "app", strconv.Itoa(activeRelease(t, d, name))
	c, err := dk.CreateContainer(ctx, docker.ContainerSpec{Name: dockertest.Unique("brptest-job"), Image: dockertest.Alpine, Labels: labels, Cmd: []string{"sleep", "300"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := dk.StartContainer(ctx, c.ID); err != nil {
		t.Fatal(err)
	}

	j := addJob(t, d, store.Job{App: name, Name: "escreve", Command: "echo hi > /tmp/x"})
	if err := d.StartJob(a, j); err != nil {
		t.Fatal(err)
	}
	if r := waitJobDone(t, d, j, 1)[0]; r.Exit != 0 {
		t.Fatalf("exit=%d %q", r.Exit, r.Output)
	}
	var out strings.Builder
	if _, err := dk.Exec(ctx, c.ID, docker.ExecSpec{Cmd: []string{"cat", "/tmp/x"}}, &out, nil); err != nil || strings.TrimSpace(out.String()) != "hi" {
		t.Fatalf("/tmp/x = %q (%v)", out.String(), err)
	}

	slow := addJob(t, d, store.Job{App: name, Name: "lenta", Timeout: 2, Command: "sleep 123"})
	if err := d.StartJob(a, slow); err != nil {
		t.Fatal(err)
	}
	if r := waitJobDone(t, d, slow, 1)[0]; r.Exit != 124 {
		t.Fatalf("timeout: exit=%d %q", r.Exit, r.Output)
	}
	var ps strings.Builder
	deadline := time.Now().Add(5 * time.Second)
	for {
		ps.Reset()
		_, _ = dk.Exec(ctx, c.ID, docker.ExecSpec{Cmd: []string{"sh", "-c", "ps | grep '[s]leep 123' || true"}}, &ps, nil)
		if strings.TrimSpace(ps.String()) == "" || time.Now().After(deadline) {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	if strings.TrimSpace(ps.String()) != "" {
		t.Errorf("o sleep continua no contêiner: %q", ps.String())
	}
}
