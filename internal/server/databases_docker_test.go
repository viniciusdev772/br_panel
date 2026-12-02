package server

import (
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/viniciusdev772/br_panel/internal/cli"
	"github.com/viniciusdev772/br_panel/internal/docker"
	"github.com/viniciusdev772/br_panel/internal/docker/dockertest"
	"github.com/viniciusdev772/br_panel/internal/store"
)

// dbDockerServer is a configured panel whose databases talk to a fake Docker daemon that already
// has the redis image.
func dbDockerServer(t *testing.T) (*Server, http.Handler, *http.Cookie, *dockertest.Server) {
	t.Helper()
	s, h := newTestServer(t)
	c := setup(t, s, h, nil)
	fake := dockertest.New(t)
	fake.AddImage("redis:7-alpine", dockertest.ImageSpec{User: "999:999", ExposedPorts: []string{"6379/tcp"}, Healthcheck: []string{"CMD-SHELL", "true"}, Cmd: []string{"redis-server"}})
	fake.AddImage("postgres:17", dockertest.ImageSpec{User: "999:999", ExposedPorts: []string{"5432/tcp"}, Healthcheck: []string{"CMD-SHELL", "true"}, Cmd: []string{"postgres"}})
	fake.ExecHook = func(string, []string, string) (string, string, int, bool) { return "1\n", "", 0, true }
	cl := func() *docker.Client { return fake.Client() }
	s.dep.Docker, s.dbm.Docker = cl, cl
	return s, h, c, fake
}

func waitDBReady(t *testing.T, s *Server, name string) {
	t.Helper()
	for end := time.Now().Add(15 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if d, ok := s.store.GetDatabase(name); ok && d.Status == store.DBReady {
			return
		}
	}
	log, _ := os.ReadFile(s.dbm.LogPath(name))
	t.Fatalf("o banco %s não ficou pronto:\n%s", name, log)
}

func TestNewDatabaseFormOffersDockerRuntime(t *testing.T) {
	s, h, c, _ := dbDockerServer(t)
	_ = s
	body := do(h, "GET", "/databases/new?kind=redis", nil, c).Body.String()
	for _, want := range []string{"Como rodar", "Contêiner Docker", "/databases/new?kind=redis&amp;runtime=docker"} {
		if !strings.Contains(body, want) {
			t.Errorf("página sem %q", want)
		}
	}
	body = do(h, "GET", "/databases/new?kind=redis&runtime=docker", nil, c).Body.String()
	for _, want := range []string{`name="runtime" value="docker"`, "Versão da imagem", "redis:7-alpine"} {
		if !strings.Contains(body, want) {
			t.Errorf("formulário Docker sem %q", want)
		}
	}
	for kind, image := range map[string]string{"mongodb": "mongo:8", "mysql": "mariadb:11.8", "postgres": "postgres:17"} {
		body := do(h, "GET", "/databases/new?kind="+kind+"&runtime=docker", nil, c).Body.String()
		if !strings.Contains(body, `name="runtime" value="docker"`) || !strings.Contains(body, image) || strings.Contains(body, "não está disponível em contêiner") {
			t.Errorf("%s: o formulário Docker deveria oferecer a imagem %s", kind, image)
		}
	}
	if body := do(h, "GET", "/databases/new?kind=mysql&runtime=docker", nil, c).Body.String(); !strings.Contains(body, "MariaDB oficial") {
		t.Error("o formulário do MySQL em contêiner deveria explicar que a imagem é a do MariaDB")
	}
}

func TestNewDatabaseFormWithoutDockerExplains(t *testing.T) {
	s, h := newTestServer(t)
	c := setup(t, s, h, nil)
	set := s.settings()
	set.DockerSocket = filepath.Join(t.TempDir(), "nao-existe.sock")
	if err := s.applySettings(set); err != nil {
		t.Fatal(err)
	}
	cl := docker.Factory(func() string { return s.settings().DockerSocketPath() })
	s.dep.Docker, s.dbm.Docker = cl, cl
	body := do(h, "GET", "/databases/new?kind=redis&runtime=docker", nil, c).Body.String()
	if !strings.Contains(body, "não está instalado ou não está rodando") || strings.Contains(body, `name="runtime" value="docker"`) {
		t.Error("sem daemon a página deve explicar e não oferecer o formulário")
	}
}

func TestCreateDockerDatabaseThroughTheForm(t *testing.T) {
	s, h, c, fake := dbDockerServer(t)
	csrf := csrfOf(t, h, "/databases/new?kind=redis&runtime=docker", c)

	// no session / no CSRF are refused like every state change
	form := url.Values{"kind": {"redis"}, "name": {"cache"}, "runtime": {"docker"}}
	if w := do(h, "POST", "/databases", form); w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/login" {
		t.Errorf("sem sessão: %d %s", w.Code, w.Header().Get("Location"))
	}
	if w := do(h, "POST", "/databases", form, c); w.Code != http.StatusForbidden {
		t.Errorf("sem CSRF: %d", w.Code)
	}
	if w := do(h, "GET", "/databases?kind=redis&name=x&runtime=docker", nil, c); len(s.store.ListDatabases()) != 0 {
		t.Errorf("GET não pode criar nada: %d", w.Code)
	}

	// a bad version is a 422 and stores nothing
	bad := url.Values{"csrf": {csrf}, "kind": {"redis"}, "name": {"cache"}, "runtime": {"docker"}, "version": {"7; rm -rf /"}}
	if w := do(h, "POST", "/databases", bad, c); w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "versão inválida") {
		t.Errorf("versão inválida: %d", w.Code)
	}
	if len(s.store.ListDatabases()) != 0 {
		t.Fatal("nada deveria ter sido gravado")
	}

	form.Set("csrf", csrf)
	w := do(h, "POST", "/databases", form, c)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/databases/cache#conectar" {
		t.Fatalf("criar: %d %s %s", w.Code, w.Header().Get("Location"), w.Body.String())
	}
	waitDBReady(t, s, "cache")
	d, _ := s.store.GetDatabase("cache")
	if d.Runtime != store.RuntimeDocker || d.Image != "redis:7-alpine" {
		t.Fatalf("registro: %+v", d)
	}

	// the page names the container and warns about public access
	page := do(h, "GET", "/databases/cache", nil, c).Body.String()
	for _, want := range []string{"Docker", "brpaneldb-cache", "redis:7-alpine", "DOCKER-USER", "URL para apps em contêiner"} {
		if !strings.Contains(page, want) {
			t.Errorf("página do banco sem %q", want)
		}
	}
	if strings.Contains(page, "brpaneldb-cache.service") {
		t.Error("banco em contêiner não tem unidade systemd")
	}

	// the API tells the runtime and the live state
	var dbs []cli.DBInfo
	if err := json.Unmarshal(do(h, "GET", "/api/databases", nil, c).Body.Bytes(), &dbs); err != nil || len(dbs) != 1 {
		t.Fatalf("api: %v %d", err, len(dbs))
	}
	if dbs[0].Runtime != "docker" || dbs[0].Image != "redis:7-alpine" || dbs[0].State != "active" {
		t.Errorf("api: %+v", dbs[0])
	}

	// the dashboard card turns "Online" (it reads the container, not a unit)
	if home := do(h, "GET", "/", nil, c).Body.String(); !strings.Contains(home, "Online") {
		t.Error("o cartão do banco deveria estar Online")
	}

	// public toggle recreates the container with the new publish address
	creates := len(fake.CallsTo("POST /containers/create"))
	pub := url.Values{"csrf": {csrf}, "public": {"on"}}
	if w := do(h, "POST", "/databases/cache/public", pub, c); w.Code != http.StatusSeeOther || strings.Contains(w.Header().Get("Location"), "Falha") {
		t.Fatalf("público: %d %s", w.Code, w.Header().Get("Location"))
	}
	if len(fake.CallsTo("POST /containers/create")) != creates+1 {
		t.Error("o contêiner deveria ser recriado")
	}
	if d, _ := s.store.GetDatabase("cache"); !d.Public {
		t.Error("registro deveria ficar público")
	}

	// stop/start go to the container
	stop := url.Values{"csrf": {csrf}}
	if w := do(h, "POST", "/databases/cache/stop", stop, c); w.Code != http.StatusSeeOther {
		t.Fatalf("parar: %d", w.Code)
	}
	if st := s.dbm.State(d); st != "inactive" {
		t.Errorf("depois de parar: %q", st)
	}
	if w := do(h, "POST", "/databases/cache/start", stop, c); w.Code != http.StatusSeeOther {
		t.Fatalf("iniciar: %d", w.Code)
	}
	if st := s.dbm.State(d); st != "active" {
		t.Errorf("depois de iniciar: %q", st)
	}

	// the service log of a container database comes from the container
	if w := do(h, "GET", "/databases/cache/log?kind=service", nil, c); w.Code != http.StatusOK {
		t.Errorf("log: %d", w.Code)
	}

	// delete removes container and record
	if w := do(h, "POST", "/databases/cache/delete", stop, c); w.Code != http.StatusSeeOther {
		t.Fatalf("excluir: %d", w.Code)
	}
	if _, ok := s.store.GetDatabase("cache"); ok {
		t.Error("banco deveria ter sido excluído")
	}
	if names := fake.ContainerNames(); len(names) != 0 {
		t.Errorf("sobrou contêiner: %v", names)
	}
	if _, err := os.Stat(filepath.Join(s.cfg.DataDir, "databases", "cache")); !os.IsNotExist(err) {
		t.Error("dados deveriam ter sido removidos")
	}
}
