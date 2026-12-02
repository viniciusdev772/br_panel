package deploy

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/viniciusdev772/br_panel/internal/docker/dockertest"
	"github.com/viniciusdev772/br_panel/internal/settings"
	"github.com/viniciusdev772/br_panel/internal/store"
)

func autoApp(repo string) store.App {
	return store.App{Name: "web", Repo: repo, Branch: "main", Port: 3100, Domain: "web.example.com",
		Docker: store.DockerSpec{Source: "auto"}}
}

func TestAutoSourceGeneratesDockerfileAndBuildsIt(t *testing.T) {
	hasGit(t)
	r := newBuildRig(t)
	repo := gitRepo(t, map[string]string{
		"package.json":      `{"name":"api","scripts":{"build":"tsc","start":"node dist/index.js"}}`,
		"package-lock.json": "{}"}, nil)
	r.srv.AddImage("brpanel/web:r1", dockertest.ImageSpec{ExposedPorts: []string{"3000/tcp"}})
	base := r.d.Settings
	r.d.Settings = func() settings.Settings { s := base(); s.DockerImagePrefix = "mirror.gcr.io/library/"; return s }
	createAuto(t, r, autoApp(repo))
	log, err := r.deploy(t, "web")
	if err != nil {
		t.Fatalf("deploy: %v\n%s", err, log)
	}
	src := r.d.Paths.SrcDir("web")
	df, err := os.ReadFile(filepath.Join(src, "Dockerfile.brpanel"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(df), "FROM mirror.gcr.io/library/node:22-slim") || !strings.Contains(string(df), "npm ci") {
		t.Errorf("Dockerfile gerado:\n%s", df)
	}
	if ig, err := os.ReadFile(filepath.Join(src, "Dockerfile.brpanel.dockerignore")); err != nil || !strings.Contains(string(ig), "node_modules") {
		t.Errorf("dockerignore padrão: %v %s", err, ig)
	}
	argvs, _ := r.builds(t)
	if len(argvs) != 1 || !strings.Contains(strings.Join(argvs[0], " "), "-f "+filepath.Join(src, "Dockerfile.brpanel")) {
		t.Fatalf("argv = %v", argvs)
	}
	if !strings.Contains(log, "Dockerfile gerado para: Node.js (npm)") {
		t.Errorf("log:\n%s", log)
	}
	a, _ := r.st.Get("web")
	if a.Docker.ContainerPort != 3000 || a.Kind != "Node.js (npm)" || a.StartCmd != "" || a.BuildCmd != "" {
		t.Errorf("porta/kind/comandos salvos: %d %q %q %q", a.Docker.ContainerPort, a.Kind, a.StartCmd, a.BuildCmd)
	}
}

func TestAutoSourceKeepsTheRepositoryDockerignore(t *testing.T) {
	hasGit(t)
	r := newBuildRig(t)
	repo := gitRepo(t, map[string]string{"index.html": "oi", ".dockerignore": "secret\n"}, nil)
	r.srv.AddImage("brpanel/web:r1", dockertest.ImageSpec{ExposedPorts: []string{"8080/tcp"}})
	createAuto(t, r, autoApp(repo))
	if log, err := r.deploy(t, "web"); err != nil {
		t.Fatalf("%v\n%s", err, log)
	}
	if _, err := os.Stat(filepath.Join(r.d.Paths.SrcDir("web"), "Dockerfile.brpanel.dockerignore")); err == nil {
		t.Error("o .dockerignore do repositório vale; o padrão não pode ser criado")
	}
	if a, _ := r.st.Get("web"); a.Docker.ContainerPort != 8080 || a.Kind != "Site estático" {
		t.Errorf("app = %+v", a)
	}
}

func TestAutoSourceMonorepoBuildsFromTheRepositoryRoot(t *testing.T) {
	hasGit(t)
	r := newBuildRig(t)
	repo := gitRepo(t, map[string]string{
		"package.json": `{"private":true}`, "pnpm-lock.yaml": "",
		"apps/web/package.json": `{"name":"@acme/web","scripts":{"build":"tsc","start":"node dist/s.js"}}`}, nil)
	r.srv.AddImage("brpanel/web:r1", dockertest.ImageSpec{ExposedPorts: []string{"3000/tcp"}})
	a := autoApp(repo)
	a.RootDir = "apps/web"
	createAuto(t, r, a)
	if log, err := r.deploy(t, "web"); err != nil {
		t.Fatalf("%v\n%s", err, log)
	}
	src := r.d.Paths.SrcDir("web")
	df, err := os.ReadFile(filepath.Join(src, "Dockerfile.brpanel"))
	if err != nil || !strings.Contains(string(df), "WORKDIR /app/apps/web") {
		t.Fatalf("Dockerfile: %v\n%s", err, df)
	}
	if _, err := os.Stat(filepath.Join(src, "apps", "web", "Dockerfile.brpanel")); err == nil {
		t.Error("com RootDir o contexto é a raiz do repositório")
	}
}

func TestAutoSourceRefusesSymlinkedProjectFiles(t *testing.T) {
	hasGit(t)
	r := newBuildRig(t)
	host := filepath.Join(t.TempDir(), "host.json")
	if err := os.WriteFile(host, []byte(`{"scripts":{"start":"x"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	repo := gitRepo(t, map[string]string{"README.md": "x"}, map[string]string{"package.json": host})
	createAuto(t, r, autoApp(repo))
	log, err := r.deploy(t, "web")
	if err == nil || !strings.Contains(err.Error(), "atalho") {
		t.Fatalf("err = %v\n%s", err, log)
	}
	if argvs, _ := r.builds(t); len(argvs) != 0 {
		t.Error("nenhum build com arquivo de projeto apontando para fora")
	}
}

func TestAutoSourceReplacesAPlantedDockerfileLink(t *testing.T) {
	hasGit(t)
	r := newBuildRig(t)
	host := filepath.Join(t.TempDir(), "host.txt")
	if err := os.WriteFile(host, []byte("INTACTO"), 0o600); err != nil {
		t.Fatal(err)
	}
	repo := gitRepo(t, map[string]string{"index.html": "x"}, map[string]string{"Dockerfile.brpanel": host})
	r.srv.AddImage("brpanel/web:r1", dockertest.ImageSpec{ExposedPorts: []string{"8080/tcp"}})
	createAuto(t, r, autoApp(repo))
	if log, err := r.deploy(t, "web"); err != nil {
		t.Fatalf("%v\n%s", err, log)
	}
	if b, _ := os.ReadFile(host); string(b) != "INTACTO" {
		t.Errorf("o arquivo do host foi sobrescrito pelo link: %q", b)
	}
}

func TestAutoSourceUnknownProjectExplainsWhatToDo(t *testing.T) {
	hasGit(t)
	r := newBuildRig(t)
	repo := gitRepo(t, map[string]string{"README.md": "x"}, nil)
	createAuto(t, r, autoApp(repo))
	log, err := r.deploy(t, "web")
	if err == nil || !strings.Contains(err.Error(), "Dockerfile") {
		t.Fatalf("err = %v\n%s", err, log)
	}
}

// createAuto stores an auto app with no container port (the rig defaults it to 80).
func createAuto(t *testing.T, r *buildRig, a store.App) {
	t.Helper()
	got := r.create(t, a)
	got.Docker.ContainerPort = 0
	if err := r.st.UpdateConfig(got); err != nil {
		t.Fatal(err)
	}
}

func TestDetectRepoReportsDockerfileAndComposeFiles(t *testing.T) {
	hasGit(t)
	d, _ := mountDeployer(t)
	d.gitProtocols = "file:https:ssh"
	if err := os.MkdirAll(filepath.Join(d.DataDir, "tmp"), 0o755); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "x")
	if err := os.WriteFile(outside, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name         string
		files, links map[string]string
		dockerfile   string
		compose      string
	}{
		{"só Dockerfile", map[string]string{"package.json": `{}`, "Dockerfile": "FROM x"}, nil, "Dockerfile", ""},
		{"compose", map[string]string{"package.json": `{}`, "docker-compose.yml": "services: {}"}, nil, "", "docker-compose.yml"},
		{"nada", map[string]string{"package.json": `{}`}, nil, "", ""},
		{"atalho não conta", map[string]string{"package.json": `{}`}, map[string]string{"Dockerfile": outside}, "", ""},
	} {
		repo := gitRepo(t, c.files, c.links)
		res, err := d.DetectRepo(context.Background(), repo, "main", "")
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if res.Dockerfile != c.dockerfile || res.Compose != c.compose {
			t.Errorf("%s: Dockerfile=%q Compose=%q", c.name, res.Dockerfile, res.Compose)
		}
	}
}
