package docker_test

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/viniciusdev772/br_panel/internal/docker"
	"github.com/viniciusdev772/br_panel/internal/docker/dockertest"
)

// Real-daemon tests: each one skips when no Docker daemon answers (dockertest.RequireDaemon). The
// scenario shared with the fake lives in contract_test.go (TestContractReal); the ones here need
// a real kernel, network or build engine. They use only the two mirror images of the dev boxes,
// unique names, a free 127.0.0.1 port and dockertest.Cleanup.

func realClient(t *testing.T, images ...string) *docker.Client {
	t.Helper()
	dk := dockertest.RequireDaemon(t)
	for _, i := range images {
		dockertest.RealImage(t, dk, i)
	}
	dockertest.Cleanup(t, dk)
	return dk
}

func TestRealNginxLifecycle(t *testing.T) {
	dk := realClient(t, dockertest.Nginx)
	ctx := context.Background()
	port := dockertest.FreePort(t)
	stop := 3
	c, err := dk.CreateContainer(ctx, docker.ContainerSpec{
		Name: dockertest.Unique("brptest-nginx"), Image: dockertest.Nginx, Labels: dockertest.Labels(t),
		Publish: []docker.PortBinding{{HostIP: "127.0.0.1", HostPort: port, ContainerPort: 80}},
		Restart: "no", StopTimeout: &stop, Init: true,
		CapDrop:     []string{"ALL"},
		CapAdd:      []string{"CHOWN", "DAC_OVERRIDE", "FOWNER", "SETGID", "SETUID", "KILL", "NET_BIND_SERVICE"},
		SecurityOpt: []string{"no-new-privileges:true"},
		LogType:     "local", LogOpts: map[string]string{"max-size": "1m", "max-file": "2"},
		Memory: 128 << 20, MemorySwap: 128 << 20,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := dk.StartContainer(ctx, c.ID); err != nil {
		t.Fatal(err)
	}

	// reachable through the published loopback port
	url := "http://127.0.0.1:" + strconv.Itoa(port) + "/"
	var status int
	for range 50 {
		resp, err := http.Get(url)
		if err == nil {
			status = resp.StatusCode
			io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	if status != 200 {
		t.Fatalf("GET %s = %d", url, status)
	}

	info, err := dk.InspectContainer(ctx, c.ID)
	if err != nil || !info.State.Running || info.State.Pid <= 0 {
		t.Fatalf("inspect: %+v %v", info.State, err)
	}
	if pb := info.NetworkSettings.Ports["80/tcp"]; len(pb) == 0 || pb[0].HostIP != "127.0.0.1" || pb[0].HostPort != strconv.Itoa(port) {
		t.Fatalf("ports: %+v", info.NetworkSettings.Ports)
	}
	lines, err := dk.Logs(ctx, c.ID, docker.LogOpts{Timestamps: true})
	if err != nil {
		t.Fatal(err)
	}
	var sawGet bool
	for _, l := range lines {
		sawGet = sawGet || strings.Contains(l.Text, "GET / HTTP")
	}
	if !sawGet || len(lines) < 3 {
		t.Fatalf("access log line missing in %d lines", len(lines))
	}
	st, err := dk.Stats(ctx, c.ID)
	if err != nil || st.MemUsage == 0 || st.MemLimit != 128<<20 {
		t.Fatalf("stats: %+v %v", st, err)
	}
	var out, errb bytes.Buffer
	if res, err := dk.Exec(ctx, c.ID, docker.ExecSpec{Cmd: []string{"echo", "hello"}}, &out, &errb); err != nil || res.ExitCode != 0 || out.String() != "hello\n" {
		t.Fatalf("exec echo: %+v %v %q", res, err, out.String())
	}
	if res, err := dk.Exec(ctx, c.ID, docker.ExecSpec{Cmd: []string{"sh", "-c", "exit 3"}}, nil, nil); err != nil || res.ExitCode != 3 {
		t.Fatalf("exec exit 3: %+v %v", res, err)
	}

	// the cgroup of the PID is readable on this host (v1 here, v2 in production)
	g, err := docker.CgroupDir("/proc", "/sys/fs/cgroup", info.State.Pid)
	if err != nil {
		t.Skipf("cgroup not resolvable on this host: %v", err)
	}
	if _, mem, err := g.Read(); err != nil || mem == 0 {
		t.Fatalf("cgroup read (v%d): mem=%d err=%v", g.Version, mem, err)
	}

	if err := dk.StopContainer(ctx, c.ID, 3); err != nil {
		t.Fatal(err)
	}
	if info, _ = dk.InspectContainer(ctx, c.ID); info.State.Running {
		t.Fatal("still running after stop")
	}
	if err := dk.RemoveContainer(ctx, c.ID, false, true); err != nil {
		t.Fatal(err)
	}
}

// procExists reports whether a host process has exactly this argv.
func procExists(argv ...string) bool {
	want := strings.Join(argv, "\x00") + "\x00"
	ents, _ := os.ReadDir("/proc")
	for _, e := range ents {
		if _, err := strconv.Atoi(e.Name()); err != nil {
			continue
		}
		b, err := os.ReadFile(filepath.Join("/proc", e.Name(), "cmdline"))
		if err == nil && string(b) == want {
			return true
		}
	}
	return false
}

func TestRealExecKilledOnCancel(t *testing.T) {
	dk := realClient(t, dockertest.Alpine)
	ctx := context.Background()
	c, err := dk.CreateContainer(ctx, docker.ContainerSpec{Name: dockertest.Unique("brptest-exec"), Image: dockertest.Alpine,
		Labels: dockertest.Labels(t), Cmd: []string{"sleep", "300"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := dk.StartContainer(ctx, c.ID); err != nil {
		t.Fatal(err)
	}

	// `sh -c "sleep 77; true"` forks: killing only the shell would leave the sleep behind.
	ectx, cancel := context.WithCancel(ctx)
	defer cancel()
	type result struct {
		res docker.ExecResult
		err error
	}
	done := make(chan result, 1)
	go func() {
		res, err := dk.Exec(ectx, c.ID, docker.ExecSpec{Cmd: []string{"sh", "-c", "sleep 77; true"}}, nil, nil)
		done <- result{res, err}
	}()
	seen := false
	for range 50 {
		if procExists("sleep", "77") {
			seen = true
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !seen {
		t.Skip("the host's /proc does not show the container's processes")
	}
	cancel()
	select {
	case r := <-done:
		if r.err == nil || ectx.Err() == nil {
			t.Fatalf("Exec after cancel = %+v", r)
		}
		if r.res.Pid <= 0 {
			t.Fatalf("the exec PID was not found (%+v): nothing was killed", r.res)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("Exec did not return after cancel")
	}
	gone := false
	for range 50 {
		if !procExists("sleep", "77") {
			gone = true
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !gone {
		t.Fatal("`sleep 77` is still running after the exec context was cancelled")
	}
	// the container itself is untouched
	if info, err := dk.InspectContainer(ctx, c.ID); err != nil || !info.State.Running {
		t.Fatalf("container after exec kill: %+v %v", info.State, err)
	}
}

func TestRealBuildAndRun(t *testing.T) {
	if testing.Short() {
		t.Skip("build: lento")
	}
	dk := realClient(t, dockertest.Alpine)
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	dir := t.TempDir()
	dockerfile := fmt.Sprintf(`FROM %s
ARG GREETING
RUN test "$GREETING" = "hello"
RUN --mount=type=secret,id=BUILD_TOKEN,required=true test "$(wc -c < /run/secrets/BUILD_TOKEN)" = "12"
RUN echo built-ok > /msg
CMD ["cat", "/msg"]
`, dockertest.Alpine)
	if err := os.WriteFile(filepath.Join(dir, "Dockerfile"), []byte(dockerfile), 0o644); err != nil {
		t.Fatal(err)
	}
	tag := "brpanel-test/" + dockertest.Unique("build") + ":r1"
	var log bytes.Buffer
	dk2 := docker.New("", docker.WithDataDir(t.TempDir()))
	err := dk2.Build(ctx, &log, docker.BuildSpec{
		Dir: dir, Dockerfile: "Dockerfile", Tag: tag, Labels: dockertest.Labels(t),
		Args:      [][2]string{{"GREETING", "hello"}},
		SecretEnv: [][2]string{{"BUILD_TOKEN", "s3cret-value"}},
	})
	if err != nil {
		t.Fatalf("Build: %v\n%s", err, log.String())
	}
	if strings.Contains(log.String(), "s3cret-value") {
		t.Fatalf("secret in the build log:\n%s", log.String())
	}
	t.Cleanup(func() { _, _ = dk.RemoveImage(context.Background(), tag, true) })

	img, err := dk.InspectImage(ctx, tag)
	if err != nil || img.ID == "" || img.Config.Labels["brpanel.test"] != t.Name() {
		t.Fatalf("built image: %+v %v", img, err)
	}
	c, err := dk.CreateContainer(ctx, docker.ContainerSpec{Name: dockertest.Unique("brptest-built"), Image: tag, Labels: dockertest.Labels(t)})
	if err != nil {
		t.Fatal(err)
	}
	if err := dk.StartContainer(ctx, c.ID); err != nil {
		t.Fatal(err)
	}
	if code, err := dk.WaitContainer(ctx, c.ID, "not-running"); err != nil || code != 0 {
		t.Fatalf("wait = %d %v", code, err)
	}
	lines, _ := dk.Logs(ctx, c.ID, docker.LogOpts{})
	if len(lines) != 1 || lines[0].Text != "built-ok" {
		t.Fatalf("logs = %+v", lines)
	}

	// a failing build reports an error and keeps the log
	if err := os.WriteFile(filepath.Join(dir, "Dockerfile"), []byte("FROM "+dockertest.Alpine+"\nRUN exit 5\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	log.Reset()
	if err := dk2.Build(ctx, &log, docker.BuildSpec{Dir: dir, Dockerfile: "Dockerfile", Tag: tag + "-bad"}); err == nil || !strings.Contains(log.String(), "exit 5") && !strings.Contains(log.String(), "did not complete") {
		t.Fatalf("failing build: err=%v log:\n%s", err, log.String())
	}
}

func TestRealComposeConfigAndVersions(t *testing.T) {
	dk := realClient(t)
	ctx := context.Background()
	v, err := dk.ComposeVersion(ctx)
	if err != nil {
		t.Skipf("docker compose not installed: %v", err)
	}
	if !docker.VersionAtLeast(v, "2.24") {
		t.Fatalf("compose %s is older than the supported 2.24", v)
	}
	if bv, err := dk.BuildxVersion(ctx); err != nil || !strings.Contains(bv, "buildx") {
		t.Fatalf("BuildxVersion = %q %v", bv, err)
	}
	dir := t.TempDir()
	file := filepath.Join(dir, "compose.yaml")
	envFile := filepath.Join(dir, "app.env")
	yml := "services:\n  web:\n    image: ${IMG}\n    ports:\n      - \"8080:80\"\n    environment:\n      PASSWORD: ${DBPASS}\n"
	if err := os.WriteFile(file, []byte(yml), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(envFile, []byte("IMG=nginx:alpine\nDBPASS='p$ss'\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var log bytes.Buffer
	model, err := dk.ComposeConfig(ctx, &log, docker.ComposeSpec{Project: "brp-t", Dir: dir, EnvFile: envFile, Files: []string{file}})
	if err != nil {
		t.Fatalf("ComposeConfig: %v\n%s", err, log.String())
	}
	web := model["services"].(map[string]any)["web"].(map[string]any)
	if web["image"] != "nginx:alpine" {
		t.Fatalf("model = %v", model)
	}
	ports := web["ports"].([]any)[0].(map[string]any)
	if ports["target"].(float64) != 80 {
		t.Fatalf("ports = %v", ports)
	}
	// A single-quoted value is literal; `config` prints a literal `$` as `$$` (so the model can be
	// fed back to compose unchanged): the sanitizer must keep that escaping end to end.
	if env := web["environment"].(map[string]any); env["PASSWORD"] != "p$$ss" {
		t.Fatalf("environment = %v", env)
	}
	// an invalid file is an error, not an empty model
	if err := os.WriteFile(file, []byte("services: [oops"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := dk.ComposeConfig(ctx, &log, docker.ComposeSpec{Project: "brp-t", Dir: dir, EnvFile: envFile, Files: []string{file}}); err == nil {
		t.Fatal("ComposeConfig accepted invalid YAML")
	}
}

func TestRealPullPresentImage(t *testing.T) {
	dk := realClient(t, dockertest.Alpine)
	var log bytes.Buffer
	if err := dk.PullImage(context.Background(), dockertest.Alpine, nil, &log); err != nil {
		t.Skipf("registry not reachable from this box: %v", err)
	}
	if !strings.Contains(log.String(), "Baixando a imagem") {
		t.Fatalf("log:\n%s", log.String())
	}
	if err := dk.PullImage(context.Background(), "mirror.gcr.io/library/brpanel-does-not-exist-"+dockertest.Unique("x")+":1", nil, nil); err == nil {
		t.Fatal("pulling a missing repository must fail")
	}
}
