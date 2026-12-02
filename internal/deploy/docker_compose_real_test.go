package deploy

import (
	"context"
	"os"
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

const (
	realNginx  = "mirror.gcr.io/library/nginx:1.27-alpine"
	realAlpine = "mirror.gcr.io/library/alpine:3.20"
)

func realCompose(worker string) string {
	return "services:\n  web:\n    image: " + realNginx + "\n    ports: ['80']\n    volumes: ['data:/data']\n" +
		"  worker:\n    image: " + realAlpine + "\n    command: " + worker + "\nvolumes:\n  data:\n"
}

func projectContainers(t *testing.T, dk *docker.Client, project string) map[string]string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	list, err := dk.ListContainers(ctx, docker.ListOpts{All: true, Filters: map[string][]string{"label": {composeLabelProj + "=" + project}}})
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, c := range list {
		out[c.Labels[composeLabelSvc]] = c.ID
	}
	return out
}

// Real daemon and Compose: a two-service stack with a named volume comes up behind the loopback
// port, a redeploy recreates only the service that changed, a version whose service exits at once
// is rolled back automatically, and removing the app leaves nothing behind.
func TestRealComposeDeployRedeployRollbackRemove(t *testing.T) {
	dk := dockertest.RequireDaemon(t)
	dockertest.RealImage(t, dk, realNginx)
	dockertest.RealImage(t, dk, realAlpine)
	d, st := realComposeDeployer(t, dk)

	name := dockertest.Unique("wp12")
	project := composeProject(name)
	port := freePair(t)
	a := store.App{Name: name, Branch: "main", Replicas: 1, Port: port, Domain: name + ".example.com", Runtime: store.RuntimeDocker,
		Docker: store.DockerSpec{Source: "compose", ComposeInline: realCompose("['sleep','3000']"), ComposeService: "web",
			Strategy: store.DockerStrategyRecreate, Stride: 1, HealthTimeout: 90}}
	if err := st.Create(a); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Remove(name) })
	rig := &dockerRig{d: d, st: st}

	log, err := rig.deploy(t, name)
	if err != nil {
		t.Fatalf("deploy 1: %v\n%s", err, log)
	}
	if body := httpBody(t, port); !strings.Contains(strings.ToLower(body), "nginx") {
		t.Fatalf("a porta %d não serve o nginx: %.200s", port, body)
	}
	first := projectContainers(t, dk, project)
	if len(first) != 2 {
		t.Fatalf("serviços = %v", first)
	}
	if fi, err := os.Stat(d.Paths.VolumeDir(name, "data")); err != nil || !fi.IsDir() {
		t.Fatalf("a pasta do volume: %v", err)
	}
	if st := d.State(mustApp(t, st, name)); st != "active" {
		t.Fatalf("estado = %s", st)
	}
	if out := d.Logs(mustApp(t, st, name), 20); !strings.Contains(out, "[web]") {
		t.Errorf("logs sem o serviço: %q", out)
	}

	// Redeploy with only the worker changed: the web container stays.
	cur := mustApp(t, st, name)
	cur.Docker.ComposeInline = realCompose("['sleep','3001']")
	if err := st.UpdateConfig(cur); err != nil {
		t.Fatal(err)
	}
	if log, err = rig.deploy(t, name); err != nil {
		t.Fatalf("deploy 2: %v\n%s", err, log)
	}
	second := projectContainers(t, dk, project)
	if second["web"] != first["web"] || second["worker"] == first["worker"] {
		t.Fatalf("só o worker deveria ser recriado: antes %v, depois %v", first, second)
	}

	// A version whose service exits at once: the deploy fails and v2 is running again.
	cur = mustApp(t, st, name)
	cur.Docker.ComposeInline = realCompose("['false']")
	if err := st.UpdateConfig(cur); err != nil {
		t.Fatal(err)
	}
	log, err = rig.deploy(t, name)
	if err == nil || !strings.Contains(err.Error(), "restaurada a versão v2") {
		t.Fatalf("deploy 3 deveria falhar e restaurar a v2: %v\n%s", err, log)
	}
	if rel, _ := st.ActiveRelease(name); rel.Seq != 2 {
		t.Fatalf("versão ativa = %d", rel.Seq)
	}
	if body := httpBody(t, port); !strings.Contains(strings.ToLower(body), "nginx") {
		t.Fatalf("o site caiu depois da falha: %.200s", body)
	}
	third := projectContainers(t, dk, project)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	info, err := dk.InspectContainer(ctx, third["worker"])
	if err != nil || !info.State.Running {
		t.Fatalf("o worker da v2 deveria estar de volta: %+v %v", info.State, err)
	}

	// Remove: containers and the project network go.
	if err := d.Remove(name); err != nil {
		t.Fatal(err)
	}
	if left := projectContainers(t, dk, project); len(left) != 0 {
		t.Fatalf("sobraram contêineres: %v", left)
	}
	nets, _ := dk.ListNetworks(ctx, map[string][]string{"label": {composeLabelProj + "=" + project}})
	if len(nets) != 0 {
		t.Fatalf("sobrou a rede do projeto: %v", nets)
	}
}

// realComposeDeployer is a Deployer on the real daemon, with Nginx, systemctl and certbot faked.
func realComposeDeployer(t *testing.T, dk *docker.Client) (*Deployer, *store.Store) {
	t.Helper()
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
	d := New(st, data, func() settings.Settings { return set }, func() *githubapp.Client { return nil })
	d.Docker = func() *docker.Client { return dk }
	_ = os.MkdirAll(filepath.Join(data, "logs"), 0o755)
	d.dk.stable = 200 * time.Millisecond
	d.gitProtocols = "file:https:ssh" // the repository of a test is a local folder
	fakeBin(t, map[string]string{"nginx": "exit 0", "systemctl": "exit 0", "certbot": "exit 0"})
	return d, st
}
