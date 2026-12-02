package deploy

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/viniciusdev772/br_panel/internal/docker"
	"github.com/viniciusdev772/br_panel/internal/docker/dockertest"
	"github.com/viniciusdev772/br_panel/internal/githubapp"
	"github.com/viniciusdev772/br_panel/internal/secretbox"
	"github.com/viniciusdev772/br_panel/internal/settings"
	"github.com/viniciusdev772/br_panel/internal/store"
)

// freePair finds two consecutive free loopback ports outside the panel's app range.
func freePair(t *testing.T) int {
	t.Helper()
	for i := 0; i < 50; i++ {
		p := dockertest.FreePort(t)
		l, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", p+1))
		if err == nil {
			l.Close()
			return p
		}
	}
	t.Skip("sem duas portas consecutivas livres")
	return 0
}

func httpBody(t *testing.T, port int) string {
	t.Helper()
	cl := &http.Client{Timeout: 3 * time.Second}
	resp, err := cl.Get(fmt.Sprintf("http://127.0.0.1:%d/", port))
	if err != nil {
		return "ERRO: " + err.Error()
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return string(b)
}

// Real daemon: nginx under the `standard` hardening deploys, answers on its published port, the
// second deploy switches to the other block and removes the first, and a container that exits
// leaves the previous version serving.
func TestRealDockerDeployBlueGreenAndFailure(t *testing.T) {
	dk := dockertest.RequireDaemon(t)
	dockertest.RealImage(t, dk, dockertest.Nginx)
	data := t.TempDir()
	st := openTestStore(t)
	box, err := secretbox.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	st.UseKey(box)
	set := settings.Default()
	set.AppUser = ""
	set.NginxDir, set.AcmeRoot, set.UnitDir = filepath.Join(data, "nginx"), filepath.Join(data, "acme"), filepath.Join(data, "units")
	set.DockerDrainSeconds = "0"
	d := New(st, data, func() settings.Settings { return set }, func() *githubapp.Client { return nil })
	_ = os.MkdirAll(filepath.Join(data, "logs"), 0o755)
	d.dk.stable = 200 * time.Millisecond
	fakeBin(t, map[string]string{"nginx": "exit 0", "systemctl": "exit 0", "certbot": "exit 0"})

	name := dockertest.Unique("wp6")
	port := freePair(t)
	a := store.App{Name: name, Branch: "main", Replicas: 1, Port: port, Domain: name + ".example.com", Runtime: store.RuntimeDocker,
		Docker: store.DockerSpec{Source: "image", Image: dockertest.Nginx, ContainerPort: 80, Stride: 1, HealthTimeout: 60, HealthPath: "/"}}
	if err := st.Create(a); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Remove(name) })
	rig := &dockerRig{d: d, st: st}

	log, err := rig.deploy(t, name)
	if err != nil {
		t.Fatalf("deploy 1: %v\n%s", err, log)
	}
	if body := httpBody(t, port); !strings.Contains(body, "nginx") {
		t.Fatalf("a porta %d não serve o nginx: %.200s", port, body)
	}
	if log, err = rig.deploy(t, name); err != nil {
		t.Fatalf("deploy 2: %v\n%s", err, log)
	}
	cur, _ := st.Get(name)
	if cur.InstancePort(0) != port+1 {
		t.Fatalf("o segundo deploy usa o outro bloco: %d", cur.InstancePort(0))
	}
	if body := httpBody(t, port+1); !strings.Contains(body, "nginx") {
		t.Errorf("a porta nova não serve: %.200s", body)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	list, _ := dk.ListContainers(ctx, docker.ListOpts{All: true, Filters: map[string][]string{"label": {labelApp + "=" + name}}})
	if len(list) != 1 || list[0].Name() != "brp-"+name+"-r2-0" {
		t.Fatalf("só a v2 deve existir: %+v", list)
	}

	// An app whose process exits keeps the previous version.
	cur.Docker.Command = "false"
	if err := st.UpdateConfig(cur); err != nil {
		t.Fatal(err)
	}
	log, err = rig.deploy(t, name)
	if err == nil || !strings.Contains(err.Error(), "continua no ar") {
		t.Fatalf("deploy 3 deveria falhar mantendo a v2: %v\n%s", err, log)
	}
	if body := httpBody(t, port+1); !strings.Contains(body, "nginx") {
		t.Errorf("a v2 deixou de servir: %.200s", body)
	}
	list, _ = dk.ListContainers(ctx, docker.ListOpts{All: true, Filters: map[string][]string{"label": {labelApp + "=" + name}}})
	if len(list) != 1 {
		t.Errorf("sobrou candidato: %d contêineres", len(list))
	}
}

// Real daemon: a Dockerfile from a local git repository builds with BuildKit (the base image is
// already on the box), runs `httpd`, uses a build secret that never reaches the image history or
// the deploy log, and the metrics sampler reads the container (cgroup files or the Stats fallback).
func TestRealDockerfileBuildWithSecret(t *testing.T) {
	hasGit(t)
	dk := dockertest.RequireDaemon(t)
	dockertest.RealImage(t, dk, dockertest.Nginx)
	if err := exec.Command("docker", "buildx", "version").Run(); err != nil {
		t.Skip("sem docker buildx")
	}
	data := t.TempDir()
	st := openTestStore(t)
	box, err := secretbox.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	st.UseKey(box)
	set := settings.Default()
	set.AppUser = ""
	set.NginxDir, set.AcmeRoot, set.UnitDir = filepath.Join(data, "nginx"), filepath.Join(data, "acme"), filepath.Join(data, "units")
	set.DockerDrainSeconds = "0"
	d := New(st, data, func() settings.Settings { return set }, func() *githubapp.Client { return nil })
	_ = os.MkdirAll(filepath.Join(data, "logs"), 0o755)
	d.dk.stable = 200 * time.Millisecond
	d.gitProtocols = "file:https:ssh"
	fakeBin(t, map[string]string{"nginx": "exit 0", "systemctl": "exit 0", "certbot": "exit 0"})

	const secret = "segredo-wp7-do-teste"
	repo := gitRepo(t, map[string]string{"Dockerfile": `FROM ` + dockertest.Nginx + `
RUN --mount=type=secret,id=NPM_TOKEN test -s /run/secrets/NPM_TOKEN && echo hello-wp7 > /usr/share/nginx/html/index.html
`}, nil)
	name := dockertest.Unique("wp7")
	port := freePair(t)
	a := store.App{Name: name, Repo: repo, Branch: "main", Replicas: 1, Port: port, Domain: name + ".example.com", Runtime: store.RuntimeDocker,
		Env:    "NPM_TOKEN=" + secret,
		Docker: store.DockerSpec{Source: "dockerfile", Stride: 1, HealthTimeout: 60, BuildSecrets: []string{"NPM_TOKEN"}, BuildArgs: "NODE_ENV=production"}}
	if err := st.Create(a); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = d.Remove(name)
		_ = exec.Command("docker", "rmi", "-f", "brpanel/"+name+":r1").Run()
	})
	rig := &dockerRig{d: d, st: st}
	log, err := rig.deploy(t, name)
	if err != nil {
		t.Fatalf("deploy: %v\n%s", err, log)
	}
	if strings.Contains(log, secret) {
		t.Errorf("o log do deploy tem o segredo:\n%s", log)
	}
	if body := httpBody(t, port); !strings.Contains(body, "hello-wp7") {
		t.Errorf("a porta %d não serve o build: %.200s", port, body)
	}
	if hist, err := exec.Command("docker", "history", "--no-trunc", "brpanel/"+name+":r1").CombinedOutput(); err != nil || strings.Contains(string(hist), secret) {
		t.Errorf("docker history: %v (o segredo não pode aparecer)\n%s", err, hist)
	}
	cur, _ := st.Get(name)
	if cur.Docker.ContainerPort != 80 {
		t.Errorf("a porta do EXPOSE deveria ser detectada: %d", cur.Docker.ContainerPort)
	}
}

// realAutoDeploy deploys a repository with the auto source on the real daemon and returns the
// published host port. The base images must already be on the daemon: a pull would hit the
// rate limit of Docker Hub.
func realAutoDeploy(t *testing.T, files map[string]string, bases ...string) (port int, log string) {
	t.Helper()
	hasGit(t)
	dk := dockertest.RequireDaemon(t)
	for _, b := range bases {
		if ok, err := dk.ImageExists(context.Background(), b); err != nil || !ok {
			t.Skipf("imagem base %s ausente no daemon", b)
		}
	}
	if err := exec.Command("docker", "buildx", "version").Run(); err != nil {
		t.Skip("sem docker buildx")
	}
	data := t.TempDir()
	st := openTestStore(t)
	box, err := secretbox.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	st.UseKey(box)
	set := settings.Default()
	set.AppUser = ""
	set.NginxDir, set.AcmeRoot, set.UnitDir = filepath.Join(data, "nginx"), filepath.Join(data, "acme"), filepath.Join(data, "units")
	set.DockerDrainSeconds = "0"
	set.DockerImagePrefix = "mirror.gcr.io/library/"
	d := New(st, data, func() settings.Settings { return set }, func() *githubapp.Client { return nil })
	_ = os.MkdirAll(filepath.Join(data, "logs"), 0o755)
	d.dk.stable = 200 * time.Millisecond
	d.gitProtocols = "file:https:ssh"
	fakeBin(t, map[string]string{"nginx": "exit 0", "systemctl": "exit 0", "certbot": "exit 0"})

	name := dockertest.Unique("wp11")
	port = freePair(t)
	a := store.App{Name: name, Repo: gitRepo(t, files, nil), Branch: "main", Replicas: 1, Port: port, Domain: name + ".example.com",
		Runtime: store.RuntimeDocker, Docker: store.DockerSpec{Source: "auto", Stride: 1, HealthTimeout: 60}}
	if err := st.Create(a); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = d.Remove(name)
		_ = exec.Command("docker", "rmi", "-f", "brpanel/"+name+":r1").Run()
	})
	rig := &dockerRig{d: d, st: st}
	log, err = rig.deploy(t, name)
	if err != nil {
		t.Fatalf("deploy: %v\n%s", err, log)
	}
	if got, _ := st.Get(name); got.Docker.ContainerPort == 0 {
		t.Errorf("a porta do contêiner devia vir da detecção: %+v", got.Docker)
	}
	return port, log
}

func TestRealAutoStaticSite(t *testing.T) {
	port, log := realAutoDeploy(t, map[string]string{"index.html": "<h1>oi-wp11-estatico</h1>"}, "mirror.gcr.io/library/nginx:1.27-alpine")
	if body := httpBody(t, port); !strings.Contains(body, "oi-wp11-estatico") {
		t.Errorf("a porta %d não serve o site: %.200s\n%s", port, body, log)
	}
}

func TestRealAutoGoHello(t *testing.T) {
	port, log := realAutoDeploy(t, map[string]string{
		"go.mod": "module example.com/oi\n\ngo 1.22\n",
		"main.go": `package main

import (
	"fmt"
	"net/http"
	"os"
)

func main() {
	http.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "oi-wp11-go") })
	_ = http.ListenAndServe(os.Getenv("HOST")+":"+os.Getenv("PORT"), nil)
}
`}, "mirror.gcr.io/library/golang:1.22-alpine", "mirror.gcr.io/library/alpine:3.20")
	if body := httpBody(t, port); !strings.Contains(body, "oi-wp11-go") {
		t.Errorf("a porta %d não serve o programa: %.200s\n%s", port, body, log)
	}
}

// Real daemon: a worker app publishes a UDP echo on 127.0.0.1 through Docker.Publish and answers.
func TestRealPublishedUDPEcho(t *testing.T) {
	dk := dockertest.RequireDaemon(t)
	dockertest.RealImage(t, dk, dockertest.Alpine)
	data := t.TempDir()
	st := openTestStore(t)
	box, err := secretbox.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	st.UseKey(box)
	set := settings.Default()
	set.AppUser = ""
	set.NginxDir, set.AcmeRoot, set.UnitDir = filepath.Join(data, "nginx"), filepath.Join(data, "acme"), filepath.Join(data, "units")
	set.DockerDrainSeconds = "0"
	d := New(st, data, func() settings.Settings { return set }, func() *githubapp.Client { return nil })
	_ = os.MkdirAll(filepath.Join(data, "logs"), 0o755)
	d.dk.stable = 300 * time.Millisecond
	fakeBin(t, map[string]string{"nginx": "exit 0", "systemctl": "exit 0", "certbot": "exit 0"})

	name := dockertest.Unique("wp18")
	hostPort := dockertest.FreePort(t)
	a := store.App{Name: name, Branch: "main", Replicas: 1, Port: freePair(t), Runtime: store.RuntimeDocker,
		Docker: store.DockerSpec{Source: "image", Image: dockertest.Alpine, Stride: 1, HealthTimeout: 60, Strategy: store.DockerStrategyRecreate,
			Command: "nc -u -l -p 9999 -e /bin/cat", Publish: []store.PublishedPort{{Host: hostPort, Container: 9999, Proto: "udp"}}}}
	if err := st.Create(a); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Remove(name) })
	rig := &dockerRig{d: d, st: st}
	if log, err := rig.deploy(t, name); err != nil {
		t.Fatalf("deploy: %v\n%s", err, log)
	}
	conn, err := net.Dial("udp", fmt.Sprintf("127.0.0.1:%d", hostPort))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := conn.Write([]byte("eco\n")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 64)
	n, err := conn.Read(buf)
	if err != nil || !strings.Contains(string(buf[:n]), "eco") {
		t.Fatalf("sem eco UDP: %q %v", buf[:n], err)
	}
}
