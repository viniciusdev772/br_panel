package server

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/viniciusdev772/br_panel/internal/cli"
	"github.com/viniciusdev772/br_panel/internal/docker"
	"github.com/viniciusdev772/br_panel/internal/docker/dockertest"
)

func TestCLIDockerAppCreateAndSet(t *testing.T) {
	s, h := newTestServer(t)
	setup(t, s, h, nil)
	fake := dockertest.New(t) // no image registered: the first deploy fails fast, which is all this test needs
	s.dep.Docker = func() *docker.Client { return fake.Client() }

	run := func(want int, args ...string) (string, string) {
		t.Helper()
		code, out, errs := runCLI(t, s, "", args...)
		if code != want {
			t.Fatalf("%v: código %d (queria %d)\n%s%s", args, code, want, out, errs)
		}
		return out, errs
	}
	// Without --runtime the old rule stays: --repo is required.
	if _, errs := run(2, "apps", "create", "--name", "x"); !strings.Contains(errs, "--repo") {
		t.Errorf("sem repo: %s", errs)
	}
	if _, errs := run(2, "apps", "create", "--runtime", "docker", "--name", "x"); !strings.Contains(errs, "--image") {
		t.Errorf("docker sem imagem: %s", errs)
	}
	if _, errs := run(2, "apps", "create", "--image", "nginx", "--repo", "https://github.com/o/r", "--name", "x"); !strings.Contains(errs, "--runtime docker") {
		t.Errorf("imagem sem docker: %s", errs)
	}
	if _, errs := run(1, "apps", "create", "--runtime", "docker", "--image", "brpanel/outro:r1", "--name", "x", "--domain", "x.example.com"); !strings.Contains(errs, "reservado") {
		t.Errorf("namespace reservado: %s", errs)
	}

	run(0, "apps", "create", "--runtime", "docker", "--image", "nginx:1.27", "--name", "site", "--domain", "site.example.com",
		"--container-port", "80", "--health-path", "/up", "--cap-add", "NET_RAW", "--read-only")
	waitIdle(t, s, "site")
	a, ok := s.store.Get("site")
	if !ok || !a.IsDocker() || a.Docker.Image != "nginx:1.27" || a.Docker.ContainerPort != 80 || a.Docker.HealthPath != "/up" ||
		!a.Docker.ReadOnly || len(a.Docker.CapAdd) != 1 || a.Docker.Stride != 1 || a.Repo != "" || a.Slots() != 2 {
		t.Fatalf("app = %+v", a)
	}

	// The runtime does not change, and a partial edit keeps what was not named.
	if _, errs := run(2, "apps", "set", "site", "--runtime", "systemd"); !strings.Contains(errs, "não muda") {
		t.Errorf("trocar runtime: %s", errs)
	}
	run(0, "apps", "set", "site", "--image", "nginx:1.28", "--no-read-only")
	a, _ = s.store.Get("site")
	if a.Docker.Image != "nginx:1.28" || a.Docker.ReadOnly || a.Docker.HealthPath != "/up" || len(a.Docker.CapAdd) != 1 {
		t.Errorf("edição parcial: %+v", a.Docker)
	}
	run(0, "apps", "set", "site", "--strategy", "recreate", "--domain", "")
	if a, _ = s.store.Get("site"); a.Docker.Strategy != "recreate" || a.Domain != "" {
		t.Errorf("recreate sem domínio: %+v", a)
	}
	if _, errs := run(1, "apps", "set", "site", "--strategy", "bluegreen"); !strings.Contains(errs, "domínio") {
		t.Errorf("bluegreen sem domínio: %s", errs)
	}

	out, _ := run(0, "apps", "show", "site", "--json")
	var info cli.AppInfo
	if err := json.Unmarshal([]byte(out), &info); err != nil || info.Runtime != "docker" || info.Image != "nginx:1.28" || info.ContainerPort != 80 {
		t.Errorf("apps show: %v %+v", err, info)
	}
	if strings.Contains(out, "registry_password") {
		t.Error("nenhum segredo no JSON")
	}
}

func TestCLIAutoSourceFlagValidation(t *testing.T) {
	s, h := newTestServer(t)
	setup(t, s, h, nil)
	run := func(args ...string) string {
		t.Helper()
		code, out, errs := runCLI(t, s, "", args...)
		if code != 2 {
			t.Fatalf("%v: código %d (queria 2)\n%s%s", args, code, out, errs)
		}
		return errs
	}
	repo := "https://github.com/o/r"
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"apps", "create", "--source", "auto", "--repo", repo, "--name", "x"}, "--runtime docker"},
		{[]string{"apps", "create", "--runtime", "docker", "--source", "dockerfile", "--repo", repo, "--name", "x"}, "--source aceita auto"},
		{[]string{"apps", "create", "--runtime", "docker", "--source", "auto", "--image", "nginx", "--name", "x"}, "não combina"},
		{[]string{"apps", "create", "--runtime", "docker", "--source", "auto", "--dockerfile", "Dockerfile", "--repo", repo, "--name", "x"}, "não combina"},
		{[]string{"apps", "create", "--runtime", "docker", "--name", "x"}, "--source auto"},
	} {
		if errs := run(c.args...); !strings.Contains(errs, c.want) {
			t.Errorf("%v: %s", c.args, errs)
		}
	}
}
