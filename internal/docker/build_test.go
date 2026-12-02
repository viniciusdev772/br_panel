package docker_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/viniciusdev772/br_panel/internal/docker"
	"github.com/viniciusdev772/br_panel/internal/docker/dockertest"
)

// recorder installs a fake `docker` CLI that records every invocation (argv, environment, the
// config.json it was given) under dir and answers the few commands the client asks about.
type recorder struct {
	dir, bin string
	buildx   bool
}

func newRecorder(t *testing.T, buildx bool) *recorder {
	t.Helper()
	dir := t.TempDir()
	bin := filepath.Join(t.TempDir(), "docker")
	script := `#!/bin/sh
d='` + dir + `'
n=$(ls "$d" | grep -c '^argv-')
printf '%s\n' "$@" > "$d/argv-$n"
env > "$d/env-$n"
cat "$DOCKER_CONFIG/config.json" > "$d/cfg-$n" 2>/dev/null
echo "$DOCKER_CONFIG" > "$d/cfgdir-$n"
pwd > "$d/cwd-$n"
case "$*" in
  *"compose version"*) echo 5.7.1 ;;
  *"buildx version"*) ` + map[bool]string{true: `echo "github.com/docker/buildx v0.39.0 abc"`, false: `echo "docker: unknown command: docker buildx" >&2; exit 1`}[buildx] + ` ;;
  *"config --format json"*) echo '{"name":"brp-x","services":{"web":{"image":"alpine","ports":[{"target":80,"published":"8080"}]}}}' ;;
esac
exit 0
`
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return &recorder{dir: dir, bin: bin, buildx: buildx}
}

// invocation returns the n-th recorded call.
type invocation struct {
	argv   []string
	env    map[string]string
	config string
	cfgDir string
	cwd    string
}

func (r *recorder) calls(t *testing.T) []invocation {
	t.Helper()
	var out []invocation
	for n := 0; ; n++ {
		a, err := os.ReadFile(filepath.Join(r.dir, "argv-"+itoa(n)))
		if err != nil {
			return out
		}
		inv := invocation{argv: strings.Split(strings.TrimSuffix(string(a), "\n"), "\n"), env: map[string]string{}}
		e, _ := os.ReadFile(filepath.Join(r.dir, "env-"+itoa(n)))
		for _, l := range strings.Split(string(e), "\n") {
			if k, v, ok := strings.Cut(l, "="); ok {
				inv.env[k] = v
			}
		}
		c, _ := os.ReadFile(filepath.Join(r.dir, "cfg-"+itoa(n)))
		inv.config = string(c)
		d, _ := os.ReadFile(filepath.Join(r.dir, "cfgdir-"+itoa(n)))
		inv.cfgDir = strings.TrimSpace(string(d))
		w, _ := os.ReadFile(filepath.Join(r.dir, "cwd-"+itoa(n)))
		inv.cwd = strings.TrimSpace(string(w))
		out = append(out, inv)
	}
}

func itoa(n int) string {
	s := ""
	for {
		s = string(rune('0'+n%10)) + s
		n /= 10
		if n == 0 {
			return s
		}
	}
}

// last returns the last recorded call that is not a version probe.
func (r *recorder) action(t *testing.T) invocation {
	t.Helper()
	cs := r.calls(t)
	for i := len(cs) - 1; i >= 0; i-- {
		if !strings.Contains(strings.Join(cs[i].argv, " "), "version") {
			return cs[i]
		}
	}
	t.Fatalf("no action recorded in %d calls", len(cs))
	return invocation{}
}

func (inv invocation) has(arg string) bool {
	for _, a := range inv.argv {
		if a == arg {
			return true
		}
	}
	return false
}

func (inv invocation) argsString() string { return strings.Join(inv.argv, " ") }

func newBuildClient(t *testing.T, rec *recorder) (*docker.Client, *dockertest.Server, string) {
	t.Helper()
	srv := dockertest.New(t)
	data := t.TempDir()
	return srv.Client(docker.WithBinary(rec.bin), docker.WithDataDir(data)), srv, data
}

// buildContext returns a temp build context holding a Dockerfile at rel.
func buildContext(t *testing.T, rel string) string {
	t.Helper()
	dir := t.TempDir()
	p := filepath.Join(dir, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("FROM scratch\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

// realPath resolves symlinks (Build passes the resolved Dockerfile path to the CLI).
func realPath(t *testing.T, p string) string {
	t.Helper()
	r, err := filepath.EvalSymlinks(p)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// allowedEnv is everything a CLI child may see; the shell adds PWD/SHLVL/_ by itself.
var allowedEnv = map[string]bool{
	"PATH": true, "HOME": true, "DOCKER_HOST": true, "DOCKER_CONFIG": true, "DOCKER_CLI_HINTS": true,
	"BUILDX_NO_DEFAULT_ATTESTATIONS": true, "PWD": true, "SHLVL": true, "_": true, "OLDPWD": true,
}

func TestBuildSecretsNeverInArgvAndEnvIsWhitelisted(t *testing.T) {
	rec := newRecorder(t, true)
	dk, srv, data := newBuildClient(t, rec)
	// The panel's own environment must not steer the child.
	t.Setenv("DOCKER_HOST", "tcp://evil.example.com:2375")
	t.Setenv("DOCKER_CONFIG", "/evil/config")
	t.Setenv("COMPOSE_FILE", "/evil/compose.yaml")
	t.Setenv("BUILDX_BUILDER", "evil")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "panel-aws-secret")
	t.Setenv("GITHUB_TOKEN", "panel-gh-token")

	ctx := buildContext(t, "docker/Dockerfile.prod")
	var log bytes.Buffer
	err := dk.Build(context.Background(), &log, docker.BuildSpec{
		Dir: ctx, Dockerfile: "docker/Dockerfile.prod", Tag: "brpanel/app:r3", Target: "runtime", Platform: "linux/amd64",
		Args:      [][2]string{{"NODE_ENV", "production"}},
		SecretEnv: [][2]string{{"NPM_TOKEN", "tok-123-very-secret"}},
		Labels:    map[string]string{"brpanel.commit": "abc123", "brpanel.app": "app"},
		Pull:      true,
		Auth:      &docker.Auth{Server: "ghcr.io", Username: "robot", Password: "registry-pass-xyz"},
	})
	if err != nil {
		t.Fatal(err)
	}
	inv := rec.action(t)
	args := inv.argsString()
	want := "buildx build --progress=plain --load --provenance=false --sbom=false --pull -t brpanel/app:r3 -f " +
		filepath.Join(realPath(t, ctx), "docker/Dockerfile.prod") + " --target runtime --platform linux/amd64 " +
		"--label brpanel.app=app --label brpanel.commit=abc123 --build-arg NODE_ENV=production " +
		"--secret id=NPM_TOKEN,env=NPM_TOKEN -- ."
	if args != want {
		t.Fatalf("argv:\n got %s\nwant %s", args, want)
	}
	if inv.cwd != ctx {
		t.Fatalf("cwd = %q, want the build context %q", inv.cwd, ctx)
	}
	for _, secret := range []string{"tok-123-very-secret", "registry-pass-xyz", "cmVnaXN0cnktcGFzcy14eXo"} {
		if strings.Contains(args, secret) || strings.Contains(log.String(), secret) {
			t.Fatalf("secret %q leaked into argv or log:\n%s\n%s", secret, args, log.String())
		}
	}
	// the value reaches the child through its environment only
	if inv.env["NPM_TOKEN"] != "tok-123-very-secret" {
		t.Fatalf("secret not delivered in env: %v", inv.env)
	}
	for k := range inv.env {
		if !allowedEnv[k] && k != "NPM_TOKEN" {
			t.Errorf("unexpected variable in the child's environment: %s", k)
		}
	}
	if inv.env["DOCKER_HOST"] != "unix://"+srv.Sock || inv.env["HOME"] != data {
		t.Fatalf("DOCKER_HOST/HOME = %q / %q", inv.env["DOCKER_HOST"], inv.env["HOME"])
	}
	if inv.env["DOCKER_CONFIG"] == "/evil/config" || !strings.HasPrefix(inv.env["DOCKER_CONFIG"], filepath.Join(data, "tmp", "dockercfg-")) {
		t.Fatalf("DOCKER_CONFIG = %q", inv.env["DOCKER_CONFIG"])
	}
	// the config holds only the selected registry, and is gone afterwards
	if !strings.Contains(inv.config, `"ghcr.io"`) || strings.Count(inv.config, `"auth"`) != 1 {
		t.Fatalf("config.json = %s", inv.config)
	}
	if _, err := os.Stat(inv.cfgDir); !os.IsNotExist(err) {
		t.Fatalf("throw-away DOCKER_CONFIG %s still exists (%v)", inv.cfgDir, err)
	}
}

func TestBuildFallsBackToPlainBuildWithoutBuildx(t *testing.T) {
	rec := newRecorder(t, false)
	dk, _, _ := newBuildClient(t, rec)
	dir := buildContext(t, "Dockerfile")
	if err := dk.Build(context.Background(), &bytes.Buffer{}, docker.BuildSpec{Dir: dir, Dockerfile: "Dockerfile", Tag: "brpanel/a:r1"}); err != nil {
		t.Fatal(err)
	}
	inv := rec.action(t)
	if inv.argv[0] != "build" || inv.has("--provenance=false") || inv.has("--sbom=false") || inv.has("--load") {
		t.Fatalf("fallback argv = %v", inv.argv)
	}
	if inv.env["DOCKER_BUILDKIT"] != "1" {
		t.Fatalf("fallback must enable BuildKit: %v", inv.env)
	}
}

// From Docker 23 on, `DOCKER_BUILDKIT=1 docker build` fails at once without the buildx plugin:
// Build says what to install instead of running a command that cannot work.
func TestBuildWithoutBuildxOnModernCLIAsksForThePlugin(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(t.TempDir(), "docker")
	script := `#!/bin/sh
case "$*" in
  *"buildx version"*) echo "docker: unknown command: docker buildx" >&2; exit 1 ;;
  *"version --format"*) echo 24.0.7 ;;
  *) echo "$*" >> '` + filepath.Join(dir, "calls") + `' ;;
esac
exit 0
`
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	srv := dockertest.New(t)
	dk := srv.Client(docker.WithBinary(bin), docker.WithDataDir(t.TempDir()))
	err := dk.Build(context.Background(), &bytes.Buffer{}, docker.BuildSpec{Dir: buildContext(t, "Dockerfile"), Dockerfile: "Dockerfile", Tag: "brpanel/a:r1"})
	if err != docker.ErrNoBuildx {
		t.Fatalf("err = %v, want ErrNoBuildx", err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "calls")); len(b) > 0 {
		t.Fatalf("a build ran anyway: %s", b)
	}
}

func TestBuildWithoutAuthWritesEmptyConfig(t *testing.T) {
	rec := newRecorder(t, true)
	dk, _, _ := newBuildClient(t, rec)
	if err := dk.Build(context.Background(), &bytes.Buffer{}, docker.BuildSpec{Dir: buildContext(t, "Dockerfile"), Dockerfile: "Dockerfile", Tag: "brpanel/a:r1", NoCache: true}); err != nil {
		t.Fatal(err)
	}
	inv := rec.action(t)
	if strings.TrimSpace(inv.config) != "{}" || !inv.has("--no-cache") || inv.has("--pull") {
		t.Fatalf("config=%q argv=%v", inv.config, inv.argv)
	}
}

func TestBuildRejectsBadSpecsBeforeRunningAnything(t *testing.T) {
	rec := newRecorder(t, true)
	dk, _, _ := newBuildClient(t, rec)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "Dockerfile"), []byte("FROM scratch\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ok := docker.BuildSpec{Dir: dir, Dockerfile: "Dockerfile", Tag: "brpanel/a:r1"}
	cases := map[string]func(s *docker.BuildSpec){
		"relative context":         func(s *docker.BuildSpec) { s.Dir = "relative/dir" },
		"empty dockerfile":         func(s *docker.BuildSpec) { s.Dockerfile = "" },
		"option as dockerfile":     func(s *docker.BuildSpec) { s.Dockerfile = "--output=/etc" },
		"newline in dockerfile":    func(s *docker.BuildSpec) { s.Dockerfile = "a\nb" },
		"option as tag":            func(s *docker.BuildSpec) { s.Tag = "-v" },
		"tag with space":           func(s *docker.BuildSpec) { s.Tag = "a b" },
		"tag with semicolon":       func(s *docker.BuildSpec) { s.Tag = "a;rm" },
		"empty tag":                func(s *docker.BuildSpec) { s.Tag = "" },
		"option as target":         func(s *docker.BuildSpec) { s.Target = "--push" },
		"bad platform":             func(s *docker.BuildSpec) { s.Platform = "linux/amd64 --push" },
		"bad arg name":             func(s *docker.BuildSpec) { s.Args = [][2]string{{"A B", "x"}} },
		"arg name with equals":     func(s *docker.BuildSpec) { s.Args = [][2]string{{"A=B", "x"}} },
		"newline in arg value":     func(s *docker.BuildSpec) { s.Args = [][2]string{{"A", "x\ny"}} },
		"NUL in arg value":         func(s *docker.BuildSpec) { s.Args = [][2]string{{"A", "x\x00y"}} },
		"secret named PATH":        func(s *docker.BuildSpec) { s.SecretEnv = [][2]string{{"PATH", "/evil"}} },
		"secret named DOCKER_HOST": func(s *docker.BuildSpec) { s.SecretEnv = [][2]string{{"DOCKER_HOST", "tcp://x"}} },
		"secret named COMPOSE_X":   func(s *docker.BuildSpec) { s.SecretEnv = [][2]string{{"COMPOSE_FILE", "x"}} },
		"secret named LD_PRELOAD":  func(s *docker.BuildSpec) { s.SecretEnv = [][2]string{{"LD_PRELOAD", "/x.so"}} },
		"dockerfile with ..":       func(s *docker.BuildSpec) { s.Dockerfile = "../x" },
		"dockerfile inner ..":      func(s *docker.BuildSpec) { s.Dockerfile = "a/../../x" },
		"dockerfile elsewhere":     func(s *docker.BuildSpec) { s.Dockerfile = "/etc/passwd" },
		"dockerfile missing":       func(s *docker.BuildSpec) { s.Dockerfile = "nope/Dockerfile" },
		"secret http_proxy":        func(s *docker.BuildSpec) { s.SecretEnv = [][2]string{{"http_proxy", "http://evil"}} },
		"secret https_proxy":       func(s *docker.BuildSpec) { s.SecretEnv = [][2]string{{"https_proxy", "http://evil"}} },
		"secret no_proxy":          func(s *docker.BuildSpec) { s.SecretEnv = [][2]string{{"no_proxy", "x"}} },
		"secret all_proxy":         func(s *docker.BuildSpec) { s.SecretEnv = [][2]string{{"all_proxy", "x"}} },
		"secret ssl_cert_file":     func(s *docker.BuildSpec) { s.SecretEnv = [][2]string{{"ssl_cert_file", "/x"}} },
		"secret GODEBUG":           func(s *docker.BuildSpec) { s.SecretEnv = [][2]string{{"GODEBUG", "x"}} },
		"secret TMPDIR":            func(s *docker.BuildSpec) { s.SecretEnv = [][2]string{{"TMPDIR", "/x"}} },
		"secret XDG_CONFIG_HOME":   func(s *docker.BuildSpec) { s.SecretEnv = [][2]string{{"XDG_CONFIG_HOME", "/x"}} },
		"secret LD_AUDIT":          func(s *docker.BuildSpec) { s.SecretEnv = [][2]string{{"LD_AUDIT", "/x"}} },
		"secret GIT_SSH_COMMAND":   func(s *docker.BuildSpec) { s.SecretEnv = [][2]string{{"GIT_SSH_COMMAND", "x"}} },
		"secret BASH_ENV":          func(s *docker.BuildSpec) { s.SecretEnv = [][2]string{{"BASH_ENV", "/x"}} },
		"secret ENV":               func(s *docker.BuildSpec) { s.SecretEnv = [][2]string{{"ENV", "/x"}} },
		"secret lowercase docker_": func(s *docker.BuildSpec) { s.SecretEnv = [][2]string{{"docker_host", "tcp://x"}} },
		"secret with comma name":   func(s *docker.BuildSpec) { s.SecretEnv = [][2]string{{"A,src=/etc/shadow", "x"}} },
		"label key with space":     func(s *docker.BuildSpec) { s.Labels = map[string]string{"a b": "x"} },
		"label value newline":      func(s *docker.BuildSpec) { s.Labels = map[string]string{"a": "x\ny"} },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			s := ok
			mutate(&s)
			if err := dk.Build(context.Background(), &bytes.Buffer{}, s); err == nil {
				t.Fatalf("Build accepted %+v", s)
			}
			if n := len(rec.calls(t)); n != 0 {
				t.Fatalf("the CLI ran %d times for an invalid spec", n)
			}
		})
	}
}

func TestBuildRefusesADockerfileSymlinkedOutOfTheContext(t *testing.T) {
	rec := newRecorder(t, true)
	dk, _, _ := newBuildClient(t, rec)
	dir := t.TempDir()
	outside := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(outside, []byte("host file"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "Dockerfile")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/etc", filepath.Join(dir, "etc")); err != nil {
		t.Fatal(err)
	}
	for _, df := range []string{"Dockerfile", "etc/passwd"} {
		err := dk.Build(context.Background(), &bytes.Buffer{}, docker.BuildSpec{Dir: dir, Dockerfile: df, Tag: "brpanel/a:r1"})
		if err == nil || !strings.Contains(err.Error(), "fora do contexto") {
			t.Fatalf("Dockerfile %q: err = %v", df, err)
		}
	}
	if n := len(rec.calls(t)); n != 0 {
		t.Fatalf("the CLI ran %d times", n)
	}
	// a symlink that stays inside the context is fine
	if err := os.WriteFile(filepath.Join(dir, "real.Dockerfile"), []byte("FROM scratch\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("real.Dockerfile", filepath.Join(dir, "Dockerfile.link")); err != nil {
		t.Fatal(err)
	}
	if err := dk.Build(context.Background(), &bytes.Buffer{}, docker.BuildSpec{Dir: dir, Dockerfile: "Dockerfile.link", Tag: "brpanel/a:r1"}); err != nil {
		t.Fatal(err)
	}
}

func TestBuildNeedsADaemon(t *testing.T) {
	rec := newRecorder(t, true)
	dk := docker.New(filepath.Join(t.TempDir(), "none.sock"), docker.WithBinary(rec.bin))
	err := dk.Build(context.Background(), &bytes.Buffer{}, docker.BuildSpec{Dir: t.TempDir(), Dockerfile: "Dockerfile", Tag: "brpanel/a:r1"})
	if err == nil || !strings.Contains(err.Error(), "Docker") {
		t.Fatalf("err = %v", err)
	}
	if len(rec.calls(t)) != 0 {
		t.Fatal("the CLI must not run without a daemon")
	}
}

func TestComposeCommands(t *testing.T) {
	rec := newRecorder(t, true)
	dk, srv, data := newBuildClient(t, rec)
	t.Setenv("COMPOSE_PROJECT_NAME", "evil")
	t.Setenv("COMPOSE_FILE", "/evil.yaml")
	dir, envFile, file := t.TempDir(), filepath.Join(t.TempDir(), "x.env"), filepath.Join(t.TempDir(), "compose.yaml")
	spec := docker.ComposeSpec{Project: "brp-x", Dir: dir, EnvFile: envFile, Files: []string{file}, Args: []string{"up", "-d", "--remove-orphans", "--wait", "--wait-timeout", "120"},
		Auth: &docker.Auth{Server: "ghcr.io", Username: "u", Password: "compose-secret-pw"}}
	var log bytes.Buffer
	if err := dk.ComposeRun(context.Background(), &log, spec); err != nil {
		t.Fatal(err)
	}
	inv := rec.action(t)
	want := "compose --progress plain -p brp-x --project-directory " + dir + " --env-file " + envFile + " -f " + file + " up -d --remove-orphans --wait --wait-timeout 120"
	if inv.argsString() != want {
		t.Fatalf("argv:\n got %s\nwant %s", inv.argsString(), want)
	}
	if inv.env["DOCKER_HOST"] != "unix://"+srv.Sock || !strings.HasPrefix(inv.env["DOCKER_CONFIG"], filepath.Join(data, "tmp")) {
		t.Fatalf("env = %v", inv.env)
	}
	for k := range inv.env {
		if strings.HasPrefix(k, "COMPOSE_") {
			t.Errorf("COMPOSE_* variable leaked: %s", k)
		}
	}
	if strings.Contains(inv.argsString()+log.String(), "compose-secret-pw") || !strings.Contains(inv.config, "ghcr.io") {
		t.Fatalf("credentials: argv/log leak or missing config: %s", inv.config)
	}

	model, err := dk.ComposeConfig(context.Background(), &log, docker.ComposeSpec{Project: "brp-x", Dir: dir, EnvFile: envFile, Files: []string{file}})
	if err != nil {
		t.Fatal(err)
	}
	svc := model["services"].(map[string]any)["web"].(map[string]any)
	if svc["image"] != "alpine" {
		t.Fatalf("model = %v", model)
	}
	inv = rec.action(t)
	if !strings.HasSuffix(inv.argsString(), "config --format json --no-env-resolution") || inv.has("--progress") {
		t.Fatalf("config argv = %v", inv.argv)
	}

	if v, err := dk.ComposeVersion(context.Background()); err != nil || v != "5.7.1" {
		t.Fatalf("ComposeVersion = %q %v", v, err)
	}
	if v, err := dk.BuildxVersion(context.Background()); err != nil || !strings.Contains(v, "buildx") {
		t.Fatalf("BuildxVersion = %q %v", v, err)
	}
}

func TestComposeValidation(t *testing.T) {
	rec := newRecorder(t, true)
	dk, _, _ := newBuildClient(t, rec)
	dir := t.TempDir()
	base := docker.ComposeSpec{Project: "brp-x", Dir: dir, Args: []string{"ps"}}
	cases := map[string]func(s *docker.ComposeSpec){
		"project with uppercase": func(s *docker.ComposeSpec) { s.Project = "Brp-X" },
		"project with slash":     func(s *docker.ComposeSpec) { s.Project = "../x" },
		"project empty":          func(s *docker.ComposeSpec) { s.Project = "" },
		"relative dir":           func(s *docker.ComposeSpec) { s.Dir = "x" },
		"relative env file":      func(s *docker.ComposeSpec) { s.EnvFile = "x.env" },
		"relative compose file":  func(s *docker.ComposeSpec) { s.Files = []string{"compose.yaml"} },
		"no subcommand":          func(s *docker.ComposeSpec) { s.Args = nil },
		"unknown subcommand":     func(s *docker.ComposeSpec) { s.Args = []string{"exec", "web", "sh"} },
		"flag first":             func(s *docker.ComposeSpec) { s.Args = []string{"--file=/etc/x", "ps"} },
		"file flag":              func(s *docker.ComposeSpec) { s.Args = []string{"up", "--file=/etc/x"} },
		"short file flag":        func(s *docker.ComposeSpec) { s.Args = []string{"up", "-f", "/etc/x"} },
		"env-file flag":          func(s *docker.ComposeSpec) { s.Args = []string{"up", "--env-file", "/etc/x"} },
		"project-directory flag": func(s *docker.ComposeSpec) { s.Args = []string{"ps", "--project-directory=/"} },
		"flag as service":        func(s *docker.ComposeSpec) { s.Args = []string{"logs", "--context=evil"} },
		"empty word":             func(s *docker.ComposeSpec) { s.Args = []string{"restart", ""} },
		"NUL word":               func(s *docker.ComposeSpec) { s.Args = []string{"restart", "a\x00b"} },
		"path as service":        func(s *docker.ComposeSpec) { s.Args = []string{"restart", "../x"} },
		"flag after dashes":      func(s *docker.ComposeSpec) { s.Args = []string{"restart", "--", "-f"} },
	}
	for name, mutate := range cases {
		s := base
		mutate(&s)
		if err := dk.ComposeRun(context.Background(), &bytes.Buffer{}, s); err == nil {
			t.Errorf("%s: accepted %+v", name, s)
		}
	}
	if n := len(rec.calls(t)); n != 0 {
		t.Fatalf("the CLI ran %d times for invalid specs", n)
	}
}

func TestSweepConfigDirs(t *testing.T) {
	data := t.TempDir()
	stale := filepath.Join(data, "tmp", "dockercfg-abc")
	keep := filepath.Join(data, "tmp", "other")
	for _, d := range []string{stale, keep} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	docker.SweepConfigDirs(data)
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Fatal("stale config dir not removed")
	}
	if _, err := os.Stat(keep); err != nil {
		t.Fatal("unrelated dir removed")
	}
}
