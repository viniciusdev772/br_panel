package server

import (
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/viniciusdev772/br_panel/internal/docker"
	"github.com/viniciusdev772/br_panel/internal/docker/dockertest"
)

// Real daemon: the it-tools template installs as a container and its page answers on the app's
// port. The upstream image is not pulled (Docker Hub is rate limited): an image that is already
// on the machine is tagged with the name the template asks for, under a throw-away version.
func TestRealTemplateInstallItTools(t *testing.T) {
	dk := dockertest.RequireDaemon(t)
	src := dockertest.RealImage(t, dk, dockertest.Nginx)
	version := dockertest.Unique("t")
	ref := "corentinth/it-tools:" + version
	if out, err := exec.Command("docker", "tag", src, ref).CombinedOutput(); err != nil {
		t.Skipf("não consegui marcar a imagem: %v %s", err, out)
	}
	t.Cleanup(func() { _ = exec.Command("docker", "rmi", ref).Run() })

	s, h := newTestServer(t)
	c := setup(t, s, h, nil)
	s.dep.Docker = func() *docker.Client { return dk }
	csrf := csrfOf(t, h, "/templates", c)
	name := dockertest.Unique("tpl")
	w := do(h, "POST", "/templates/it-tools", url.Values{"csrf": {csrf}, "name": {name}, "version": {version}}, c)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("instalar: %d %s", w.Code, w.Body.String())
	}
	t.Cleanup(func() { _ = s.dep.Remove(name) })
	waitIdle(t, s, name)
	a, ok := s.store.Get(name)
	if !ok || a.Status != "deployed" {
		log := s.dep.Logs(a, 200)
		t.Fatalf("o deploy não terminou bem: %+v\n%s", a, log)
	}
	var body string
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(300 * time.Millisecond) {
		resp, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/", a.InstancePort(0)))
		if err != nil {
			continue
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		body = string(b)
		if resp.StatusCode == http.StatusOK {
			break
		}
	}
	if !strings.Contains(strings.ToLower(body), "nginx") {
		t.Errorf("a página do contêiner não respondeu: %q", body)
	}
}
