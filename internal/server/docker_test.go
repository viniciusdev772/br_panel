package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/viniciusdev772/br_panel/internal/cli"
	"github.com/viniciusdev772/br_panel/internal/docker"
	"github.com/viniciusdev772/br_panel/internal/docker/dockertest"
	"github.com/viniciusdev772/br_panel/internal/store"
)

const secretPW = "s3nha-super-secreta-xyz"

// dockerTestServer returns a configured panel whose Docker calls go to a fake daemon and whose
// host actions (install, reload, restart, metadata unit) are recorded instead of run.
func dockerTestServer(t *testing.T) (*Server, http.Handler, *http.Cookie, *dockertest.Server, *[]string) {
	t.Helper()
	s, h := newTestServer(t)
	c := setup(t, s, h, nil)
	fake := dockertest.New(t)
	s.dep.Docker = func() *docker.Client { return fake.Client() }
	var mu sync.Mutex
	calls := &[]string{}
	rec := func(name string) { mu.Lock(); *calls = append(*calls, name); mu.Unlock() }
	s.dk.hasBinary = func() bool { return false }
	s.dk.install = func(ctx context.Context, log io.Writer) error { rec("install"); return nil }
	s.dk.reload = func(ctx context.Context, log io.Writer) error { rec("reload"); return nil }
	s.dk.restart = func(ctx context.Context, log io.Writer) error { rec("restart"); return nil }
	s.dk.metadata = func(ctx context.Context, log io.Writer, dir string, on bool) error {
		rec(map[bool]string{true: "metadata-on", false: "metadata-off"}[on])
		return nil
	}
	return s, h, c, fake, calls
}

func TestDockerRoutesNeedSessionAndCSRF(t *testing.T) {
	s, h, c, _, calls := dockerTestServer(t)
	for _, path := range []string{"/docker/install", "/docker/settings", "/docker/daemon", "/docker/registries", "/docker/registries/1/delete"} {
		if w := do(h, "POST", path, url.Values{}); w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/login" {
			t.Errorf("%s sem sessão: %d %s", path, w.Code, w.Header().Get("Location"))
		}
		if w := do(h, "POST", path, url.Values{}, c); w.Code != http.StatusForbidden {
			t.Errorf("%s sem CSRF: %d", path, w.Code)
		}
		if w := do(h, "GET", path, nil, c); w.Code == http.StatusOK || w.Code == http.StatusSeeOther {
			t.Errorf("GET %s não pode executar nada: %d", path, w.Code)
		}
	}
	for _, path := range []string{"/docker", "/api/docker", "/docker/install/log"} {
		if w := do(h, "GET", path, nil); w.Code != http.StatusSeeOther {
			t.Errorf("GET %s sem sessão: %d", path, w.Code)
		}
	}
	if len(*calls) != 0 || len(s.store.ListRegistries()) != 0 {
		t.Errorf("nada deveria ter rodado: %v", *calls)
	}
}

func TestDockerPageAndAPI(t *testing.T) {
	_, h, c, _, _ := dockerTestServer(t)
	w := do(h, "GET", "/docker", nil, c)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Docker") || !strings.Contains(w.Body.String(), "Registros") {
		t.Fatalf("/docker: %d", w.Code)
	}
	var inf cli.DockerInfo
	if err := json.Unmarshal(do(h, "GET", "/api/docker", nil, c).Body.Bytes(), &inf); err != nil {
		t.Fatal(err)
	}
	if !inf.Installed || !inf.Running || inf.Version != "29.9.3" || inf.StorageDriver == "" {
		t.Errorf("api: %+v", inf)
	}
	for _, w := range inf.Warnings {
		if strings.Contains(w, "anterior ao 28") {
			t.Errorf("aviso indevido: %s", w)
		}
	}
}

func TestDockerAPIWithoutDocker(t *testing.T) {
	s, h, c, _, _ := dockerTestServer(t)
	set := s.settings()
	set.DockerSocket = filepath.Join(t.TempDir(), "nao-existe.sock")
	if err := s.applySettings(set); err != nil {
		t.Fatal(err)
	}
	s.dep.Docker = nil
	s.dep.Docker = docker.Factory(func() string { return s.settings().DockerSocketPath() })
	var inf cli.DockerInfo
	if err := json.Unmarshal(do(h, "GET", "/api/docker", nil, c).Body.Bytes(), &inf); err != nil {
		t.Fatal(err)
	}
	if inf.Installed || inf.Running || len(inf.Warnings) == 0 || !strings.Contains(inf.Warnings[0], "não instalado") {
		t.Errorf("sem Docker: %+v", inf)
	}
	if body := do(h, "GET", "/docker", nil, c).Body.String(); !strings.Contains(body, "Instalar o Docker") {
		t.Error("a página deveria oferecer a instalação")
	}
}

func TestDockerWarnings(t *testing.T) {
	has := func(ws []string, sub string) bool {
		for _, w := range ws {
			if strings.Contains(w, sub) {
				return true
			}
		}
		return false
	}
	ok := cli.DockerInfo{Installed: true, Running: true, Version: "28.3.3", Buildx: "0.20", Compose: "2.30", LiveRestore: true}
	if w := dockerWarnings(ok); len(w) != 0 {
		t.Errorf("tudo certo mas avisou: %v", w)
	}
	old := ok
	old.Version = "27.5.1"
	if !has(dockerWarnings(old), "anterior ao 28") {
		t.Error("Docker < 28 deveria avisar")
	}
	mid := ok
	mid.Version = "28.0.1"
	if !has(dockerWarnings(mid), "28.3.3") {
		t.Error("28.0.x deveria recomendar 28.3.3")
	}
	nb := ok
	nb.Buildx, nb.Compose, nb.LiveRestore = "", "", false
	ws := dockerWarnings(nb)
	if !has(ws, "buildx") || !has(ws, "compose") || !has(ws, "live-restore") {
		t.Errorf("plugins/live-restore: %v", ws)
	}
	if !has(dockerWarnings(cli.DockerInfo{Socket: "/x"}), "não instalado") || !has(dockerWarnings(cli.DockerInfo{Installed: true, Socket: "/x"}), "não responde") {
		t.Error("estados sem Docker")
	}
}

func TestDockerInstallFlow(t *testing.T) {
	s, h, c, _, calls := dockerTestServer(t)
	csrf := csrfOf(t, h, "/docker", c)
	w := do(h, "POST", "/docker/install", url.Values{"csrf": {csrf}}, c)
	if w.Code != http.StatusSeeOther || !strings.Contains(w.Header().Get("Location"), "msg=") {
		t.Fatalf("install: %d %s", w.Code, w.Header().Get("Location"))
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		s.dk.mu.Lock()
		r := s.dk.running
		s.dk.mu.Unlock()
		if !r {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("a instalação não terminou")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := strings.Join(*calls, ","); got != "install,metadata-on" {
		t.Errorf("chamadas: %s", got)
	}
	if b := do(h, "GET", "/docker/install/log", nil, c).Body.String(); !strings.Contains(b, "concluído") {
		t.Errorf("log: %q", b)
	}
}

func TestDockerInstallFailureAndBusy(t *testing.T) {
	s, h, c, _, _ := dockerTestServer(t)
	release := make(chan struct{})
	s.dk.install = func(ctx context.Context, log io.Writer) error { <-release; return errors.New("falhou de propósito") }
	csrf := csrfOf(t, h, "/docker", c)
	do(h, "POST", "/docker/install", url.Values{"csrf": {csrf}}, c)
	w := do(h, "POST", "/docker/install", url.Values{"csrf": {csrf}}, c)
	if !strings.Contains(w.Header().Get("Location"), "em+andamento") {
		t.Errorf("segunda instalação deveria ser recusada: %s", w.Header().Get("Location"))
	}
	close(release)
	deadline := time.Now().Add(5 * time.Second)
	var inf cli.DockerInfo
	for time.Now().Before(deadline) {
		_ = json.Unmarshal(do(h, "GET", "/api/docker?log=1", nil, c).Body.Bytes(), &inf)
		if !inf.Install.Running && inf.Install.Error != "" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if inf.Install.Error != "falhou de propósito" || !strings.Contains(inf.Install.Log, "ERRO") {
		t.Errorf("estado da instalação: %+v", inf.Install)
	}
}

func TestDockerSettings(t *testing.T) {
	s, h, c, _, calls := dockerTestServer(t)
	csrf := csrfOf(t, h, "/docker", c)
	post := func(form url.Values) *httptest.ResponseRecorder {
		form.Set("csrf", csrf)
		return do(h, "POST", "/docker/settings", form, c)
	}
	// A regular file where a socket should be is refused.
	file := filepath.Join(t.TempDir(), "arquivo")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if w := post(url.Values{"docker_socket": {file}}); w.Code != http.StatusUnprocessableEntity {
		t.Errorf("socket inválido: %d", w.Code)
	}
	if w := post(url.Values{"docker_socket": {"relativo.sock"}}); w.Code != http.StatusUnprocessableEntity {
		t.Errorf("socket relativo: %d", w.Code)
	}
	if w := post(url.Values{"docker_keep_releases": {"0"}}); w.Code != http.StatusUnprocessableEntity {
		t.Errorf("faixa: %d", w.Code)
	}
	if s.settings().DockerKeepReleases == "0" {
		t.Error("valor inválido foi salvo")
	}
	w := post(url.Values{"docker_keep_releases": {"7"}, "docker_prune": {"daily"}, "docker_max_builds": {"2"}})
	if w.Code != http.StatusSeeOther {
		t.Fatalf("válido: %d %s", w.Code, w.Body.String())
	}
	set := s.settings()
	if set.DockerKeepReleasesN() != 7 || set.DockerPruneMode() != "daily" || set.DockerMaxBuildsN() != 2 {
		t.Errorf("settings: %+v", set)
	}
	// The checkbox was absent: the metadata block is turned off and the unit removed.
	if set.DockerBlocksMetadata() || strings.Join(*calls, ",") != "metadata-off" {
		t.Errorf("metadata: %v %v", set.DockerBlockMetadata, *calls)
	}
	// Unrelated settings survive.
	if set.AdminHash == "" {
		t.Error("o administrador foi perdido")
	}
}

func TestDockerDaemonPreviewApplyRestart(t *testing.T) {
	s, h, c, _, calls := dockerTestServer(t)
	dir := t.TempDir()
	s.dk.daemonPath = filepath.Join(dir, "daemon.json")
	dockerd := filepath.Join(dir, "dockerd")
	if err := os.WriteFile(dockerd, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	s.dk.dockerd = dockerd
	admin := `{"log-driver": "json-file", "debug": true}`
	if err := os.WriteFile(s.dk.daemonPath, []byte(admin), 0o644); err != nil {
		t.Fatal(err)
	}
	csrf := csrfOf(t, h, "/docker", c)
	post := func(form url.Values) *httptest.ResponseRecorder {
		form.Set("csrf", csrf)
		return do(h, "POST", "/docker/daemon", form, c)
	}
	w := post(url.Values{"action": {"preview"}, "mirror": {"on"}})
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "live-restore") || !strings.Contains(w.Body.String(), "mirror.gcr.io") {
		t.Fatalf("preview: %d", w.Code)
	}
	if b, _ := os.ReadFile(s.dk.daemonPath); string(b) != admin {
		t.Error("a pré-visualização não pode gravar")
	}
	w = post(url.Values{"action": {"apply"}, "mirror": {"on"}})
	if w.Code != http.StatusSeeOther {
		t.Fatalf("apply: %d %s", w.Code, w.Body.String())
	}
	b, _ := os.ReadFile(s.dk.daemonPath)
	var got map[string]any
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	if got["log-driver"] != "json-file" || got["debug"] != true || got["live-restore"] != true || got["registry-mirrors"] == nil {
		t.Errorf("daemon.json: %s", b)
	}
	matches, _ := filepath.Glob(s.dk.daemonPath + ".brpanel-*")
	if len(matches) != 1 {
		t.Errorf("backup: %v", matches)
	}
	if strings.Join(*calls, ",") != "reload" {
		t.Errorf("chamadas: %v", *calls)
	}
	if !strings.Contains(w.Header().Get("Location"), "Pendente+at") {
		t.Errorf("deveria avisar o que depende de reinício: %s", w.Header().Get("Location"))
	}
	// Idempotent.
	w = post(url.Values{"action": {"apply"}, "mirror": {"on"}})
	if !strings.Contains(w.Header().Get("Location"), "nada+a+mudar") {
		t.Errorf("segunda aplicação: %s", w.Header().Get("Location"))
	}
	// Restart needs the confirmation.
	if w := post(url.Values{"action": {"restart"}}); w.Code != http.StatusUnprocessableEntity {
		t.Errorf("restart sem confirmação: %d", w.Code)
	}
	if w := post(url.Values{"action": {"restart"}, "confirm": {"1"}}); w.Code != http.StatusSeeOther {
		t.Errorf("restart: %d", w.Code)
	}
	if strings.Join(*calls, ",") != "reload,restart" {
		t.Errorf("chamadas: %v", *calls)
	}
}

func TestDockerDaemonInvalidAndRejected(t *testing.T) {
	s, h, c, _, _ := dockerTestServer(t)
	dir := t.TempDir()
	s.dk.daemonPath = filepath.Join(dir, "daemon.json")
	dockerd := filepath.Join(dir, "dockerd")
	_ = os.WriteFile(dockerd, []byte("#!/bin/sh\necho invalido >&2\nexit 1\n"), 0o755)
	s.dk.dockerd = dockerd
	csrf := csrfOf(t, h, "/docker", c)
	// dockerd rejects: nothing is written.
	if w := do(h, "POST", "/docker/daemon", url.Values{"csrf": {csrf}, "action": {"apply"}}, c); w.Code != http.StatusUnprocessableEntity {
		t.Errorf("dockerd recusou: %d", w.Code)
	}
	if _, err := os.Stat(s.dk.daemonPath); err == nil {
		t.Error("daemon.json não pode ser criado")
	}
	// Broken JSON is an error, untouched.
	_ = os.WriteFile(s.dk.daemonPath, []byte("{quebrado"), 0o644)
	if w := do(h, "POST", "/docker/daemon", url.Values{"csrf": {csrf}, "action": {"preview"}}, c); w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "inválido") {
		t.Errorf("JSON quebrado: %d", w.Code)
	}
	if b, _ := os.ReadFile(s.dk.daemonPath); string(b) != "{quebrado" {
		t.Error("arquivo ilegível não pode ser alterado")
	}
}

func TestDockerRegistries(t *testing.T) {
	s, h, c, _, _ := dockerTestServer(t)
	csrf := csrfOf(t, h, "/docker", c)
	add := func(name, server string) *httptest.ResponseRecorder {
		return do(h, "POST", "/docker/registries", url.Values{"csrf": {csrf}, "name": {name}, "server": {server}, "username": {"user1"}, "password": {secretPW}}, c)
	}
	for _, bad := range [][2]string{{"A", "ghcr.io"}, {"ghcr", "https://ghcr.io"}, {"ghcr", "ghcr.io/x"}, {"ghcr", "u:p@ghcr.io"}} {
		w := add(bad[0], bad[1])
		if w.Code != http.StatusUnprocessableEntity {
			t.Errorf("%v: %d", bad, w.Code)
		}
		if strings.Contains(w.Body.String(), secretPW) {
			t.Errorf("%v: a senha voltou na página", bad)
		}
	}
	w := add("ghcr", "ghcr.io")
	if w.Code != http.StatusSeeOther {
		t.Fatalf("add: %d %s", w.Code, w.Body.String())
	}
	if w := add("ghcr", "ghcr.io"); w.Code != http.StatusUnprocessableEntity || strings.Contains(w.Body.String(), secretPW) {
		t.Errorf("duplicado: %d", w.Code)
	}
	g, ok := s.store.GetRegistry("ghcr")
	if !ok || g.Password != secretPW {
		t.Fatalf("registro: %+v", g)
	}
	// Sealed in the database file.
	raw, _ := os.ReadFile(filepath.Join(s.cfg.DataDir, "t.db"))
	if strings.Contains(string(raw), secretPW) {
		t.Error("a senha está em texto puro no banco")
	}
	// Never in any response or event.
	for _, p := range []string{"/docker", "/api/docker", "/api/docker?log=1", "/docker/install/log"} {
		if strings.Contains(do(h, "GET", p, nil, c).Body.String(), secretPW) {
			t.Errorf("%s mostra a senha", p)
		}
	}
	for _, e := range s.store.Events(100) {
		if strings.Contains(e.Message, secretPW) {
			t.Errorf("evento com a senha: %v", e)
		}
	}
	var inf cli.DockerInfo
	_ = json.Unmarshal(do(h, "GET", "/api/docker", nil, c).Body.Bytes(), &inf)
	if len(inf.Registries) != 1 || inf.Registries[0].Name != "ghcr" || inf.Registries[0].Username != "user1" {
		t.Errorf("registries: %+v", inf.Registries)
	}

	// An app that uses it blocks the deletion.
	app := store.App{Name: "web", Repo: "https://github.com/o/r", Branch: "main", StartCmd: "x", Port: 3001, Replicas: 1}
	app.Docker.Registry = "ghcr"
	if err := s.store.Create(app); err != nil {
		t.Fatal(err)
	}
	id := "/docker/registries/" + strconv.FormatInt(g.ID, 10) + "/delete"
	if w := do(h, "POST", id, url.Values{"csrf": {csrf}}, c); !strings.Contains(w.Header().Get("Location"), "Falha") {
		t.Errorf("registro em uso: %s", w.Header().Get("Location"))
	}
	if _, ok := s.store.GetRegistry("ghcr"); !ok {
		t.Fatal("registro em uso foi apagado")
	}
	if err := s.store.Delete("web"); err != nil {
		t.Fatal(err)
	}
	if w := do(h, "POST", id, url.Values{"csrf": {csrf}}, c); w.Code != http.StatusSeeOther || strings.Contains(w.Header().Get("Location"), "Falha") {
		t.Errorf("apagar: %d %s", w.Code, w.Header().Get("Location"))
	}
	if _, ok := s.store.GetRegistry("ghcr"); ok {
		t.Error("registro deveria ter sido apagado")
	}
	if w := do(h, "POST", "/docker/registries/abc/delete", url.Values{"csrf": {csrf}}, c); !strings.Contains(w.Header().Get("Location"), "Falha") {
		t.Errorf("id inválido: %s", w.Header().Get("Location"))
	}
}

func TestDockerCLI(t *testing.T) {
	s, _, _, _, _ := dockerTestServer(t)
	ok := func(stdin string, args ...string) string {
		t.Helper()
		code, out, errs := runCLI(t, s, stdin, args...)
		if code != 0 {
			t.Fatalf("%v: código %d\n%s%s", args, code, out, errs)
		}
		return out
	}
	if out := ok("", "docker", "status"); !strings.Contains(out, "rodando") || !strings.Contains(out, "29.9.3") {
		t.Errorf("docker status: %q", out)
	}
	var inf cli.DockerInfo
	if err := json.Unmarshal([]byte(ok("", "docker", "status", "--json")), &inf); err != nil || !inf.Running {
		t.Errorf("status --json: %v %+v", err, inf)
	}
	if out := ok("", "docker", "registry-list"); !strings.Contains(out, "Nenhum registro") {
		t.Errorf("registry-list vazio: %q", out)
	}
	ok(secretPW+"\n", "docker", "registry-add", "ghcr", "--server", "ghcr.io", "--user", "u1", "--password-stdin")
	out := ok("", "docker", "registry-list")
	if !strings.Contains(out, "ghcr.io") || !strings.Contains(out, "u1") || strings.Contains(out, secretPW) {
		t.Errorf("registry-list: %q", out)
	}
	if out := ok("", "docker", "registry-list", "--json"); strings.Contains(out, secretPW) || strings.Contains(out, "password") {
		t.Errorf("registry-list --json: %q", out)
	}
	if g, found := s.store.GetRegistry("ghcr"); !found || g.Password != secretPW {
		t.Errorf("registro salvo: %+v", g)
	}
	// Errors keep the contract.
	if code, _, errs := runCLI(t, s, "", "docker", "registry-add", "x", "--server", "ghcr.io", "--user", "u"); code != 2 || !strings.Contains(errs, "--password-stdin") {
		t.Errorf("sem senha: %d %s", code, errs)
	}
	if code, _, errs := runCLI(t, s, "p\n", "docker", "registry-add", "ghcr", "--server", "ghcr.io", "--user", "u", "--password-stdin"); code != 1 || !strings.HasPrefix(errs, "ERRO:") {
		t.Errorf("duplicado: %d %s", code, errs)
	}
	if code, _, errs := runCLI(t, s, "", "docker", "registry-remove", "ghcr"); code == 0 || !strings.Contains(errs, "--yes") {
		t.Errorf("remove sem --yes: %d %s", code, errs)
	}
	ok("", "docker", "registry-remove", "ghcr", "--yes")
	if _, found := s.store.GetRegistry("ghcr"); found {
		t.Error("registro deveria ter sido removido")
	}
	if code, _, errs := runCLI(t, s, "", "docker", "registry-remove", "ghcr", "--yes"); code != 1 || !strings.Contains(errs, "não existe") {
		t.Errorf("remover inexistente: %d %s", code, errs)
	}
	if out := ok("", "docker", "install", "--wait"); !strings.Contains(out, "OK:") {
		t.Errorf("docker install --wait: %q", out)
	}
}

func TestDockerExposureListsPublishedUDPPortOfAnApp(t *testing.T) {
	_, h, c, fake, _ := dockerTestServer(t)
	fake.AddImage("img:1", dockertest.ImageSpec{})
	dk := fake.Client()
	ctx := context.Background()
	made, err := dk.CreateContainer(ctx, docker.ContainerSpec{Name: "brp-turn-r1-0", Image: "img:1",
		Labels:  map[string]string{"brpanel.managed": "1", "brpanel.kind": "app", "brpanel.app": "turn"},
		Publish: []docker.PortBinding{{HostIP: "0.0.0.0", Public: true, HostPort: 3478, ContainerPort: 3478, Proto: "udp"}, {HostIP: "127.0.0.1", HostPort: 3100, ContainerPort: 80}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := dk.StartContainer(ctx, made.ID); err != nil {
		t.Fatal(err)
	}
	body := do(h, "GET", "/api/docker/exposure", nil, c).Body.String()
	if !strings.Contains(body, `"host_port":3478`) || !strings.Contains(body, `"udp"`) || !strings.Contains(body, `"owner":"turn"`) {
		t.Errorf("porta publicada ausente:\n%.2000s", body)
	}
	if strings.Contains(body, "3100") {
		t.Error("a porta em 127.0.0.1 não é exposta ao mundo")
	}
}
