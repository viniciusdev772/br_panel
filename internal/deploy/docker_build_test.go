package deploy

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/viniciusdev772/br_panel/internal/docker"
	"github.com/viniciusdev772/br_panel/internal/docker/dockertest"
	"github.com/viniciusdev772/br_panel/internal/store"
)

// buildRig is a dockerRig whose `docker` CLI is a script that records every call (argv and
// environment) and plays the build: the fake daemon does not build, so the release image is
// seeded where the script "built" it.
type buildRig struct {
	*dockerRig
	calls string // folder the script records into
}

func newBuildRig(t *testing.T) *buildRig {
	t.Helper()
	r := newDockerRig(t)
	calls := t.TempDir()
	bin := filepath.Join(t.TempDir(), "docker")
	script := `#!/bin/sh
d='` + calls + `'
n=$(ls "$d" | grep -c '^argv-')
printf '%s\n' "$@" > "$d/argv-$n"
env > "$d/env-$n"
case "$*" in
  *"buildx version"*) echo "github.com/docker/buildx v0.39.0 abc" ;;
  *"--progress=plain"*)
    echo "#1 [internal] load build definition"
    echo "token is $NPM_TOKEN"
    if [ -f "$d/fail" ]; then cat "$d/fail"; exit 1; fi ;;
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
	r.d.gitProtocols = "file:https:ssh"
	return &buildRig{dockerRig: r, calls: calls}
}

// builds returns the argv and environment of every build call.
func (r *buildRig) builds(t *testing.T) (argvs [][]string, envs []string) {
	t.Helper()
	for n := 0; ; n++ {
		a, err := os.ReadFile(filepath.Join(r.calls, "argv-"+strconv.Itoa(n)))
		if err != nil {
			return
		}
		if !strings.Contains(string(a), "--progress=plain") {
			continue
		}
		e, _ := os.ReadFile(filepath.Join(r.calls, "env-"+strconv.Itoa(n)))
		argvs = append(argvs, strings.Split(strings.TrimSuffix(string(a), "\n"), "\n"))
		envs = append(envs, string(e))
	}
}

func hasGit(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("precisa do git")
	}
}

func dockerfileApp(repo string) store.App {
	return store.App{Name: "web", Repo: repo, Branch: "main", Port: 3100, Domain: "web.example.com",
		Env: "NPM_TOKEN=abc12345-segredo\nOUTRA=1",
		Docker: store.DockerSpec{Source: "dockerfile", ContainerPort: 80, BuildSecrets: []string{"NPM_TOKEN"},
			BuildArgs: "NODE_ENV=production"}}
}

func TestDockerfileBuildFromLocalRepoKeepsSecretsOutOfArgvAndLog(t *testing.T) {
	hasGit(t)
	r := newBuildRig(t)
	repo := gitRepo(t, map[string]string{"Dockerfile": "FROM mirror.gcr.io/library/alpine:3.20\nCMD [\"httpd\",\"-f\"]\n"}, nil)
	r.srv.AddImage("brpanel/web:r1", dockertest.ImageSpec{ExposedPorts: []string{"80/tcp"}})
	r.create(t, dockerfileApp(repo))
	log, err := r.deploy(t, "web")
	if err != nil {
		t.Fatalf("deploy: %v\n%s", err, log)
	}
	argvs, envs := r.builds(t)
	if len(argvs) != 1 {
		t.Fatalf("%d builds, quero 1", len(argvs))
	}
	argv := strings.Join(argvs[0], " ")
	for _, want := range []string{"-t brpanel/web:r1", "--build-arg NODE_ENV=production", "--secret id=NPM_TOKEN,env=NPM_TOKEN", "--label brpanel.app=web"} {
		if !strings.Contains(argv, want) {
			t.Errorf("argv sem %q: %s", want, argv)
		}
	}
	if strings.Contains(argv, "--pull") {
		t.Errorf("a base com versão fixa não busca de novo a cada build: %s", argv)
	}
	if strings.Contains(argv, "abc12345-segredo") {
		t.Errorf("o valor do segredo foi parar no argv: %s", argv)
	}
	if !strings.Contains(envs[0], "NPM_TOKEN=abc12345-segredo") {
		t.Error("o segredo chega ao CLI pelo ambiente")
	}
	if strings.Contains(log, "abc12345-segredo") || !strings.Contains(log, "token is ***") {
		t.Errorf("o log do deploy não pode ter o valor do segredo:\n%s", log)
	}
	rel, ok := r.st.ActiveRelease("web")
	if !ok || rel.Image != "brpanel/web:r1" {
		t.Fatalf("release = %+v", rel)
	}
	if !strings.Contains(strings.Join(r.names(t), ","), "brp-web-r1-0") {
		t.Errorf("contêineres = %v", r.names(t))
	}
}

func TestDockerfileBuildPullPolicy(t *testing.T) {
	for _, tc := range []struct {
		name, from string
		pull       bool
		want       bool
	}{
		{"versão fixa", "FROM mirror.gcr.io/library/alpine:3.20", false, false},
		{"latest", "FROM mirror.gcr.io/library/alpine:latest", false, true},
		{"sem versão", "FROM alpine", false, true},
		{"digest", "FROM alpine@sha256:" + strings.Repeat("a", 64), false, false},
		{"argumento", "ARG B=alpine\nFROM $B", false, false},
		{"estágio interno", "FROM alpine:3.20 AS build\nFROM build", false, false},
		{"scratch", "FROM alpine:3.20 AS b\nFROM scratch", false, false},
		{"estágio sem versão", "FROM node:22 AS b\nFROM nginx", false, true},
		{"porta no registro", "FROM localhost:5000/app:1", false, false},
		{"flag --platform", "FROM --platform=linux/amd64 alpine", false, true},
	} {
		f := filepath.Join(t.TempDir(), "Dockerfile")
		if err := os.WriteFile(f, []byte(tc.from+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if got := fromNeedsPull(f); got != tc.want {
			t.Errorf("%s: fromNeedsPull = %v, quero %v", tc.name, got, tc.want)
		}
	}
}

func TestDockerfileBuildPullFlagWhenAsked(t *testing.T) {
	hasGit(t)
	r := newBuildRig(t)
	repo := gitRepo(t, map[string]string{"Dockerfile": "FROM mirror.gcr.io/library/alpine:3.20\n"}, nil)
	r.srv.AddImage("brpanel/web:r1", dockertest.ImageSpec{ExposedPorts: []string{"80/tcp"}})
	a := dockerfileApp(repo)
	a.Docker.Pull, a.Docker.BuildSecrets, a.Docker.BuildArgs = true, nil, ""
	r.create(t, a)
	if log, err := r.deploy(t, "web"); err != nil {
		t.Fatalf("%v\n%s", err, log)
	}
	argvs, _ := r.builds(t)
	if len(argvs) != 1 || !strings.Contains(strings.Join(argvs[0], " "), "--pull") {
		t.Errorf("argv = %v", argvs)
	}
}

func TestDockerfileSymlinkedToHostFileIsRefused(t *testing.T) {
	hasGit(t)
	r := newBuildRig(t)
	secret := filepath.Join(t.TempDir(), "brpanel.db")
	if err := os.WriteFile(secret, []byte("SEGREDO-DO-HOST"), 0o600); err != nil {
		t.Fatal(err)
	}
	repo := gitRepo(t, map[string]string{"README.md": "x"}, map[string]string{"Dockerfile": secret})
	r.create(t, dockerfileApp(repo))
	log, err := r.deploy(t, "web")
	if err == nil || !strings.Contains(err.Error(), "atalho") {
		t.Fatalf("err = %v\n%s", err, log)
	}
	if argvs, _ := r.builds(t); len(argvs) != 0 {
		t.Error("nenhum build pode começar com um Dockerfile que aponta para fora")
	}
	if rel, ok := r.st.GetRelease("web", 1); !ok || rel.Status != store.ReleaseFailed {
		t.Errorf("release = %+v %v", rel, ok)
	}
}

func TestDockerfileContextAndDockerfileEscapesAreRefused(t *testing.T) {
	hasGit(t)
	for name, mut := range map[string]func(*store.DockerSpec){
		"contexto com ..":     func(s *store.DockerSpec) { s.Context = "../fora" },
		"dockerfile com ..":   func(s *store.DockerSpec) { s.Dockerfile = "../Dockerfile" },
		"dockerfile absoluto": func(s *store.DockerSpec) { s.Dockerfile = "/etc/passwd" },
		"dockerfile fora do contexto": func(s *store.DockerSpec) {
			s.Context = "sub"
		},
	} {
		r := newBuildRig(t)
		repo := gitRepo(t, map[string]string{"Dockerfile": "FROM alpine:3.20\n", "sub/x": "x"}, nil)
		a := dockerfileApp(repo)
		mut(&a.Docker)
		r.create(t, a)
		if log, err := r.deploy(t, "web"); err == nil {
			t.Errorf("%s: o deploy devia falhar\n%s", name, log)
		}
		if argvs, _ := r.builds(t); len(argvs) != 0 {
			t.Errorf("%s: houve build", name)
		}
	}
}

func TestDockerfileSymlinkedDockerignoreIsRefused(t *testing.T) {
	hasGit(t)
	r := newBuildRig(t)
	repo := gitRepo(t, map[string]string{"Dockerfile": "FROM alpine:3.20\n"}, map[string]string{".dockerignore": "/etc/passwd"})
	r.create(t, dockerfileApp(repo))
	if _, err := r.deploy(t, "web"); err == nil || !strings.Contains(err.Error(), "atalho") {
		t.Fatalf("err = %v", err)
	}
}

func TestInlineDockerfileBuildsWithoutARepository(t *testing.T) {
	r := newBuildRig(t)
	r.srv.AddImage("brpanel/web:r1", dockertest.ImageSpec{ExposedPorts: []string{"80/tcp"}})
	a := dockerfileApp("")
	a.Docker.DockerfileInline = "FROM mirror.gcr.io/library/alpine:3.20\nCMD [\"httpd\",\"-f\"]\n"
	a.Docker.BuildSecrets = nil
	r.create(t, a)
	log, err := r.deploy(t, "web")
	if err != nil {
		t.Fatalf("%v\n%s", err, log)
	}
	argvs, _ := r.builds(t)
	if len(argvs) != 1 || !strings.Contains(strings.Join(argvs[0], " "), inlineDockerfile) {
		t.Fatalf("argv = %v", argvs)
	}
	if b, err := os.ReadFile(filepath.Join(r.d.Paths.AppDir("web"), "inline", inlineDockerfile)); err != nil || !strings.Contains(string(b), "httpd") {
		t.Errorf("Dockerfile gravado: %q %v", b, err)
	}
	if _, err := os.Stat(r.d.Paths.SrcDir("web")); err == nil {
		t.Error("um Dockerfile colado não baixa o repositório")
	}
}

func TestBuildSecretMissingFromEnvFails(t *testing.T) {
	r := newBuildRig(t)
	a := dockerfileApp("")
	a.Docker.DockerfileInline = "FROM alpine:3.20\n"
	a.Env = "OUTRA=1"
	r.create(t, a)
	if _, err := r.deploy(t, "web"); err == nil || !strings.Contains(err.Error(), "NPM_TOKEN") {
		t.Fatalf("err = %v", err)
	}
}

func TestBuildArgWithSecretLookingNameIsRefusedAtDeploy(t *testing.T) {
	r := newBuildRig(t)
	a := dockerfileApp("")
	a.Docker.DockerfileInline = "FROM alpine:3.20\n"
	a.Docker.BuildSecrets = nil
	a.Docker.BuildArgs = "API_TOKEN=abc"
	r.create(t, a)
	if _, err := r.deploy(t, "web"); err == nil || !strings.Contains(err.Error(), "segredo") {
		t.Fatalf("err = %v", err)
	}
	if argvs, _ := r.builds(t); len(argvs) != 0 {
		t.Error("não pode haver build")
	}
}

func TestBuildFailureTranslations(t *testing.T) {
	for name, tc := range map[string]struct{ out, want string }{
		"sem memória":   {"#7 ERROR: process \"/bin/sh -c npm ci\" did not complete successfully: exit code: 137", "sem memória"},
		"morto":         {"signal: killed", "sem memória"},
		"limite do hub": {"toomanyrequests: You have reached your pull rate limit", "limite de downloads"},
		"erro comum":    {"#5 ERROR: failed to solve: dockerfile parse error", "exit status"},
	} {
		r := newBuildRig(t)
		if err := os.WriteFile(filepath.Join(r.calls, "fail"), []byte(tc.out+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		a := dockerfileApp("")
		a.Docker.DockerfileInline = "FROM alpine:3.20\n"
		a.Docker.BuildSecrets = nil
		r.create(t, a)
		log, err := r.deploy(t, "web")
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, quero %q", name, err, tc.want)
		}
		if tc.want == "exit status" && !strings.Contains(log, "dockerfile parse error") {
			t.Errorf("%s: a saída do build vai para o log:\n%s", name, log)
		}
		if rel, ok := r.st.GetRelease("web", 1); !ok || rel.Status != store.ReleaseFailed {
			t.Errorf("%s: release = %+v", name, rel)
		}
	}
}

func TestBuildRefusesWhenDiskIsAlmostFull(t *testing.T) {
	r := newBuildRig(t)
	r.d.dk.diskFree = func(string) (int64, int64) { return 500 << 20, 100 << 30 }
	a := dockerfileApp("")
	a.Docker.DockerfileInline = "FROM alpine:3.20\n"
	a.Docker.BuildSecrets = nil
	r.create(t, a)
	log, err := r.deploy(t, "web")
	if err == nil || !strings.Contains(err.Error(), "espaço em disco") {
		t.Fatalf("err = %v\n%s", err, log)
	}
	if argvs, _ := r.builds(t); len(argvs) != 0 {
		t.Error("não pode haver build com o disco cheio")
	}
	var seen bool
	for _, e := range r.st.Events(20) {
		seen = seen || e.Topic == store.TopicDiskLow
	}
	if !seen {
		t.Error("falta o evento disk_low")
	}
	// A big disk with a small free percentage is refused too.
	r.d.dk.diskFree = func(string) (int64, int64) { return 5 << 30, 100 << 30 }
	if err := r.d.preflight(context.Background(), r.d.Docker(), "web", &bytes.Buffer{}); err == nil {
		t.Error("menos de 10% livre deve recusar")
	}
}

func TestBuildsRunOneAtATime(t *testing.T) {
	r := newBuildRig(t)
	var log bytes.Buffer
	release, err := r.d.acquireBuild(context.Background(), &log)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 80*time.Millisecond)
	defer cancel()
	if _, err := r.d.acquireBuild(ctx, &log); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("o segundo build espera o primeiro: %v", err)
	}
	if !strings.Contains(log.String(), "aguardando outro build") {
		t.Errorf("log = %q", log.String())
	}
	release()
	rel2, err := r.d.acquireBuild(context.Background(), &log)
	if err != nil {
		t.Fatal(err)
	}
	rel2()
}

// The registry credential reaches a private base image in a later stage, and never another host.
func TestBuildAuthLooksAtEveryStage(t *testing.T) {
	r := newDockerRig(t)
	if err := r.st.AddRegistry(store.Registry{Name: "ghcr", Server: "ghcr.io", Username: "eu", Password: "senha-de-exemplo"}); err != nil {
		t.Fatal(err)
	}
	df := filepath.Join(t.TempDir(), "Dockerfile")
	if err := os.WriteFile(df, []byte("FROM node:20 AS build\nRUN true\nFROM ghcr.io/dono/runtime:1\nCOPY --from=build /x /x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if au := r.d.buildAuth("ghcr", df); au == nil || au.Username != "eu" {
		t.Fatalf("auth = %+v, want the ghcr credential", au)
	}
	public := filepath.Join(t.TempDir(), "Dockerfile")
	_ = os.WriteFile(public, []byte("FROM node:20\n"), 0o600)
	if au := r.d.buildAuth("ghcr", public); au != nil {
		t.Fatalf("credential sent for another host: %+v", au)
	}
}

func TestRedactAndTail(t *testing.T) {
	var out bytes.Buffer
	w, flush := redact(&out, []string{"abc12345", "ab"})
	if n, err := w.Write([]byte("x abc12345 y ab z\n")); n != 18 || err != nil {
		t.Fatalf("%d %v", n, err)
	}
	if out.String() != "x *** y ab z\n" {
		t.Errorf("out = %q (segredos curtos demais ficam como estão)", out.String())
	}
	// A secret cut in two by the chunks of the output is still hidden, and the end of a line
	// without a newline comes out on flush.
	out.Reset()
	for _, p := range []string{"token=abc1", "2345 ok\nfim abc", "12345"} {
		_, _ = w.Write([]byte(p))
	}
	flush()
	if out.String() != "token=*** ok\nfim ***" {
		t.Errorf("out = %q", out.String())
	}
	tl := &tailBuffer{max: 4}
	_, _ = tl.Write([]byte("abcdefgh"))
	if tl.String() != "efgh" {
		t.Errorf("tail = %q", tl.String())
	}
}
