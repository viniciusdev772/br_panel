package server

import (
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/viniciusdev772/br_panel/internal/store"
)

func dockerForm(extra url.Values) url.Values {
	v := url.Values{"runtime": {"docker"}, "docker_form": {"1"}, "image": {"nginx:1.27"}, "domain": {"app.example.com"}, "replicas": {"1"}}
	for k, e := range extra {
		v[k] = e
	}
	return v
}

func parse(t *testing.T, v url.Values, old *store.App) (store.App, error) {
	t.Helper()
	r := httptest.NewRequest("POST", "/apps", strings.NewReader(v.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return appFromFormFor(r, "web", old)
}

func TestAppFromFormDocker(t *testing.T) {
	for _, tc := range []struct {
		name   string
		extra  url.Values
		errSub string
	}{
		{"imagem simples", nil, ""},
		{"imagem com registro e digest", url.Values{"image": {"ghcr.io/dono/app@sha256:" + strings.Repeat("a", 64)}}, ""},
		{"sem imagem", url.Values{"image": {""}}, "informe a imagem"},
		{"imagem inválida", url.Values{"image": {"nginx; rm -rf /"}}, "imagem inválida"},
		{"imagem com espaço", url.Values{"image": {"nginx alpine"}}, "imagem inválida"},
		{"namespace reservado de outro app", url.Values{"image": {"brpanel/outro:r1"}}, "reservado"},
		{"namespace reservado com docker.io", url.Values{"image": {"docker.io/brpanel/outro:r1"}}, "reservado"},
		{"capability fora da lista", url.Values{"cap_add": {"SYS_ADMIN"}}, "SYS_ADMIN"},
		{"capability permitida", url.Values{"cap_add": {"NET_RAW", "CAP_SYS_NICE"}}, ""},
		{"origem compose sem repositório nem arquivo colado", url.Values{"docker_source": {"compose"}}, "repositório"},
		{"origem compose com arquivo colado", url.Values{"docker_source": {"compose"}, "compose_inline": {"services: {}"}, "domain": {"app.example.com"}}, ""},
		{"compose com autoscale", url.Values{"docker_source": {"compose"}, "compose_inline": {"services: {}"}, "autoscale": {"on"}}, "autoscale"},
		{"compose com caminho hostil", url.Values{"docker_source": {"compose"}, "compose_file": {"../../etc/passwd"}, "repo": {"https://github.com/a/b.git"}}, `".."`},
		{"compose com serviço hostil", url.Values{"docker_source": {"compose"}, "compose_inline": {"x"}, "compose_service": {"a;b"}}, "serviço"},
		{"compose com porta texto", url.Values{"docker_source": {"compose"}, "compose_inline": {"x"}, "compose_port": {"abc"}}, "número"},
		{"compose com arquivo enorme", url.Values{"docker_source": {"compose"}, "compose_inline": {strings.Repeat("a", 300<<10)}}, "KB"},
		{"origem dockerfile sem repositório nem Dockerfile colado", url.Values{"docker_source": {"dockerfile"}}, "repositório"},
		{"origem inexistente", url.Values{"docker_source": {"zip"}}, "origem do Docker inválida"},
		{"comando com pipe sem aspas", url.Values{"docker_cmd": {"echo a | cat"}}, "não é interpretado"},
		{"comando com sh -c", url.Values{"docker_cmd": {"sh -c 'echo a | cat'"}}, ""},
		{"estratégia inválida", url.Values{"strategy": {"canary"}}, "estratégia"},
		{"proteção inválida", url.Values{"hardening": {"none"}}, "proteção"},
		{"usuário hostil", url.Values{"docker_user": {"$(id)"}}, "usuário"},
		{"caminho de saúde hostil", url.Values{"health_path": {"/a b"}}, "saúde"},
		{"porta do contêiner texto", url.Values{"container_port": {"abc"}}, "número"},
		{"porta do contêiner enorme", url.Values{"container_port": {"70000"}}, "porta do contêiner"},
		{"sem domínio e bluegreen com porta", url.Values{"domain": {""}, "container_port": {"80"}}, "estratégia recreate"},
		{"sem domínio com recreate", url.Values{"domain": {""}, "container_port": {"80"}, "strategy": {"recreate"}}, ""},
		{"worker sem domínio", url.Values{"domain": {""}}, ""},
		{"runtime desconhecido", url.Values{"runtime": {"podman"}}, "runtime inválido"},
		{"deploy automático sem GitHub", url.Values{"auto_deploy": {"on"}}, "GitHub"},
	} {
		a, err := parse(t, dockerForm(tc.extra), nil)
		if tc.errSub == "" {
			if err != nil {
				t.Errorf("%s: %v", tc.name, err)
			}
			continue
		}
		if err == nil || !strings.Contains(err.Error(), tc.errSub) {
			t.Errorf("%s: err = %v, quero %q (app %+v)", tc.name, err, tc.errSub, a.Docker)
		}
	}
}

func TestAppFromFormDockerFields(t *testing.T) {
	a, err := parse(t, dockerForm(url.Values{
		"container_port": {"8080"}, "docker_cmd": {"node server.js"}, "docker_user": {"1000:1000"}, "health_path": {"/up"},
		"health_any": {"on"}, "read_only": {"on"}, "cap_add": {"CAP_NET_RAW"}, "strategy": {"bluegreen"}, "replicas": {"2"},
		"build_cmd": {"ignorado"}, "repo": {""},
	}), nil)
	if err != nil {
		t.Fatal(err)
	}
	d := a.Docker
	if !a.IsDocker() || d.Source != "image" || d.Image != "nginx:1.27" || d.ContainerPort != 8080 || d.Command != "node server.js" || d.User != "1000:1000" ||
		d.HealthPath != "/up" || !d.HealthAny || !d.ReadOnly || len(d.CapAdd) != 1 || d.CapAdd[0] != "NET_RAW" || d.Strategy != "" {
		t.Errorf("spec = %+v", d)
	}
	if d.Stride != 2 || a.Slots() != 4 {
		t.Errorf("a reserva é fixada na criação: stride %d, slots %d", d.Stride, a.Slots())
	}
	if a.BuildCmd != "" || a.StartCmd != "" || a.RootDir != "" {
		t.Errorf("campos nativos não valem para contêiner: %+v", a)
	}
}

func TestAppFromFormEditKeepsRuntimeAndUnpostedFields(t *testing.T) {
	old := store.App{Name: "web", Runtime: store.RuntimeDocker, Replicas: 1, Domain: "app.example.com", Port: 3100,
		Docker: store.DockerSpec{Source: "image", Image: "nginx:1.27", ContainerPort: 80, Keep: 9, StopTimeout: 45, PidsLimit: 99,
			Platform: "linux/arm64", BuildSecrets: []string{"X"}, Stride: 3, HealthPath: "/old", CapAdd: []string{"NET_RAW"}}}
	// A posted runtime is ignored; the form posts only some of the fields.
	a, err := parse(t, url.Values{"runtime": {""}, "docker_form": {"1"}, "image": {"nginx:1.28"}, "domain": {"app.example.com"}, "replicas": {"2"},
		"container_port": {"80"}, "health_path": {"/new"}, "port": {"3100"}}, &old)
	if err != nil {
		t.Fatal(err)
	}
	if a.Runtime != store.RuntimeDocker {
		t.Error("o runtime não muda na edição")
	}
	d := a.Docker
	if d.Image != "nginx:1.28" || d.HealthPath != "/new" {
		t.Errorf("o que veio no formulário vale: %+v", d)
	}
	if d.Keep != 9 || d.StopTimeout != 45 || d.PidsLimit != 99 || d.Platform != "linux/arm64" || len(d.BuildSecrets) != 1 {
		t.Errorf("o que não é campo do formulário sobrevive: %+v", d)
	}
	if d.Stride != 3 {
		t.Errorf("o stride só cresce: %d", d.Stride)
	}
	if len(d.CapAdd) != 0 {
		t.Errorf("o formulário do navegador sem a caixa marcada desliga a capability: %v", d.CapAdd)
	}

	// The CLI posts only the flags it was given (no docker_form): everything else stays.
	a, err = parse(t, url.Values{"domain": {"app.example.com"}, "replicas": {"5"}, "image": {"nginx:1.29"}}, &old)
	if err != nil {
		t.Fatal(err)
	}
	if a.Docker.Image != "nginx:1.29" || a.Docker.HealthPath != "/old" || len(a.Docker.CapAdd) != 1 || a.Docker.Stride != 5 {
		t.Errorf("edição parcial: %+v", a.Docker)
	}

	// A systemd app is never turned into a docker one by posting a runtime.
	sys := store.App{Name: "web", Repo: "https://github.com/o/r.git", Replicas: 1}
	a, err = parse(t, url.Values{"runtime": {"docker"}, "repo": {"https://github.com/o/r.git"}, "branch": {"main"}}, &sys)
	if err != nil || a.IsDocker() {
		t.Errorf("app systemd continua systemd: err=%v runtime=%q", err, a.Runtime)
	}
}

func TestAppFromFormSystemdUnchangedByDockerCode(t *testing.T) {
	a, err := parse(t, url.Values{"repo": {"https://github.com/o/r.git"}, "branch": {"main"}, "image": {"nginx"}}, nil)
	if err != nil || a.IsDocker() || a.Docker.Image != "" || a.Repo == "" {
		t.Errorf("err=%v app=%+v", err, a)
	}
	if _, err := parse(t, url.Values{"branch": {"main"}}, nil); err == nil {
		t.Error("sem repositório continua inválido para apps nativos")
	}
}

func TestValidateDockerMount(t *testing.T) {
	data := t.TempDir()
	for _, tc := range []struct {
		name string
		m    store.Mount
		ok   bool
	}{
		{"volume absoluto", store.Mount{Name: "dados", Kind: store.MountVolume, Target: "/var/lib/dados"}, true},
		{"alvo em /etc é legítimo no contêiner", store.Mount{Name: "conf", Kind: store.MountFile, Target: "/etc/nginx/conf.d/default.conf", Content: "x"}, true},
		{"alvo relativo", store.Mount{Name: "dados", Kind: store.MountVolume, Target: "storage/uploads"}, false},
		{"alvo no socket", store.Mount{Name: "sock", Kind: store.MountVolume, Target: "/var/run/docker.sock"}, false},
		{"alvo com ..", store.Mount{Name: "dados", Kind: store.MountVolume, Target: "/a/../etc"}, false},
		{"origem docker.sock", store.Mount{Name: "sock", Kind: store.MountBind, Source: "/var/run/docker.sock", Target: "/s"}, false},
		{"origem /etc", store.Mount{Name: "etc", Kind: store.MountBind, Source: "/etc", Target: "/e"}, false},
		{"origem relativa", store.Mount{Name: "rel", Kind: store.MountBind, Source: "dados", Target: "/e"}, false},
		{"origem na pasta de dados do painel", store.Mount{Name: "dd", Kind: store.MountBind, Source: data, Target: "/e"}, false},
		{"origem ok", store.Mount{Name: "srv", Kind: store.MountBind, Source: t.TempDir(), Target: "/srv/dados"}, true},
		{"nome ruim", store.Mount{Name: "A B", Kind: store.MountVolume, Target: "/d"}, false},
		{"tipo ruim", store.Mount{Name: "x", Kind: "tmpfs", Target: "/d"}, false},
	} {
		err := validateDockerMount(tc.m, data)
		if tc.ok != (err == nil) {
			t.Errorf("%s: err = %v", tc.name, err)
		}
	}
}

func TestNameFromImage(t *testing.T) {
	for in, want := range map[string]string{"nginx:1.27": "nginx", "ghcr.io/dono/meu-app:v1": "meu-app", "quay.io/a/B_c@sha256:abc": "b-c", "x": "x"} {
		if got := nameFromImage(in); got != want {
			t.Errorf("%q -> %q, quero %q", in, got, want)
		}
	}
}

func dockerfileForm(extra url.Values) url.Values {
	v := url.Values{"runtime": {"docker"}, "docker_form": {"1"}, "docker_source": {"dockerfile"}, "repo": {"https://github.com/exemplo/api.git"},
		"domain": {"app.example.com"}, "replicas": {"1"}, "env": {"NPM_TOKEN=abc12345\nOUTRA=1"}}
	for k, e := range extra {
		v[k] = e
	}
	return v
}

func TestAppFromFormDockerfileSource(t *testing.T) {
	a, err := parse(t, dockerfileForm(url.Values{
		"dockerfile": {"docker/Dockerfile.prod"}, "docker_context": {"docker"}, "docker_target": {"runtime"}, "docker_platform": {"linux/arm64"},
		"build_args": {"NODE_ENV=production\r\n# comentário\r\nREGIAO=sa"}, "build_secrets": {"NPM_TOKEN, NPM_TOKEN"}, "docker_pull": {"on"},
	}), nil)
	if err != nil {
		t.Fatal(err)
	}
	d := a.Docker
	if d.Source != "dockerfile" || d.Dockerfile != "docker/Dockerfile.prod" || d.Context != "docker" || d.Target != "runtime" || d.Platform != "linux/arm64" ||
		!d.Pull || len(d.BuildSecrets) != 1 || d.BuildSecrets[0] != "NPM_TOKEN" || strings.Contains(d.BuildArgs, "\r") {
		t.Errorf("spec = %+v", d)
	}
	// Inline Dockerfile: no repository needed, its own empty context.
	inline, err := parse(t, dockerfileForm(url.Values{"repo": {""}, "dockerfile_inline": {"FROM mirror.gcr.io/library/alpine:3.20\r\nCMD [\"true\"]"}, "dockerfile": {"x/Dockerfile"}}), nil)
	if err != nil || inline.Docker.DockerfileInline == "" || inline.Docker.Dockerfile != "" || inline.Docker.NeedsRepo() {
		t.Errorf("inline: %v %+v", err, inline.Docker)
	}
}

func TestAppFromFormDockerfileRejects(t *testing.T) {
	for name, tc := range map[string]struct {
		extra url.Values
		sub   string
	}{
		"dockerfile absoluto":         {url.Values{"dockerfile": {"/etc/passwd"}}, "relativo"},
		"dockerfile com ..":           {url.Values{"dockerfile": {"../../etc/passwd"}}, ".."},
		"dockerfile começa com hífen": {url.Values{"dockerfile": {"-f"}}, "Dockerfile"},
		"contexto com ..":             {url.Values{"docker_context": {"../fora"}}, ".."},
		"contexto absoluto":           {url.Values{"docker_context": {"/"}}, "relativo"},
		"target hostil":               {url.Values{"docker_target": {"a; rm -rf /"}}, "target"},
		"plataforma hostil":           {url.Values{"docker_platform": {"linux/amd64 --privileged"}}, "plataforma"},
		"build arg com segredo":       {url.Values{"build_args": {"API_TOKEN=abc"}}, "segredo"},
		"build arg sem igual":         {url.Values{"build_args": {"SOZINHA"}}, "CHAVE=valor"},
		"segredo que não existe":      {url.Values{"build_secrets": {"NAO_EXISTE"}}, "não existe"},
		"segredo com nome hostil":     {url.Values{"build_secrets": {"A$(id)"}}, "variável"},
		"dockerfile colado enorme":    {url.Values{"repo": {""}, "dockerfile_inline": {strings.Repeat("a", 70<<10)}}, "passa de"},
	} {
		if _, err := parse(t, dockerfileForm(tc.extra), nil); err == nil || !strings.Contains(err.Error(), tc.sub) {
			t.Errorf("%s: err = %v, quero %q", name, err, tc.sub)
		}
	}
}

func TestAppFromFormAutoSourceKeepsTheProjectFields(t *testing.T) {
	a, err := parse(t, dockerfileForm(url.Values{"docker_source": {"auto"}, "root_dir": {"apps/web"}, "start_cmd": {"node dist/s.js"},
		"build_cmd": {"pnpm i && pnpm build"}, "dockerfile": {"x/Dockerfile"}, "build_args": {"A=1"}, "docker_platform": {"linux/amd64"}}), nil)
	if err != nil {
		t.Fatal(err)
	}
	d := a.Docker
	if d.Source != "auto" || !d.NeedsRepo() || a.RootDir != "apps/web" || a.StartCmd != "node dist/s.js" || a.BuildCmd == "" ||
		d.Dockerfile != "" || d.BuildArgs != "" || d.Platform != "linux/amd64" {
		t.Errorf("app = %+v", a)
	}
	// Without a repository it makes no sense, and the other sources still clear the native fields.
	if _, err := parse(t, dockerfileForm(url.Values{"docker_source": {"auto"}, "repo": {""}}), nil); err == nil {
		t.Error("auto exige repositório")
	}
	b, err := parse(t, dockerfileForm(url.Values{"root_dir": {"apps/web"}, "start_cmd": {"x"}}), nil)
	if err != nil || b.RootDir != "" || b.StartCmd != "" {
		t.Errorf("dockerfile limpa os campos nativos: %v %+v", err, b)
	}
	if _, err := parse(t, dockerfileForm(url.Values{"docker_source": {"auto"}, "docker_platform": {"x;rm"}}), nil); err == nil {
		t.Error("plataforma inválida")
	}
}

func TestAppFromFormComposeForcesOneInstanceAndRecreate(t *testing.T) {
	a, err := parse(t, dockerForm(url.Values{
		"docker_source": {"compose"}, "compose_inline": {"services:\n  web:\n    image: nginx\n"}, "compose_service": {"web"}, "compose_port": {"80"},
		"replicas": {"3"}, "strategy": {"bluegreen"}, "domain": {"app.example.com"}, "image": {"nginx"}, "docker_cmd": {"x"},
	}), nil)
	if err != nil {
		t.Fatal(err)
	}
	sp := a.Docker
	if a.Replicas != 1 || sp.Strategy != store.DockerStrategyRecreate || sp.ComposeService != "web" || sp.ComposePort != 80 ||
		sp.Image != "" || sp.Command != "" || sp.ComposeFile != "" || !strings.Contains(sp.ComposeInline, "nginx") {
		t.Fatalf("spec = %+v replicas %d", sp, a.Replicas)
	}
	// An inline file wins over a repository path.
	a, err = parse(t, dockerForm(url.Values{"docker_source": {"compose"}, "compose_inline": {"x"}, "compose_file": {"deploy/c.yaml"}}), nil)
	if err != nil || a.Docker.ComposeFile != "" {
		t.Fatalf("inline must replace the path: %v %+v", err, a.Docker)
	}
	// An edit keeps what the form did not post.
	old := a
	a, err = parse(t, url.Values{"repo": {""}, "domain": {"app.example.com"}, "compose_port": {"8080"}}, &old)
	if err != nil || a.Docker.ComposePort != 8080 || a.Docker.ComposeInline != "x" {
		t.Fatalf("edit: %v %+v", err, a.Docker)
	}
}

func TestAppFromFormDockerPublish(t *testing.T) {
	for _, tc := range []struct {
		name   string
		extra  url.Values
		errSub string
	}{
		{"loopback", url.Values{"publish": {"2525:25"}}, ""},
		{"udp e tcp", url.Values{"publish": {"3478:3478/udp\n3478:3478"}}, ""},
		{"mundo sem confirmar", url.Values{"publish": {"0.0.0.0:2525:25"}}, "ignora o firewall"},
		{"mundo confirmado", url.Values{"publish": {"0.0.0.0:2525:25"}, "publish_public": {"on"}}, ""},
		{"porta baixa sem confirmar", url.Values{"publish": {"25:25"}}, "1024"},
		{"porta baixa confirmada", url.Values{"publish": {"25:25"}, "publish_low": {"on"}}, ""},
		{"porta do nginx", url.Values{"publish": {"443:443"}, "publish_low": {"on"}}, "Nginx"},
		{"repetida", url.Values{"publish": {"2525:25\n2525:26"}}, "duas vezes"},
		{"lixo", url.Values{"publish": {"abc"}}, "inválida"},
		{"com réplicas", url.Values{"publish": {"2525:25"}, "replicas": {"2"}}, "mais de uma instância"},
		{"com autoscale", url.Values{"publish": {"2525:25"}, "autoscale": {"on"}, "scale_min": {"1"}, "scale_max": {"3"}}, "mais de uma instância"},
	} {
		a, err := parse(t, dockerForm(tc.extra), nil)
		if tc.errSub == "" {
			if err != nil {
				t.Errorf("%s: %v", tc.name, err)
			} else if a.Docker.Strategy != store.DockerStrategyRecreate || len(a.Docker.Publish) == 0 {
				t.Errorf("%s: a estratégia devia virar recreate: %+v", tc.name, a.Docker)
			}
			continue
		}
		if err == nil || !strings.Contains(err.Error(), tc.errSub) {
			t.Errorf("%s: err = %v, quero %q", tc.name, err, tc.errSub)
		}
	}
}

func TestPublishEditKeepsAndConfirms(t *testing.T) {
	old := store.App{Name: "web", Runtime: store.RuntimeDocker, Replicas: 1, Domain: "app.example.com", Port: 3100,
		Docker: store.DockerSpec{Source: "image", Image: "nginx:1.27", ContainerPort: 80, Strategy: "recreate",
			Publish: []store.PublishedPort{{Host: 2525, Container: 25, Proto: "tcp", HostIP: "0.0.0.0"}}}}
	// An entry saved before stays valid without the confirmation (editing something else).
	a, err := parse(t, url.Values{"docker_form": {"1"}, "image": {"nginx:1.28"}, "domain": {"app.example.com"}, "replicas": {"1"},
		"container_port": {"80"}, "publish": {"0.0.0.0:2525:25"}}, &old)
	if err != nil || len(a.Docker.Publish) != 1 || !a.Docker.Publish[0].Public() {
		t.Fatalf("%v %+v", err, a.Docker.Publish)
	}
	// A new public entry asks.
	if _, err := parse(t, url.Values{"docker_form": {"1"}, "image": {"nginx:1.28"}, "domain": {"app.example.com"}, "replicas": {"1"},
		"container_port": {"80"}, "publish": {"0.0.0.0:2525:25\n0.0.0.0:2526:26"}}, &old); err == nil {
		t.Error("nova porta pública aceita sem confirmação")
	}
	// A CLI edit without the field keeps the list; an empty one clears it.
	a, err = parse(t, url.Values{"image": {"nginx:1.28"}, "domain": {"app.example.com"}, "replicas": {"1"}, "container_port": {"80"}}, &old)
	if err != nil || len(a.Docker.Publish) != 1 {
		t.Fatalf("lista perdida: %v %+v", err, a.Docker.Publish)
	}
	a, err = parse(t, url.Values{"image": {"nginx:1.28"}, "domain": {"app.example.com"}, "replicas": {"1"}, "container_port": {"80"}, "publish": {""}}, &old)
	if err != nil || len(a.Docker.Publish) != 0 {
		t.Fatalf("lista não limpa: %v %+v", err, a.Docker.Publish)
	}
}
