package deploy

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/viniciusdev772/br_panel/internal/node"
	"github.com/viniciusdev772/br_panel/internal/store"
)

func needGit(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("precisa do git")
	}
}

func deployLog(d *Deployer, name string) string {
	b, _ := os.ReadFile(d.Paths.LogFile(name))
	return string(b)
}

func execsText(o *otherServer) string {
	o.mu.Lock()
	defer o.mu.Unlock()
	var l []string
	for _, c := range o.execs {
		l = append(l, c.Name+" "+strings.Join(c.Args, " "))
	}
	return strings.Join(l, "\n")
}

func commitAll(t *testing.T, repo, msg string) {
	t.Helper()
	for _, args := range [][]string{{"add", "-A"}, {"-c", "user.email=t@example.com", "-c", "user.name=t", "commit", "-q", "-m", msg}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
}

// A template made of files is written by the agent in place of the clone, its programs are
// installed on that server when missing (Node.js by the pinned nvm installer), and the build runs
// there with that server's own shared cache.
func TestRemoteFilesTemplate(t *testing.T) {
	needGit(t)
	d, st, srv2, here := remoteDeployer(t)
	srv2.have = map[string]bool{"git": true}
	a := store.App{Name: "n8n", Repo: "template:n8n", Branch: "main", BuildCmd: "echo construido > built.txt", StartCmd: "echo rodando",
		Port: 3100, Replicas: 1, Node: "srv2", Env: "TPL_VERSION=2.45.7"}
	if err := st.Create(a); err != nil {
		t.Fatal(err)
	}
	if !d.Start("n8n", "teste") {
		t.Fatal("Start")
	}
	waitDeployed(t, d, "n8n")
	log := deployLog(d, "n8n")
	if got, _ := st.Get("n8n"); got.Status != store.StatusDeployed {
		t.Fatalf("status %s:\n%s", got.Status, log)
	}
	pkg, err := os.ReadFile(filepath.Join(d.Paths.SrcDir("n8n"), "package.json"))
	if err != nil || !strings.Contains(string(pkg), "n8n-instance") {
		t.Fatalf("os arquivos do template deveriam ter sido gravados no servidor: %v\n%s", err, log)
	}
	if _, err := os.Stat(filepath.Join(d.Paths.SrcDir("n8n"), "built.txt")); err != nil {
		t.Errorf("o build deveria ter rodado: %v\n%s", err, log)
	}
	if strings.Contains(execsText(srv2), "git clone") {
		t.Errorf("um template de arquivos não clona nada:\n%s", execsText(srv2))
	}
	if len(srv2.runtimes) != 1 || srv2.runtimes[0].Name != node.RuntimeNode || srv2.runtimes[0].User != "brapp" ||
		srv2.runtimes[0].DataDir != d.Paths.Data || srv2.runtimes[0].Version == "" {
		t.Errorf("o Node.js deveria ter sido instalado no servidor: %+v\n%s", srv2.runtimes, log)
	}
	if !strings.Contains(log, "Node.js ausente no servidor srv2") {
		t.Errorf("o log deveria contar a instalação:\n%s", log)
	}
	if fi, err := os.Stat(filepath.Join(d.Paths.Data, "cache", "npm")); err != nil || !fi.IsDir() {
		t.Errorf("o cache de build deveria existir no servidor: %v", err)
	}
	var build node.Cmd
	for _, c := range srv2.execs {
		if len(c.Args) == 2 && c.Args[1] == a.BuildCmd {
			build = c
		}
	}
	if !strings.Contains(strings.Join(build.Env, "\n"), "npm_config_cache="+filepath.Join(d.Paths.Data, "cache", "npm")) {
		t.Errorf("o build remoto deveria usar o cache do servidor: %v", build.Env)
	}
	if len(here.calls) != 0 || len(here.files) != 0 {
		t.Errorf("o servidor do painel não deveria ser tocado: %v %v", here.calls, here.files)
	}
}

// Programs outside the closed list of runtimes are never installed: the deploy says what is missing.
func TestRemoteTemplateMissingProgramIsReported(t *testing.T) {
	needGit(t)
	d, st, srv2, _ := remoteDeployer(t)
	srv2.have = map[string]bool{"node": true, "npm": true} // no curl, no git: gitea needs both
	a := store.App{Name: "gitea", Repo: "template:gitea", Branch: "main", BuildCmd: "true", StartCmd: "echo rodando", Port: 3110, Replicas: 1, Node: "srv2"}
	if err := st.Create(a); err != nil {
		t.Fatal(err)
	}
	d.Start("gitea", "teste")
	waitDeployed(t, d, "gitea")
	log := deployLog(d, "gitea")
	if !strings.Contains(log, "faltam programas no servidor srv2: curl, git") {
		t.Errorf("deveria listar o que falta:\n%s", log)
	}
	if len(srv2.runtimes) != 0 {
		t.Errorf("curl e git não fazem parte da lista de runtimes: %+v", srv2.runtimes)
	}
}

// A template based on a Git repository clones the version as the branch, there.
func TestRemoteGitTemplate(t *testing.T) {
	needGit(t)
	d, st, srv2, _ := remoteDeployer(t)
	srv2.have = map[string]bool{"node": true, "npm": true, "git": true}
	repo := gitRepo(t, map[string]string{"package.json": `{"name":"kuma"}`}, nil)
	const url = "https://github.com/louislam/uptime-kuma.git"
	srv2.rewrite = map[string]string{url: repo}
	a := store.App{Name: "kuma", Repo: url, Branch: "main", BuildCmd: "echo ok > built.txt", StartCmd: "echo rodando", Port: 3120, Replicas: 1, Node: "srv2"}
	if err := st.Create(a); err != nil {
		t.Fatal(err)
	}
	d.Start("kuma", "teste")
	waitDeployed(t, d, "kuma")
	if got, _ := st.Get("kuma"); got.Status != store.StatusDeployed {
		t.Fatalf("status %s:\n%s", got.Status, deployLog(d, "kuma"))
	}
	if !strings.Contains(execsText(srv2), "git clone --depth 1 --branch main -- "+url) {
		t.Errorf("deveria clonar o repositório do template no servidor:\n%s", execsText(srv2))
	}
	if _, err := os.Stat(filepath.Join(d.Paths.SrcDir("kuma"), "built.txt")); err != nil {
		t.Error("o build deveria ter rodado no servidor")
	}
}

// $TPL_VERSION goes into a shell command: a value the install form would refuse is refused here.
func TestRemoteTemplateVersionIsValidated(t *testing.T) {
	needGit(t)
	d, st, srv2, _ := remoteDeployer(t)
	srv2.have = map[string]bool{"node": true, "npm": true}
	a := store.App{Name: "n8n", Repo: "template:n8n", Branch: "main", BuildCmd: "true", StartCmd: "echo rodando", Port: 3130, Replicas: 1, Node: "srv2",
		Env: "TPL_VERSION=1; touch /tmp/pwned"}
	if err := st.Create(a); err != nil {
		t.Fatal(err)
	}
	d.Start("n8n", "teste")
	waitDeployed(t, d, "n8n")
	if !strings.Contains(deployLog(d, "n8n"), "versão do template inválida") {
		t.Errorf("a versão maliciosa deveria ser recusada:\n%s", deployLog(d, "n8n"))
	}
	if strings.Contains(execsText(srv2), "touch") {
		t.Error("nada deveria ter rodado")
	}
}

// With the lockfile unchanged the second deploy skips the install step on the server; a changed
// lockfile installs again, and a clean deploy forgets the fingerprint.
func TestRemoteDepsCacheSkipsInstall(t *testing.T) {
	needGit(t)
	bin, counter := t.TempDir(), filepath.Join(t.TempDir(), "npm-calls")
	fake := "#!/bin/sh\nmkdir -p node_modules\necho \"$@\" >> " + counter + "\n"
	if err := os.WriteFile(filepath.Join(bin, "npm"), []byte(fake), 0o755); err != nil {
		t.Fatal(err)
	}

	d, st, srv2, _ := remoteDeployer(t)
	srv2.have = map[string]bool{"node": true, "npm": true}
	srv2.pathFirst = bin
	repo := gitRepo(t, map[string]string{
		"package.json": `{"name":"x"}`, "package-lock.json": `{"lockfileVersion":3}`,
		"brpanel.json": `{"build":"npm ci && echo pronto >> built.log","start":"echo rodando"}`,
	}, nil)
	if err := st.Create(store.App{Name: "api", Repo: repo, Branch: "main", Replicas: 1, Node: "srv2"}); err != nil {
		t.Fatal(err)
	}
	calls := func() int {
		b, _ := os.ReadFile(counter)
		return strings.Count(string(b), "ci")
	}
	deploy := func(clean bool) string {
		t.Helper()
		var ok bool
		if clean {
			ok = d.StartClean("api", "teste")
		} else {
			ok = d.Start("api", "teste")
		}
		if !ok {
			t.Fatal("Start")
		}
		waitDeployed(t, d, "api")
		if a, _ := st.Get("api"); a.Status != store.StatusDeployed {
			t.Fatalf("status %s:\n%s", a.Status, deployLog(d, "api"))
		}
		return deployLog(d, "api")
	}
	deploy(false)
	if calls() != 1 {
		t.Fatalf("o primeiro deploy instala: %d", calls())
	}
	if b, _ := os.ReadFile(d.depsFile("api")); len(strings.TrimSpace(string(b))) != 64 {
		t.Fatalf("o fingerprint deveria ficar no servidor da app: %q", b)
	}
	log := deploy(false)
	if calls() != 1 || !strings.Contains(log, "dependências iguais às do último deploy: pulando \"npm ci\"") {
		t.Fatalf("o segundo deploy deveria pular o npm ci (%d chamadas):\n%s", calls(), log)
	}
	if b, _ := os.ReadFile(filepath.Join(d.Paths.SrcDir("api"), "built.log")); strings.Count(string(b), "pronto") != 2 {
		t.Errorf("o resto do build deveria rodar nos dois deploys: %q", b)
	}
	// A changed lockfile installs again.
	if err := os.WriteFile(filepath.Join(repo, "package-lock.json"), []byte(`{"lockfileVersion":3,"x":1}`), 0o644); err != nil {
		t.Fatal(err)
	}
	commitAll(t, repo, "lock")
	deploy(false)
	if calls() != 2 {
		t.Fatalf("lockfile novo deveria instalar de novo: %d", calls())
	}
	deploy(true)
	if calls() != 3 {
		t.Fatalf("um deploy limpo instala de novo: %d", calls())
	}
}

// The cache of every other server is read, pruned and cleared through its agent, one answer per
// server, and a server that does not answer is reported without stopping the others.
func TestRemoteCaches(t *testing.T) {
	d, st, _, _ := remoteDeployer(t)
	_ = st.AddNode(store.Node{Name: "srv9", CertFP: "fp9", Created: time.Now(), LastSeen: time.Now()})
	cache := filepath.Join(d.Paths.Data, "cache", "npm")
	if err := os.MkdirAll(cache, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cache, "pacote"), make([]byte, 2048), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	by := func(l []ServerCache) map[string]ServerCache {
		m := map[string]ServerCache{}
		for _, s := range l {
			m[s.Node] = s
		}
		return m
	}
	got := by(d.RemoteCaches(ctx, node.CacheInfo, 0))
	if got["srv2"].Total != 2048 || got["srv2"].Err != "" {
		t.Fatalf("tamanho no servidor: %+v", got["srv2"])
	}
	if got["srv9"].Err == "" {
		t.Errorf("o servidor sem contato deveria dizer o motivo: %+v", got["srv9"])
	}
	if p := by(d.RemoteCaches(ctx, node.CachePrune, 30))["srv2"]; p.Files != 0 || p.Total != 2048 {
		t.Errorf("nada tem 30 dias de idade: %+v", p)
	}
	if c := by(d.RemoteCaches(ctx, node.CacheClear, 0))["srv2"]; c.Freed != 2048 || c.Total != 0 {
		t.Errorf("limpar tudo: %+v", c)
	}
}

// Moving a template app: the new server gets the files and the build, the old one is cleaned.
func TestMoveTemplateApp(t *testing.T) {
	d, st, seq := moveDeployer(t)
	a := store.App{Name: "tpl", Repo: "template:n8n", Branch: "main", BuildCmd: "echo ok > built.txt", StartCmd: "echo rodando", Port: 3140, Replicas: 1, Node: "srv2"}
	if err := st.Create(a); err != nil {
		t.Fatal(err)
	}
	d.Start("tpl", "teste")
	waitDeployed(t, d, "tpl")
	if got, _ := st.Get("tpl"); got.Status != store.StatusDeployed {
		t.Fatalf("status %s:\n%s", got.Status, deployLog(d, "tpl"))
	}
	if err := d.CheckMove(a, "srv3"); err != nil {
		t.Fatalf("um modelo sem pasta guardada deveria poder mudar de servidor: %v", err)
	}
	done := make(chan error, 1)
	if err := d.Move("tpl", "srv3", func(err error) { done <- err }); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("mudança: %v\n%s", err, deployLog(d, "tpl"))
		}
	case <-time.After(30 * time.Second):
		t.Fatalf("a mudança não terminou:\n%s", deployLog(d, "tpl"))
	}
	got, _ := st.Get("tpl")
	if got.Node != "srv3" || got.Status != store.StatusDeployed {
		t.Fatalf("depois da mudança: %+v", got)
	}
	text := seq.text()
	if !strings.Contains(text, "srv3 systemctl restart brpanel-tpl.service") || !strings.Contains(text, "srv2 removeall "+d.Paths.AppDir("tpl")) {
		t.Errorf("o servidor novo sobe e o antigo é limpo:\n%s", text)
	}
	if _, err := os.Stat(filepath.Join(d.Paths.SrcDir("tpl"), "package.json")); err != nil {
		t.Errorf("os arquivos do template deveriam estar no servidor novo: %v", err)
	}
}
