package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/viniciusdev772/br_panel/internal/docker/dockertest"
	"github.com/viniciusdev772/br_panel/internal/node"
)

// cliRig is an agent whose docker CLI is a script that records every call: argv, the whole
// environment and the DOCKER_CONFIG it was given.
type cliRig struct {
	data, calls string
	h           http.Handler
	remote      *node.Remote
}

const cliScript = `#!/bin/sh
d='%CALLS%'
n=$(ls "$d" | grep -c '^argv-')
printf '%s\n' "$@" > "$d/argv-$n"
env > "$d/env-$n"
if [ -f "$DOCKER_CONFIG/config.json" ]; then cp "$DOCKER_CONFIG/config.json" "$d/cfg-$n"; stat -c %a "$DOCKER_CONFIG/config.json" > "$d/mode-$n"; echo "$DOCKER_CONFIG" > "$d/cfgdir-$n"; fi
case "$*" in
  *"compose version"*) echo "2.29.1" ;;
  *"buildx version"*) echo "github.com/docker/buildx v0.17.0 abc" ;;
  *"config --format json"*) echo '{"services":{"web":{"image":"nginx:alpine","ports":[{"target":80}]}}}' ;;
  *"ps --all --format json"*) echo '[{"Name":"brp-x-web-1","Service":"web","State":"running","Health":"","ExitCode":0}]' ;;
  *"--progress=plain"*) echo "#1 [internal] load build definition"; echo "token is $NPM_TOKEN" ;;
esac
exit 0
`

func newCLIRig(t *testing.T) *cliRig {
	t.Helper()
	r := &cliRig{data: t.TempDir(), calls: t.TempDir()}
	bin := filepath.Join(t.TempDir(), "docker")
	if err := os.WriteFile(bin, []byte(strings.ReplaceAll(cliScript, "%CALLS%", r.calls)), 0o755); err != nil {
		t.Fatal(err)
	}
	fake := dockertest.New(t)
	for _, d := range []string{"apps/web/src", "apps/web/compose", "env"} {
		if err := os.MkdirAll(filepath.Join(r.data, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	r.h = Handler(node.Local{}, Policy{Roots: []string{r.data}, DockerSocket: fake.Sock, DockerBin: bin})
	ts := httptest.NewServer(r.h)
	t.Cleanup(ts.Close)
	addr := ts.Listener.Addr().String()
	r.remote = node.NewRemote("srv2", func(ctx context.Context) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", addr)
	})
	return r
}

// argvs returns the argv of every call the script recorded, in order.
func (r *cliRig) argvs(t *testing.T) [][]string {
	t.Helper()
	var out [][]string
	for n := 0; ; n++ {
		b, err := os.ReadFile(filepath.Join(r.calls, "argv-"+itoa(n)))
		if err != nil {
			return out
		}
		out = append(out, strings.Split(strings.TrimSuffix(string(b), "\n"), "\n"))
	}
}

func itoa(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}

func (r *cliRig) path(rel string) string { return filepath.Join(r.data, rel) }

func (r *cliRig) buildReq() node.DockerBuildReq {
	if err := os.WriteFile(r.path("apps/web/src/Dockerfile"), []byte("FROM mirror.gcr.io/library/alpine:3.20\n"), 0o644); err != nil {
		panic(err)
	}
	return node.DockerBuildReq{Dir: r.path("apps/web/src"), Dockerfile: r.path("apps/web/src/Dockerfile"), Tag: "brpanel/web:r1",
		Labels: map[string]string{"brpanel.app": "web"}}
}

// The build runs here, from a typed spec: argv by the client, secrets only in the environment of
// the child, a throw-away DOCKER_CONFIG with the one credential that is gone afterwards, and none
// of the agent's own environment.
func TestDockerBuildRunsWithAWhitelistedEnvironment(t *testing.T) {
	t.Setenv("DOCKER_HOST", "tcp://evil.example.com:2375")
	t.Setenv("PAINEL_SEGREDO_DO_AGENTE", "nao-pode-vazar")
	r := newCLIRig(t)
	req := r.buildReq()
	req.Args = [][2]string{{"NODE_ENV", "production"}}
	req.SecretEnv = [][2]string{{"NPM_TOKEN", "abc12345-segredo"}}
	req.Auth = &node.RegistryAuth{Server: "ghcr.io", Username: "eu", Password: "senha-de-exemplo"}
	var out bytes.Buffer
	if err := r.remote.DockerBuild(context.Background(), req, &out); err != nil {
		t.Fatalf("build: %v\n%s", err, out.String())
	}
	argvs := r.argvs(t)
	var build []string
	for _, a := range argvs {
		if strings.Contains(strings.Join(a, " "), "--progress=plain") {
			build = a
		}
	}
	if build == nil {
		t.Fatalf("nenhum build: %v", argvs)
	}
	joined := strings.Join(build, " ")
	for _, want := range []string{"buildx build", "-t brpanel/web:r1", "--build-arg NODE_ENV=production", "--secret id=NPM_TOKEN,env=NPM_TOKEN", "--label brpanel.app=web"} {
		if !strings.Contains(joined, want) {
			t.Errorf("argv sem %q: %s", want, joined)
		}
	}
	for _, leak := range []string{"abc12345-segredo", "senha-de-exemplo", "evil.example.com"} {
		if strings.Contains(joined, leak) {
			t.Errorf("%q no argv: %s", leak, joined)
		}
	}
	// the build is the last call; read its environment and its config
	n := len(argvs) - 1
	for i, a := range argvs {
		if strings.Contains(strings.Join(a, " "), "--progress=plain") {
			n = i
		}
	}
	env, _ := os.ReadFile(filepath.Join(r.calls, "env-"+itoa(n)))
	if !strings.Contains(string(env), "NPM_TOKEN=abc12345-segredo") {
		t.Error("o segredo chega ao CLI pelo ambiente")
	}
	for _, leak := range []string{"PAINEL_SEGREDO_DO_AGENTE", "evil.example.com"} {
		if strings.Contains(string(env), leak) {
			t.Errorf("o ambiente do agente vazou para o build: %q", leak)
		}
	}
	if !strings.Contains(string(env), "DOCKER_HOST=unix://") {
		t.Errorf("DOCKER_HOST deve ser o socket local:\n%s", env)
	}
	mode, _ := os.ReadFile(filepath.Join(r.calls, "mode-"+itoa(n)))
	cfg, _ := os.ReadFile(filepath.Join(r.calls, "cfg-"+itoa(n)))
	if strings.TrimSpace(string(mode)) != "600" || !strings.Contains(string(cfg), "ghcr.io") {
		t.Errorf("config do registro: modo %q conteúdo %s", mode, cfg)
	}
	dir, _ := os.ReadFile(filepath.Join(r.calls, "cfgdir-"+itoa(n)))
	if _, err := os.Stat(strings.TrimSpace(string(dir))); !os.IsNotExist(err) {
		t.Errorf("o DOCKER_CONFIG descartável deve sumir depois do comando: %v", err)
	}
	if !strings.Contains(out.String(), "token is abc12345-segredo") {
		// the agent streams what the build printed; the panel redacts it (deploy tests)
		t.Logf("saída: %q", out.String())
	}
}

// Everything a hostile or confused panel could put in the requests is refused before any process
// starts: nothing may reach the docker script.
func TestDockerCLIRoutesRefuseMaliciousRequests(t *testing.T) {
	r := newCLIRig(t)
	good := r.buildReq()
	mod := func(f func(*node.DockerBuildReq)) node.DockerBuildReq {
		c := good
		c.Labels = map[string]string{"brpanel.app": "web"}
		f(&c)
		return c
	}
	builds := map[string]node.DockerBuildReq{
		"contexto fora das apps":     mod(func(c *node.DockerBuildReq) { c.Dir = "/etc" }),
		"contexto na pasta de dados": mod(func(c *node.DockerBuildReq) { c.Dir = r.data }),
		"contexto com ..":            mod(func(c *node.DockerBuildReq) { c.Dir = r.path("apps/web/../../..") }),
		"contexto de nome inválido":  mod(func(c *node.DockerBuildReq) { c.Dir = r.path("apps/WEB;x/src") }),
		"etiqueta de outra imagem":   mod(func(c *node.DockerBuildReq) { c.Tag = "nginx:latest" }),
		"etiqueta sem versão":        mod(func(c *node.DockerBuildReq) { c.Tag = "brpanel/web:latest" }),
		"etiqueta com opção":         mod(func(c *node.DockerBuildReq) { c.Tag = "brpanel/web:r1 --privileged" }),
		"plataforma com injeção":     mod(func(c *node.DockerBuildReq) { c.Platform = "linux/amd64;rm" }),
		"rótulo de outro dono":       mod(func(c *node.DockerBuildReq) { c.Labels = map[string]string{"com.example.x": "1"} }),
		"registro com espaço":        mod(func(c *node.DockerBuildReq) { c.Auth = &node.RegistryAuth{Server: "a b", Username: "u"} }),
		"registro com caminho": mod(func(c *node.DockerBuildReq) {
			c.Auth = &node.RegistryAuth{Server: "evil.example.com/x@y", Username: "u"}
		}),
		"segredo PATH":                mod(func(c *node.DockerBuildReq) { c.SecretEnv = [][2]string{{"PATH", "/tmp"}} }),
		"segredo DOCKER_HOST":         mod(func(c *node.DockerBuildReq) { c.SecretEnv = [][2]string{{"DOCKER_HOST", "tcp://evil:1"}} }),
		"segredo LD_PRELOAD":          mod(func(c *node.DockerBuildReq) { c.SecretEnv = [][2]string{{"LD_PRELOAD", "/tmp/x.so"}} }),
		"segredo com quebra de linha": mod(func(c *node.DockerBuildReq) { c.SecretEnv = [][2]string{{"TOKEN", "a\nb"}} }),
		"build arg com nome inválido": mod(func(c *node.DockerBuildReq) { c.Args = [][2]string{{"--privileged", "1"}} }),
		"Dockerfile como opção":       mod(func(c *node.DockerBuildReq) { c.Dockerfile = "--allow=network.host" }),
		"Dockerfile com ..":           mod(func(c *node.DockerBuildReq) { c.Dockerfile = "../../../etc/passwd" }),
		"Dockerfile fora do contexto": mod(func(c *node.DockerBuildReq) { c.Dockerfile = "/etc/passwd" }),
		"alvo com opção":              mod(func(c *node.DockerBuildReq) { c.Target = "--network=host" }),
	}
	for name, req := range builds {
		var out bytes.Buffer
		if err := r.remote.DockerBuild(context.Background(), req, &out); err == nil {
			t.Errorf("build %q deveria ser recusado", name)
		}
	}
	// a Dockerfile that is a link to a host file
	if err := os.Symlink("/etc/passwd", r.path("apps/web/src/Elo")); err != nil {
		t.Fatal(err)
	}
	if err := r.remote.DockerBuild(context.Background(), mod(func(c *node.DockerBuildReq) { c.Dockerfile = "Elo" }), io.Discard); err == nil {
		t.Error("Dockerfile que é link para fora do contexto deveria ser recusado")
	}

	cmp := func(f func(*node.DockerComposeReq)) node.DockerComposeReq {
		c := node.DockerComposeReq{Project: "brp-web", Dir: r.path("apps/web/compose"), Files: []string{r.path("apps/web/compose/model-1.json")}, Args: []string{"up", "-d"}, Op: "config"}
		f(&c)
		return c
	}
	composes := map[string]node.DockerComposeReq{
		"projeto de outro":       cmp(func(c *node.DockerComposeReq) { c.Project = "outro" }),
		"projeto com opção":      cmp(func(c *node.DockerComposeReq) { c.Project = "brp-web --file x" }),
		"pasta fora das apps":    cmp(func(c *node.DockerComposeReq) { c.Dir = "/etc" }),
		"arquivo fora das apps":  cmp(func(c *node.DockerComposeReq) { c.Files = []string{"/etc/passwd"} }),
		"sem arquivos":           cmp(func(c *node.DockerComposeReq) { c.Files = nil }),
		"env fora do painel":     cmp(func(c *node.DockerComposeReq) { c.EnvFile = "/etc/shadow" }),
		"subcomando exec":        cmp(func(c *node.DockerComposeReq) { c.Args = []string{"exec", "web", "sh"} }),
		"subcomando run":         cmp(func(c *node.DockerComposeReq) { c.Args = []string{"run", "web"} }),
		"subcomando cp":          cmp(func(c *node.DockerComposeReq) { c.Args = []string{"cp", "web:/etc/shadow", "/tmp/x"} }),
		"-f na linha":            cmp(func(c *node.DockerComposeReq) { c.Args = []string{"up", "-f", "/etc/x.yml"} }),
		"--context":              cmp(func(c *node.DockerComposeReq) { c.Args = []string{"up", "--context", "evil"} }),
		"-H":                     cmp(func(c *node.DockerComposeReq) { c.Args = []string{"up", "-H", "tcp://evil:1"} }),
		"--privileged":           cmp(func(c *node.DockerComposeReq) { c.Args = []string{"up", "--privileged"} }),
		"serviço com opção":      cmp(func(c *node.DockerComposeReq) { c.Args = []string{"up", "--", "--file=x"} }),
		"registro inválido":      cmp(func(c *node.DockerComposeReq) { c.Auth = &node.RegistryAuth{Server: "x y"} }),
		"mais de 8 arquivos":     cmp(func(c *node.DockerComposeReq) { c.Files = make([]string, 9) }),
		"arquivo relativo":       cmp(func(c *node.DockerComposeReq) { c.Files = []string{"model.json"} }),
		"arquivo com ..":         cmp(func(c *node.DockerComposeReq) { c.Files = []string{r.path("apps/web/../../x.json")} }),
		"nome de app inválido":   cmp(func(c *node.DockerComposeReq) { c.Dir = r.path("apps/A;b/compose") }),
		"pasta de dados inteira": cmp(func(c *node.DockerComposeReq) { c.Dir = r.data }),
	}
	for name, req := range composes {
		req := req
		if err := r.remote.DockerCompose(context.Background(), req, io.Discard); err == nil {
			t.Errorf("compose %q deveria ser recusado", name)
		}
	}
	for _, op := range []string{"", "up", "down", "config;rm", "logs"} {
		req := cmp(func(c *node.DockerComposeReq) { c.Op = op })
		if _, err := r.remote.DockerComposeOut(context.Background(), req, io.Discard); err == nil {
			t.Errorf("operação de leitura %q deveria ser recusada", op)
		}
	}
	if _, err := r.remote.DockerVersion(context.Background(), "docker; id"); err == nil {
		t.Error("versão desconhecida deveria ser recusada")
	}
	for _, a := range r.argvs(t) {
		if s := strings.Join(a, " "); strings.Contains(s, "--progress=plain") || strings.Contains(s, "up") {
			t.Errorf("um pedido recusado chegou ao CLI: %s", s)
		}
	}
}

// Compose runs through the same typed spec; reads come back as data.
func TestDockerComposeRoutes(t *testing.T) {
	r := newCLIRig(t)
	ctx := context.Background()
	if err := os.WriteFile(r.path("apps/web/compose/model-1.json"), []byte(`{"services":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	req := node.DockerComposeReq{Project: "brp-web", Dir: r.path("apps/web/compose"), EnvFile: r.path("env/web.compose.env"),
		Files: []string{r.path("apps/web/compose/model-1.json")}}
	v, err := r.remote.DockerVersion(ctx, "compose")
	if err != nil || v != "2.29.1" {
		t.Fatalf("versão: %q %v", v, err)
	}
	if v, err = r.remote.DockerVersion(ctx, "buildx"); err != nil || !strings.Contains(v, "buildx") {
		t.Fatalf("buildx: %q %v", v, err)
	}
	req.Op = "config"
	var log bytes.Buffer
	raw, err := r.remote.DockerComposeOut(ctx, req, &log)
	if err != nil {
		t.Fatal(err)
	}
	var model map[string]any
	if json.Unmarshal(raw, &model) != nil || model["services"] == nil {
		t.Fatalf("config: %s", raw)
	}
	req.Op = "ps"
	if raw, err = r.remote.DockerComposeOut(ctx, req, &log); err != nil || !strings.Contains(string(raw), "brp-x-web-1") {
		t.Fatalf("ps: %s %v", raw, err)
	}
	req.Op, req.Args = "", []string{"up", "-d", "--remove-orphans", "--no-build", "--wait"}
	if err := r.remote.DockerCompose(ctx, req, io.Discard); err != nil {
		t.Fatalf("up: %v", err)
	}
	found := false
	for _, a := range r.argvs(t) {
		s := strings.Join(a, " ")
		if strings.Contains(s, "compose") && strings.Contains(s, "up -d --remove-orphans --no-build --wait") {
			found = true
			for _, want := range []string{"-p brp-web", "--project-directory " + r.path("apps/web/compose"), "--env-file " + r.path("env/web.compose.env"), "-f " + r.path("apps/web/compose/model-1.json")} {
				if !strings.Contains(s, want) {
					t.Errorf("argv sem %q: %s", want, s)
				}
			}
		}
	}
	if !found {
		t.Errorf("compose up não foi chamado: %v", r.argvs(t))
	}
}

// The context is prepared where the checkout is, and the hostile repository gets no way through.
func TestDockerPrepare(t *testing.T) {
	r := newCLIRig(t)
	ctx := context.Background()
	app, src := r.path("apps/web"), r.path("apps/web/src")
	base := node.DockerPrepareReq{Source: "dockerfile", AppDir: app, Src: src, Proj: src}
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(src, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("Dockerfile", "FROM node:22 AS build\nFROM mirror.gcr.io/library/alpine:3.20\n")
	rep, err := r.remote.DockerPrepare(ctx, base)
	if err != nil || rep.Dir != src || rep.Dockerfile != filepath.Join(src, "Dockerfile") || len(rep.Froms) != 2 || rep.Froms[0] != "node:22" {
		t.Fatalf("dockerfile: %+v %v", rep, err)
	}
	// inline
	in := base
	in.Inline = "FROM alpine:3.20\n"
	if rep, err = r.remote.DockerPrepare(ctx, in); err != nil || rep.Dir != filepath.Join(app, "inline") {
		t.Fatalf("inline: %+v %v", rep, err)
	}
	// auto: a static site
	write("index.html", "<h1>oi</h1>")
	au := base
	au.Source = "auto"
	if rep, err = r.remote.DockerPrepare(ctx, au); err != nil || rep.Kind == "" || rep.Port == 0 {
		t.Fatalf("auto: %+v %v", rep, err)
	}
	if b, err := os.ReadFile(filepath.Join(src, "Dockerfile.brpanel")); err != nil || !strings.Contains(string(b), "FROM") {
		t.Errorf("Dockerfile gerado: %v", err)
	}
	// hostile requests
	if err := os.Symlink("/etc/passwd", filepath.Join(src, "package.json")); err != nil {
		t.Fatal(err)
	}
	if _, err := r.remote.DockerPrepare(ctx, au); err == nil {
		t.Error("package.json que é link deveria ser recusado")
	}
	for name, req := range map[string]node.DockerPrepareReq{
		"pasta do app fora":     {Source: "dockerfile", AppDir: "/etc", Src: "/etc", Proj: "/etc"},
		"src não está no app":   {Source: "dockerfile", AppDir: app, Src: r.path("apps/outro/src"), Proj: r.path("apps/outro/src")},
		"proj fora do src":      {Source: "dockerfile", AppDir: app, Src: src, Proj: app},
		"raiz com ..":           {Source: "dockerfile", AppDir: app, Src: src, Proj: src, Root: "../x"},
		"contexto com ..":       {Source: "dockerfile", AppDir: app, Src: src, Proj: src, Context: "../.."},
		"Dockerfile absoluto":   {Source: "dockerfile", AppDir: app, Src: src, Proj: src, Dockerfile: "/etc/passwd"},
		"Dockerfile é um link":  {Source: "dockerfile", AppDir: app, Src: src, Proj: src, Dockerfile: "package.json"},
		"origem desconhecida":   {Source: "compose", AppDir: app, Src: src, Proj: src},
		"Dockerfile que falta":  {Source: "dockerfile", AppDir: app, Src: src, Proj: src, Dockerfile: "NaoExiste"},
		"comando com controle":  {Source: "auto", AppDir: app, Src: src, Proj: src, Start: "node a\x00"},
		"app com nome inválido": {Source: "dockerfile", AppDir: r.path("apps/A B"), Src: r.path("apps/A B/src"), Proj: r.path("apps/A B/src")},
	} {
		if _, err := r.remote.DockerPrepare(ctx, req); err == nil {
			t.Errorf("prepare %q deveria ser recusado", name)
		}
	}
}

func TestDockerInstallRoute(t *testing.T) {
	var ran bool
	fake := dockertest.New(t)
	h := Handler(node.Local{}, Policy{Roots: []string{t.TempDir()}, DockerSocket: fake.Sock,
		DockerInstall: func(_ context.Context, log io.Writer) error {
			ran = true
			io.WriteString(log, "instalando\n")
			return nil
		}})
	ts := httptest.NewServer(h)
	defer ts.Close()
	addr := ts.Listener.Addr().String()
	rm := node.NewRemote("srv2", func(ctx context.Context) (net.Conn, error) { return (&net.Dialer{}).DialContext(ctx, "tcp", addr) })
	var out bytes.Buffer
	if err := rm.DockerInstall(context.Background(), &out); err != nil || !ran || out.String() != "instalando\n" {
		t.Fatalf("install: %v %v %q", err, ran, out.String())
	}
}
