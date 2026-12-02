package deploy

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/viniciusdev772/br_panel/internal/docker"
	"github.com/viniciusdev772/br_panel/internal/docker/dockertest"
	"github.com/viniciusdev772/br_panel/internal/store"
)

// composeRig is a dockerRig whose `docker` CLI is a script: it records every call (argv and
// environment), answers the version, prints a canned `compose config` and can fail an `up`.
type composeRig struct {
	*dockerRig
	calls string
}

const composeInline = "services:\n  web:\n    image: nginx:alpine\n    ports: ['80']\n  db:\n    image: nginx:alpine\n    volumes: ['data:/var/lib/x']\nvolumes:\n  data:\n"

const composeConfigJSON = `{
 "name": "brp-app",
 "services": {
  "web": {"image": "nginx:alpine", "environment": {"PW": "${PW}"},
    "ports": [{"mode":"ingress","target":80,"published":"8080","protocol":"tcp"}],
    "depends_on": {"db": {"condition":"service_started","required":true}}},
  "db": {"image": "nginx:alpine", "volumes": [{"type":"volume","source":"data","target":"/var/lib/x","volume":{}}]}
 },
 "networks": {"default": {"name": "brp-app_default", "ipam": {}}},
 "volumes": {"data": {"name": "brp-app_data"}}
}`

func newComposeRig(t *testing.T) *composeRig {
	t.Helper()
	r := newDockerRig(t)
	calls := t.TempDir()
	if err := os.WriteFile(filepath.Join(calls, "config.json"), []byte(composeConfigJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(t.TempDir(), "docker")
	script := `#!/bin/sh
d='` + calls + `'
n=$(ls "$d" | grep -c '^argv-')
printf '%s\n' "$@" > "$d/argv-$n"
env > "$d/env-$n"
case "$*" in
  *"version --short"*) echo "5.7.1" ;;
  *" config "*) cat "$d/config.json" ;;
  *" up "*)
    if [ -f "$d/failup" ] && echo "$*" | grep -q "$(cat "$d/failup")"; then echo "container db exited (1)" >&2; exit 1; fi ;;
esac
exit 0
`
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	r.d.Docker = func() *docker.Client {
		return r.srv.Client(docker.WithBinary(bin), docker.WithDataDir(r.d.DataDir))
	}
	r.d.dk.diskFree = func(string) (int64, int64) { return 100 << 30, 200 << 30 }
	return &composeRig{dockerRig: r, calls: calls}
}

// seed creates the containers `compose up` would have started (the fake daemon runs nothing).
func (r *composeRig) seed(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	dk := r.srv.Client()
	r.srv.AddImage("nginx:alpine", dockertest.ImageSpec{ExposedPorts: []string{"80/tcp"}})
	if _, err := dk.EnsureNetwork(ctx, docker.NetworkSpec{Name: "brp-app_default"}); err != nil {
		t.Fatal(err)
	}
	for _, svc := range []string{"web", "db"} {
		c, err := dk.CreateContainer(ctx, docker.ContainerSpec{Name: "brp-app-" + svc + "-1", Image: "nginx:alpine", Network: "brp-app_default",
			Labels: map[string]string{composeLabelProj: "brp-app", composeLabelSvc: svc, labelManaged: "1", labelKind: "app", labelApp: "app"}})
		if err != nil {
			t.Fatal(err)
		}
		if err := dk.StartContainer(ctx, c.ID); err != nil {
			t.Fatal(err)
		}
	}
}

// argvs returns every recorded call joined, in order.
func (r *composeRig) argvs() []string {
	var out []string
	for n := 0; ; n++ {
		a, err := os.ReadFile(filepath.Join(r.calls, "argv-"+strconv.Itoa(n)))
		if err != nil {
			return out
		}
		out = append(out, strings.ReplaceAll(strings.TrimSuffix(string(a), "\n"), "\n", " "))
	}
}

func (r *composeRig) env(n int) string {
	b, _ := os.ReadFile(filepath.Join(r.calls, "env-"+strconv.Itoa(n)))
	return string(b)
}

func (r *composeRig) find(sub string) (int, string) {
	for i, a := range r.argvs() {
		if strings.Contains(a, sub) {
			return i, a
		}
	}
	return -1, ""
}

func composeApp() store.App {
	return store.App{Name: "app", Port: 3100, Domain: "app.example.com", Env: "PW=pa$ss'word\nCOMPOSE_FILE=/etc/passwd\nOUTRA=1",
		Docker: store.DockerSpec{Source: "compose", ComposeInline: composeInline, ComposeService: "web", Strategy: store.DockerStrategyRecreate}}
}

func TestComposeDeployWritesSanitizedModelAndRunsUp(t *testing.T) {
	t.Setenv("COMPOSE_PROFILES", "evil")
	t.Setenv("COMPOSE_FILE", "/etc/hosts")
	r := newComposeRig(t)
	r.seed(t)
	r.create(t, composeApp())
	log, err := r.deploy(t, "app")
	if err != nil {
		t.Fatalf("deploy: %v\n%s", err, log)
	}
	rel, ok := r.st.ActiveRelease("app")
	if !ok || rel.Seq != 1 || rel.Status != store.ReleaseActive {
		t.Fatalf("release %+v", rel)
	}
	// The model on disk is the sanitized one.
	raw, err := os.ReadFile(r.d.composeModel("app", 1))
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	web := m["services"].(map[string]any)["web"].(map[string]any)
	port := web["ports"].([]any)[0].(map[string]any)
	if port["host_ip"] != "127.0.0.1" || port["published"] != "3100" {
		t.Fatalf("ingress port %v", port)
	}
	db := m["services"].(map[string]any)["db"].(map[string]any)
	if db["ports"] != nil || db["mem_limit"] == nil || db["init"] != true {
		t.Fatalf("db %v", db)
	}
	vol := db["volumes"].([]any)[0].(map[string]any)
	if vol["type"] != "bind" || vol["source"] != r.d.Paths.VolumeDir("app", "data") {
		t.Fatalf("volume not rewritten: %v", vol)
	}
	if fi, err := os.Stat(r.d.composeModel("app", 1)); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("model mode: %v %v", fi, err)
	}
	if ms := r.st.ListMounts("app"); len(ms) != 1 || ms[0].Name != "data" || ms[0].Kind != store.MountVolume || ms[0].Target != "/var/lib/x" {
		t.Fatalf("o volume deveria aparecer em Armazenamento: %+v", ms)
	}
	if fi, err := os.Stat(r.d.Paths.VolumeDir("app", "data")); err != nil || !fi.IsDir() {
		t.Fatalf("volume folder: %v", err)
	}
	// The env file is 0600, quoted, and keeps what compose must not read.
	envPath := r.d.composeEnvFile("app")
	if fi, err := os.Stat(envPath); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("env file: %v %v", fi, err)
	}
	envText, _ := os.ReadFile(envPath)
	if !strings.Contains(string(envText), `PW='pa$ss\'word'`) || strings.Contains(string(envText), "COMPOSE_FILE") || !strings.Contains(string(envText), "BRPANEL_PORT=80") {
		t.Fatalf("env file:\n%s", envText)
	}
	if !strings.Contains(log, "COMPOSE_FILE não é passada") && !strings.Contains(log, "COMPOSE_FILE") {
		t.Errorf("the log should say that COMPOSE_FILE was dropped:\n%s", log)
	}
	// Calls: version, config, pull, up. The secret is never in argv; the child env is a whitelist.
	_, cfg := r.find(" config ")
	if !strings.Contains(cfg, "-p brp-app") || !strings.Contains(cfg, "--env-file "+envPath) || !strings.Contains(cfg, "--no-env-resolution") {
		t.Errorf("config argv: %s", cfg)
	}
	i, up := r.find(" up ")
	if i < 0 || !strings.Contains(up, "--wait") || !strings.Contains(up, "--no-build") || !strings.Contains(up, "model-1.json") {
		t.Fatalf("up argv: %s", up)
	}
	for n, a := range r.argvs() {
		if strings.Contains(a, "pa$ss") || strings.Contains(a, "password") {
			t.Errorf("secret in argv %d: %s", n, a)
		}
		if strings.Contains(a, " config ") || strings.Contains(a, " up ") {
			e := r.env(n)
			if strings.Contains(e, "COMPOSE_") || strings.Contains(e, "pa$ss") {
				t.Errorf("child env not whitelisted:\n%s", e)
			}
		}
	}
	if j, _ := r.find(" pull "); j < 0 {
		t.Error("no pull")
	}
	if a, _ := r.st.Get("app"); a.PortOff != 0 || a.ActiveN != 1 || a.Docker.ContainerPort != 80 {
		t.Errorf("live state %+v", a)
	}
	// Status, logs and control see the project, not a release label.
	if st := r.d.State(mustApp(t, r.st, "app")); st != "active" {
		t.Errorf("state = %s", st)
	}
}

func mustApp(t *testing.T, st *store.Store, name string) store.App {
	t.Helper()
	a, ok := st.Get(name)
	if !ok {
		t.Fatal("app")
	}
	return a
}

func TestComposeFailedUpRestoresPreviousModel(t *testing.T) {
	r := newComposeRig(t)
	r.seed(t)
	r.create(t, composeApp())
	if log, err := r.deploy(t, "app"); err != nil {
		t.Fatalf("first deploy: %v\n%s", err, log)
	}
	if err := os.WriteFile(filepath.Join(r.calls, "failup"), []byte("model-2.json"), 0o600); err != nil {
		t.Fatal(err)
	}
	log, err := r.deploy(t, "app")
	if err == nil || !strings.Contains(err.Error(), "restaurada a versão v1") {
		t.Fatalf("want a failure that restored v1: %v\n%s", err, log)
	}
	rel, _ := r.st.ActiveRelease("app")
	if rel.Seq != 1 {
		t.Fatalf("active release %d, want 1", rel.Seq)
	}
	if r2, ok := r.st.GetRelease("app", 2); !ok || r2.Status != store.ReleaseFailed {
		t.Fatalf("release 2 = %+v", r2)
	}
	ups := 0
	for _, a := range r.argvs() {
		if strings.Contains(a, " up ") {
			ups++
		}
	}
	if ups != 3 { // v1, failed v2, restore v1
		t.Errorf("%d up calls, want 3", ups)
	}
	if !strings.Contains(log, "últimas linhas dos serviços") {
		t.Errorf("the failure log should show the services' output:\n%s", log)
	}
}

func TestComposeRollbackReusesTheTargetModel(t *testing.T) {
	r := newComposeRig(t)
	r.seed(t)
	r.create(t, composeApp())
	for i := 0; i < 2; i++ {
		if log, err := r.deploy(t, "app"); err != nil {
			t.Fatalf("deploy %d: %v\n%s", i, err, log)
		}
	}
	a := mustApp(t, r.st, "app")
	target, err := r.d.CheckRollback(context.Background(), a, 1)
	if err != nil || target.Seq != 1 {
		t.Fatalf("check: %v", err)
	}
	var log strings.Builder
	if err := r.d.rollback(context.Background(), a, 1, &log); err != nil {
		t.Fatalf("rollback: %v\n%s", err, log.String())
	}
	if rel, _ := r.st.ActiveRelease("app"); rel.Seq != 3 {
		t.Fatalf("active %d", rel.Seq)
	}
	a1, _ := os.ReadFile(r.d.composeModel("app", 1))
	a3, _ := os.ReadFile(r.d.composeModel("app", 3))
	if string(a1) != string(a3) {
		t.Fatal("the rollback must run the target's model")
	}
	// A model that is gone cannot be rolled back to.
	if err := os.Remove(r.d.composeModel("app", 2)); err != nil {
		t.Fatal(err)
	}
	if _, err := r.d.CheckRollback(context.Background(), a, 2); err == nil {
		t.Fatal("rollback to a release without a model must be refused")
	}
}

func TestComposeRemoveTakesEverythingDown(t *testing.T) {
	r := newComposeRig(t)
	r.seed(t)
	r.create(t, composeApp())
	if log, err := r.deploy(t, "app"); err != nil {
		t.Fatalf("deploy: %v\n%s", err, log)
	}
	if err := r.d.Remove("app"); err != nil {
		t.Fatal(err)
	}
	if n := r.names(t); len(n) != 0 {
		t.Fatalf("containers left: %v", n)
	}
	if _, err := os.Stat(r.d.composeEnvFile("app")); err == nil {
		t.Error("compose env file left behind")
	}
	if i, a := r.find(" down "); i < 0 || !strings.Contains(a, "--volumes") {
		t.Errorf("down call: %q", a)
	}
}

func TestComposeRefusesAViolatingFile(t *testing.T) {
	r := newComposeRig(t)
	r.seed(t)
	bad := strings.Replace(composeConfigJSON, `"db": {"image"`, `"db": {"privileged": true, "image"`, 1)
	if err := os.WriteFile(filepath.Join(r.calls, "config.json"), []byte(bad), 0o600); err != nil {
		t.Fatal(err)
	}
	r.create(t, composeApp())
	log, err := r.deploy(t, "app")
	if err == nil || !strings.Contains(err.Error(), "privileged") {
		t.Fatalf("want the sanitizer error: %v\n%s", err, log)
	}
	if i, _ := r.find(" up "); i >= 0 {
		t.Error("nothing may run when the file is refused")
	}
	if _, ok := r.st.ActiveRelease("app"); ok {
		t.Error("no release may be active")
	}
}

func TestComposeScaleIsRefused(t *testing.T) {
	r := newComposeRig(t)
	r.create(t, composeApp())
	if err := r.d.Scale(context.Background(), mustApp(t, r.st, "app"), 2, &strings.Builder{}); err == nil {
		t.Fatal("compose apps do not scale")
	}
}

func TestComposeExecPicksTheService(t *testing.T) {
	r := newComposeRig(t)
	r.seed(t)
	a := r.create(t, composeApp())
	var out strings.Builder
	code, err := r.d.Exec(context.Background(), a, 0, "db", []string{"true"}, &out)
	if err != nil || code != 0 {
		t.Fatalf("exec in db: %d %v", code, err)
	}
	if _, err := r.d.Exec(context.Background(), a, 0, "nope", []string{"true"}, &out); err == nil || !strings.Contains(err.Error(), "serviços: ") {
		t.Fatalf("unknown service: %v", err)
	}
	// Without --service the ingress service is used.
	if _, err := r.d.Exec(context.Background(), a, 0, "", []string{"true"}, &out); err != nil {
		t.Fatalf("default service: %v", err)
	}
}

func TestScanComposeRefs(t *testing.T) {
	cases := []struct {
		name, text string
		bad        bool
	}{
		{"plain", "services:\n  web:\n    image: x\n", false},
		{"local include", "include:\n  - ./other.yaml\nservices: {}\n", false},
		{"remote oci", "include:\n  - oci://docker.io/x/y:1\n", true},
		{"remote git", "include:\n  - path: git@github.com:x/y.git\n", true},
		{"remote https", "include:\n  - https://example.com/compose.yaml\n", true},
		{"parent dir", "include:\n  - ../other.yaml\n", true},
		{"absolute", "include:\n  - /etc/compose.yaml\n", true},
		{"extends remote", "services:\n  web:\n    extends:\n      file: https://example.com/c.yaml\n      service: base\n", true},
		{"extends parent", "services:\n  web:\n    extends:\n      file: ../c.yaml\n      service: base\n", true},
		{"extends local", "services:\n  web:\n    extends:\n      file: ./c.yaml\n      service: base\n", false},
		{"inline map", "include: [{path: 'oci://x/y'}]\n", true},
		{"after block", "include:\n  - a.yaml\nservices:\n  web:\n    image: https://not-an-include\n", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			f := filepath.Join(dir, "compose.yaml")
			if err := os.WriteFile(f, []byte(tc.text), 0o600); err != nil {
				t.Fatal(err)
			}
			err := scanComposeRefs(f, dir, 0, map[string]bool{})
			if (err != nil) != tc.bad {
				t.Fatalf("err = %v, want bad=%v", err, tc.bad)
			}
		})
	}
	// A local include that itself includes something remote.
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "compose.yaml"), []byte("include:\n  - sub.yaml\n"), 0o600)
	_ = os.WriteFile(filepath.Join(dir, "sub.yaml"), []byte("include:\n  - oci://x/y\n"), 0o600)
	if err := scanComposeRefs(filepath.Join(dir, "compose.yaml"), dir, 0, map[string]bool{}); err == nil {
		t.Fatal("nested remote include accepted")
	}
	// A link in the checkout that leaves the project (another app's model, with its secrets).
	outside := t.TempDir()
	_ = os.WriteFile(filepath.Join(outside, "model-1.json"), []byte(`{"services":{"db":{"image":"x"}}}`), 0o600)
	dir = t.TempDir()
	if err := os.Symlink(filepath.Join(outside, "model-1.json"), filepath.Join(dir, "base.yml")); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(dir, "compose.yaml"), []byte("services:\n  app:\n    extends:\n      file: base.yml\n      service: db\n"), 0o600)
	if err := scanComposeRefs(filepath.Join(dir, "compose.yaml"), dir, 0, map[string]bool{}); err == nil {
		t.Fatal("extends through a symbolic link accepted")
	}
	// An include's env_file feeds interpolation without showing up in the model.
	dir = t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "compose.yaml"), []byte("include:\n  - path: sub.yaml\n    env_file: segredo.env\n"), 0o600)
	if err := scanComposeRefs(filepath.Join(dir, "compose.yaml"), dir, 0, map[string]bool{}); err == nil {
		t.Fatal("include env_file accepted")
	}
	// The same in flow style.
	dir = t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "compose.yaml"), []byte("include: [{path: sub.yaml, env_file: segredo.env}]\n"), 0o600)
	if err := scanComposeRefs(filepath.Join(dir, "compose.yaml"), dir, 0, map[string]bool{}); err == nil {
		t.Fatal("flow-style include env_file accepted")
	}
	// A link whose name is not *.yaml reaches compose all the same (a .json model, no extension).
	for _, name := range []string{"base.json", "base"} {
		dir = t.TempDir()
		if err := os.Symlink(filepath.Join(outside, "model-1.json"), filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
		_ = os.WriteFile(filepath.Join(dir, "compose.yaml"), []byte("services:\n  app:\n    extends:\n      file: "+name+"\n      service: db\n"), 0o600)
		if err := scanComposeRefs(filepath.Join(dir, "compose.yaml"), dir, 0, map[string]bool{}); err == nil {
			t.Fatalf("extends through the link %q accepted", name)
		}
	}
	// An included file is interpolated with the .env beside it: a link there reads another file.
	dir = t.TempDir()
	_ = os.MkdirAll(filepath.Join(dir, "sub"), 0o755)
	_ = os.WriteFile(filepath.Join(dir, "sub", "compose.yaml"), []byte("services:\n  w:\n    image: x\n"), 0o600)
	if err := os.Symlink(filepath.Join(outside, "model-1.json"), filepath.Join(dir, "sub", ".env")); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(dir, "compose.yaml"), []byte("include:\n  - sub/compose.yaml\n"), 0o600)
	if err := scanComposeRefs(filepath.Join(dir, "compose.yaml"), dir, 0, map[string]bool{}); err == nil {
		t.Fatal("include whose .env is a link accepted")
	}
	// A plain local extends with a service name and a JSON file still works.
	dir = t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "base.json"), []byte(`{"services":{"db":{"image":"x"}}}`), 0o600)
	_ = os.WriteFile(filepath.Join(dir, "compose.yaml"), []byte("services:\n  app:\n    extends:\n      file: base.json\n      service: db\n"), 0o600)
	if err := scanComposeRefs(filepath.Join(dir, "compose.yaml"), dir, 0, map[string]bool{}); err != nil {
		t.Fatalf("local extends refused: %v", err)
	}
}

func TestDotenvQuote(t *testing.T) {
	for _, v := range []string{`a\'b`, `ends\`} {
		if _, err := dotenvQuote(v); err == nil {
			t.Errorf("%q should be refused", v)
		}
	}
	if q, err := dotenvQuote(`pa$$w'd "x" \n`); err != nil || q != `'pa$$w\'d "x" \n'` {
		t.Fatalf("quote = %q %v", q, err)
	}
}

// With the real Compose: a password with `$` (and a quote) survives env file -> config -> model
// -> `config` of the model.
func TestComposeDollarRoundTrip(t *testing.T) {
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("no docker CLI")
	}
	dir := t.TempDir()
	pw := `pa$$w$HOME'rd`
	q, err := dotenvQuote(pw)
	if err != nil {
		t.Fatal(err)
	}
	env := filepath.Join(dir, "x.env")
	_ = os.WriteFile(env, []byte("PW="+q+"\n"), 0o600)
	file := filepath.Join(dir, "compose.yaml")
	_ = os.WriteFile(file, []byte("services:\n  a:\n    image: x\n    environment:\n      PW: ${PW}\n"), 0o600)
	run := func(args ...string) string {
		out, err := exec.Command("docker", append([]string{"compose", "--project-directory", dir, "--env-file", env}, args...)...).Output()
		if err != nil {
			t.Skipf("compose unavailable: %v", err)
		}
		return string(out)
	}
	first := run("-f", file, "config", "--format", "json", "--no-env-resolution")
	model := filepath.Join(dir, "model.json")
	_ = os.WriteFile(model, []byte(first), 0o600)
	second := run("-f", model, "config", "--format", "json", "--no-env-resolution")
	var a, b map[string]any
	_ = json.Unmarshal([]byte(first), &a)
	_ = json.Unmarshal([]byte(second), &b)
	got := func(m map[string]any) string {
		return m["services"].(map[string]any)["a"].(map[string]any)["environment"].(map[string]any)["PW"].(string)
	}
	if got(a) != got(b) {
		t.Fatalf("the model changes the value on the way: %q -> %q", got(a), got(b))
	}
	if strings.ReplaceAll(got(a), "$$", "$") != pw {
		t.Fatalf("value %q does not stand for %q", got(a), pw)
	}
}
