package deploy

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/viniciusdev772/br_panel/internal/docker/dockertest"
	"github.com/viniciusdev772/br_panel/internal/githubapp"
	"github.com/viniciusdev772/br_panel/internal/secretbox"
	"github.com/viniciusdev772/br_panel/internal/settings"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/viniciusdev772/br_panel/internal/store"
)

// rollbackRig deploys v1 (FOO=um) and v2 (FOO=dois) of an image app.
func rollbackRig(t *testing.T) (*dockerRig, store.App) {
	t.Helper()
	r := newDockerRig(t)
	a := r.create(t, store.App{Name: "web", Port: 3200, Domain: "web.example.com", Env: "FOO=um", Docker: store.DockerSpec{HealthTimeout: 1}})
	if log, err := r.deploy(t, "web"); err != nil {
		t.Fatalf("deploy 1: %v\n%s", err, log)
	}
	a, _ = r.st.Get("web")
	a.Env = "FOO=dois"
	if err := r.st.UpdateConfig(a); err != nil {
		t.Fatal(err)
	}
	if log, err := r.deploy(t, "web"); err != nil {
		t.Fatalf("deploy 2: %v\n%s", err, log)
	}
	a, _ = r.st.Get("web")
	return r, a
}

func (r *dockerRig) rollback(t *testing.T, name string, seq int) (string, error) {
	t.Helper()
	a, ok := r.st.BeginDeploy(name)
	if !ok {
		t.Fatal("BeginDeploy recusado")
	}
	var log bytes.Buffer
	err := r.d.deploy(context.Background(), a, &log, startOpts{reason: "rollback", rollbackTo: seq})
	r.st.FinishDeploy(name, err == nil)
	return log.String(), err
}

func lastCreateEnv(t *testing.T, r *dockerRig) string {
	t.Helper()
	calls := r.srv.CallsTo("POST /containers/create")
	var body map[string]any
	if err := json.Unmarshal(calls[len(calls)-1].Body, &body); err != nil {
		t.Fatal(err)
	}
	return strings.Join(anyList(body["Env"]), "\n")
}

func TestRollbackReusesImageAndSnapshotEnvWithoutPullOrBuild(t *testing.T) {
	r, _ := rollbackRig(t)
	pulls, creates := len(r.srv.CallsTo("POST /images/create")), len(r.srv.CallsTo("POST /containers/create"))
	log, err := r.rollback(t, "web", 1)
	if err != nil {
		t.Fatalf("rollback: %v\n%s", err, log)
	}
	if got := len(r.srv.CallsTo("POST /images/create")); got != pulls {
		t.Errorf("o rollback baixou imagem: %d -> %d", pulls, got)
	}
	if len(r.srv.CallsTo("POST /build")) != 0 {
		t.Error("o rollback construiu imagem")
	}
	if got := len(r.srv.CallsTo("POST /containers/create")); got != creates+1 {
		t.Errorf("criou %d contêineres", got-creates)
	}
	if env := lastCreateEnv(t, r); !strings.Contains(env, "FOO=um") || strings.Contains(env, "FOO=dois") {
		t.Errorf("o contêiner deve levar o env da versão 1: %q", env)
	}
	rel, ok := r.st.ActiveRelease("web")
	if !ok || rel.Seq != 3 || rel.Image != "brpanel/web:r1" || !strings.Contains(rel.Reason, "rollback para v1") {
		t.Fatalf("release ativa = %+v", rel)
	}
	if got := r.names(t); len(got) != 1 || got[0] != "brp-web-r3-0" {
		t.Errorf("contêineres = %v", got)
	}
	// The app row keeps today's configuration: the next normal deploy uses it.
	if a, _ := r.st.Get("web"); a.Env != "FOO=dois" {
		t.Errorf("o rollback não pode mexer na configuração do app: %q", a.Env)
	}
	if r1, _ := r.st.GetRelease("web", 2); r1.Status != store.ReleaseRetired {
		t.Errorf("v2 deve ficar como retired: %s", r1.Status)
	}
	// The shared tag survives retention.
	if !r.st.ImageReferenced("brpanel/web:r1") {
		t.Error("a imagem da v1 precisa continuar referenciada")
	}
}

func TestRollbackRefusals(t *testing.T) {
	r, a := rollbackRig(t)
	ctx := context.Background()
	for _, tc := range []struct {
		seq  int
		want string
	}{{2, "já está no ar"}, {9, "não existe"}} {
		if _, err := r.d.CheckRollback(ctx, a, tc.seq); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("v%d: err = %v, quero %q", tc.seq, err, tc.want)
		}
	}
	// A failed release cannot be activated.
	failed, _ := r.st.BeginRelease("web", "x", "", "", store.ReleaseSnapshot{})
	_ = r.st.FinishRelease(failed.ID, store.ReleaseFailed, "", "", "boom")
	if _, err := r.d.CheckRollback(ctx, a, failed.Seq); err == nil {
		t.Error("versão que falhou não pode voltar")
	}
	// Image gone from the host (an admin ran docker system prune -a).
	dk := r.srv.Client()
	if _, err := dk.RemoveImage(ctx, "brpanel/web:r1", true); err != nil {
		t.Fatal(err)
	}
	if _, err := r.d.CheckRollback(ctx, a, 1); err == nil || !strings.Contains(err.Error(), "não está mais no servidor") {
		t.Errorf("imagem sumida: %v", err)
	}
	log, err := r.rollback(t, "web", 1)
	if err == nil {
		t.Fatalf("rollback sem imagem deveria falhar\n%s", log)
	}
	if rel, _ := r.st.ActiveRelease("web"); rel.Seq != 2 {
		t.Errorf("a versão atual deve continuar: v%d", rel.Seq)
	}
	// Pruned.
	if _, err := r.st.DropRelease("web", 1); err != nil {
		t.Fatal(err)
	}
	if _, err := r.d.CheckRollback(ctx, a, 1); err == nil || !strings.Contains(err.Error(), "já foi removida") {
		t.Errorf("versão podada: %v", err)
	}
	// Systemd apps have no releases.
	if _, err := r.d.CheckRollback(ctx, store.App{Name: "x"}, 1); err == nil {
		t.Error("app systemd não tem rollback")
	}
}

func TestRollbackIsBlockedWhileDeploying(t *testing.T) {
	r, _ := rollbackRig(t)
	if _, ok := r.st.BeginDeploy("web"); !ok {
		t.Fatal("BeginDeploy")
	}
	if r.d.Rollback("web", 1) {
		t.Error("o rollback não pode começar durante um deploy")
	}
}

func TestRollbackFailedGateKeepsCurrentVersion(t *testing.T) {
	r, _ := rollbackRig(t)
	r.answerOnly(func(string) bool { return false })
	log, err := r.rollback(t, "web", 1)
	if err == nil || !strings.Contains(err.Error(), "continua no ar") {
		t.Fatalf("err = %v\n%s", err, log)
	}
	if rel, _ := r.st.ActiveRelease("web"); rel.Seq != 2 {
		t.Errorf("ativa = v%d, quero v2", rel.Seq)
	}
	if got := r.names(t); len(got) != 1 || got[0] != "brp-web-r2-0" {
		t.Errorf("contêineres = %v", got)
	}
	if f, _ := r.st.GetRelease("web", 3); f.Status != store.ReleaseFailed {
		t.Errorf("a tentativa deve constar como failed: %+v", f)
	}
	// The target is still usable afterwards.
	if v1, _ := r.st.GetRelease("web", 1); v1.Status != store.ReleaseRetired || v1.Image == "" {
		t.Errorf("v1 = %+v", v1)
	}
}

func TestDeleteReleaseRemovesImageUnlessShared(t *testing.T) {
	r, a := rollbackRig(t)
	ctx := context.Background()
	if err := r.d.DeleteRelease(ctx, a, 2); err == nil {
		t.Error("a versão no ar não pode ser removida")
	}
	if err := r.d.DeleteRelease(ctx, a, 1); err != nil {
		t.Fatal(err)
	}
	if v, _ := r.st.GetRelease("web", 1); v.Status != store.ReleasePruned || v.Image != "" {
		t.Errorf("v1 = %+v", v)
	}
	if _, err := r.srv.Client().InspectImage(ctx, "brpanel/web:r1"); err == nil {
		t.Error("a imagem da v1 devia ter sido removida")
	}
	if err := r.d.DeleteRelease(ctx, a, 1); err == nil {
		t.Error("remover duas vezes é erro")
	}
}

func TestExecRunsInTheRightInstance(t *testing.T) {
	r := newDockerRig(t)
	a := r.create(t, store.App{Name: "web", Port: 3210, Domain: "web.example.com", Replicas: 2, Docker: store.DockerSpec{HealthTimeout: 1}})
	if log, err := r.deploy(t, "web"); err != nil {
		t.Fatalf("deploy: %v\n%s", err, log)
	}
	a, _ = r.st.Get("web")
	var mu sync.Mutex
	var seen []string
	r.srv.ExecHook = func(container string, cmd []string, stdin string) (string, string, int, bool) {
		mu.Lock()
		seen = append(seen, container+" "+strings.Join(cmd, " "))
		mu.Unlock()
		return "", "", 0, false
	}
	ctx := context.Background()
	var out bytes.Buffer
	code, err := r.d.Exec(ctx, a, 1, "", []string{"sh", "-c", "echo oi; echo erro 1>&2"}, &out)
	if err != nil || code != 0 || !strings.Contains(out.String(), "oi") || !strings.Contains(out.String(), "erro") {
		t.Fatalf("code=%d err=%v out=%q", code, err, out.String())
	}
	if len(seen) != 1 || !strings.HasPrefix(seen[0], "brp-web-r1-1 sh -c") {
		t.Errorf("instância errada: %v", seen)
	}
	if code, err = r.d.Exec(ctx, a, 0, "", []string{"sh", "-c", "exit 3"}, nil); err != nil || code != 3 {
		t.Errorf("exit 3: code=%d err=%v", code, err)
	}
	// argv mode: the words run directly.
	out.Reset()
	if _, err = r.d.Exec(ctx, a, 0, "", []string{"echo", "direto"}, &out); err != nil || out.String() != "direto\n" {
		t.Errorf("argv: %q %v", out.String(), err)
	}
	if _, err = r.d.Exec(ctx, a, 5, "", []string{"true"}, nil); err == nil || !strings.Contains(err.Error(), "instância 5") {
		t.Errorf("instância inexistente: %v", err)
	}
	if _, err = r.d.Exec(ctx, store.App{Name: "x"}, 0, "", []string{"true"}, nil); err == nil || !strings.Contains(err.Error(), "só para apps Docker") {
		t.Errorf("app systemd: %v", err)
	}
	if _, err = r.d.Exec(ctx, a, 0, "api", []string{"true"}, nil); err == nil {
		t.Error("service só vale para compose")
	}
}

// A command that never ends is cut when the context does: the caller gets the context error, not
// a hang (the real daemon test of the PID kill lives in the docker package).
func TestExecStopsWithTheContext(t *testing.T) {
	r := newDockerRig(t)
	r.create(t, store.App{Name: "web", Port: 3220, Domain: "web.example.com", Docker: store.DockerSpec{HealthTimeout: 1}})
	if log, err := r.deploy(t, "web"); err != nil {
		t.Fatalf("deploy: %v\n%s", err, log)
	}
	a, _ := r.st.Get("web")
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := r.d.Exec(ctx, a, 0, "", []string{"sh", "-c", "sleep 77"}, nil)
	if err == nil || time.Since(start) > 10*time.Second {
		t.Fatalf("err=%v após %v", err, time.Since(start))
	}
}

// Real daemon: deploy twice, roll back without a build, and run commands in the container.
func TestRealRollbackAndExec(t *testing.T) {
	dk := dockertest.RequireDaemon(t)
	dockertest.RealImage(t, dk, dockertest.Nginx)
	data := t.TempDir()
	st := openTestStore(t)
	box, err := secretbox.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	st.UseKey(box)
	set := settings.Default()
	set.AppUser = ""
	set.NginxDir, set.AcmeRoot, set.UnitDir = filepath.Join(data, "nginx"), filepath.Join(data, "acme"), filepath.Join(data, "units")
	set.DockerDrainSeconds = "0"
	d := New(st, data, func() settings.Settings { return set }, func() *githubapp.Client { return nil })
	_ = os.MkdirAll(filepath.Join(data, "logs"), 0o755)
	d.dk.stable = 200 * time.Millisecond
	fakeBin(t, map[string]string{"nginx": "exit 0", "systemctl": "exit 0", "certbot": "exit 0"})

	name := dockertest.Unique("wp8")
	port := freePair(t)
	a := store.App{Name: name, Branch: "main", Replicas: 1, Port: port, Domain: name + ".example.com", Runtime: store.RuntimeDocker, Env: "FOO=um",
		Docker: store.DockerSpec{Source: "image", Image: dockertest.Nginx, ContainerPort: 80, Stride: 1, HealthTimeout: 60, HealthPath: "/"}}
	if err := st.Create(a); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Remove(name) })
	rig := &dockerRig{d: d, st: st}
	if log, err := rig.deploy(t, name); err != nil {
		t.Fatalf("deploy 1: %v\n%s", err, log)
	}
	cur, _ := st.Get(name)
	cur.Env = "FOO=dois"
	if err := st.UpdateConfig(cur); err != nil {
		t.Fatal(err)
	}
	if log, err := rig.deploy(t, name); err != nil {
		t.Fatalf("deploy 2: %v\n%s", err, log)
	}
	ctx := context.Background()
	cur, _ = st.Get(name)
	var out bytes.Buffer
	if code, err := d.Exec(ctx, cur, 0, "", []string{"sh", "-c", "printenv FOO"}, &out); err != nil || code != 0 || strings.TrimSpace(out.String()) != "dois" {
		t.Fatalf("exec v2: code=%d err=%v out=%q", code, err, out.String())
	}
	if log, err := rig.rollback(t, name, 1); err != nil {
		t.Fatalf("rollback: %v\n%s", err, log)
	}
	cur, _ = st.Get(name)
	if body := httpBody(t, cur.InstancePort(0)); !strings.Contains(body, "nginx") {
		t.Errorf("depois do rollback a porta %d não serve: %.200s", cur.InstancePort(0), body)
	}
	out.Reset()
	if code, err := d.Exec(ctx, cur, 0, "", []string{"sh", "-c", "printenv FOO; echo oi"}, &out); err != nil || code != 0 || out.String() != "um\noi\n" {
		t.Fatalf("exec depois do rollback: code=%d err=%v out=%q", code, err, out.String())
	}
	if code, err := d.Exec(ctx, cur, 0, "", []string{"sh", "-c", "exit 3"}, nil); err != nil || code != 3 {
		t.Errorf("exit 3: code=%d err=%v", code, err)
	}
	// sleep is killed through its PID when the deadline passes.
	cctx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancel()
	if _, err := d.Exec(cctx, cur, 0, "", []string{"sh", "-c", "sleep 77"}, nil); err == nil {
		t.Error("sleep 77 deveria ser cortado pelo prazo")
	}
}
