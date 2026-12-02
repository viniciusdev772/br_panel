package deploy

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/viniciusdev772/br_panel/internal/docker"
	"github.com/viniciusdev772/br_panel/internal/docker/dockertest"
	"github.com/viniciusdev772/br_panel/internal/store"
)

var testSnapLimits = snapLimits{bytes: composeFilesMaxBytes, entries: composeFilesMaxEntries}

func writeTree(t *testing.T, base string, files map[string]string) {
	t.Helper()
	for name, body := range files {
		p := filepath.Join(base, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// snapModel is a sanitized model that reads the checkout in every way compose can, plus paths
// that belong to the panel (a volume folder, a file mount) and a build context.
func snapModel(src, volumes, files string) map[string]any {
	j := func(p ...string) string { return filepath.Join(p...) }
	raw := `{
 "services": {
  "web": {
   "image": "nginx:alpine",
   "build": {"context": "` + j(src, "ctx") + `"},
   "volumes": [
    {"type": "bind", "source": "` + j(src, "config") + `", "target": "/cfg", "read_only": true},
    {"type": "bind", "source": "` + j(src, "config", "a") + `", "target": "/a", "read_only": true},
    {"type": "bind", "source": "` + j(src, "missing") + `", "target": "/m", "read_only": true},
    {"type": "bind", "source": "` + j(volumes, "data") + `", "target": "/data", "read_only": false},
    {"type": "bind", "source": "` + j(files, "1") + `", "target": "/f", "read_only": true},
    {"type": "tmpfs", "target": "/tmp"}
   ],
   "env_file": [{"path": "` + j(src, "app.env") + `"}, {"path": "` + j(src, "opt.env") + `", "required": false}, "` + j(src, "plain.env") + `"]
  }
 },
 "secrets": {"s": {"name": "brp-app_s", "file": "` + j(src, "sec.txt") + `"}},
 "configs": {"c": {"name": "brp-app_c", "file": "` + j(src, "cfg.txt") + `"}}
}`
	var m map[string]any
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		panic(err)
	}
	return m
}

func modelPaths(m map[string]any) []string {
	var out []string
	_ = docker.RewriteHostPaths(m, func(p string) (string, error) { out = append(out, p); return p, nil })
	return out
}

// The model of a release points into its own copy, and a later change of the checkout (a folder
// swapped for a link to "/", an env file rewritten) changes nothing the release mounts or reads.
func TestComposeSnapshotPointsModelAtTheRelease(t *testing.T) {
	base := t.TempDir()
	src, dest := filepath.Join(base, "src"), filepath.Join(base, "compose", "files-1")
	volumes, files := filepath.Join(base, "volumes"), filepath.Join(base, "files")
	writeTree(t, src, map[string]string{"config/a": "v1", "config/sub/b": "b1", "app.env": "A=1\n", "plain.env": "P=1\n",
		"sec.txt": "segredo-1", "cfg.txt": "cfg-1", "ctx/Dockerfile": "FROM x\n", "other/big": "not referenced"})
	if err := os.Chmod(filepath.Join(src, "config", "a"), 0o640); err != nil {
		t.Fatal(err)
	}
	m := snapModel(src, volumes, files)
	st, err := snapshotComposeFiles(m, src, dest, testSnapLimits)
	if err != nil {
		t.Fatal(err)
	}
	if st.entries == 0 || st.bytes == 0 {
		t.Errorf("stats %+v", st)
	}
	for _, p := range modelPaths(m) {
		if under(src, p) {
			t.Errorf("the model still reads the checkout: %s", p)
		}
	}
	web := m["services"].(map[string]any)["web"].(map[string]any)
	vols := web["volumes"].([]any)
	src0 := func(i int) string { return vols[i].(map[string]any)["source"].(string) }
	if src0(0) != filepath.Join(dest, "config") || src0(1) != filepath.Join(dest, "config", "a") || src0(2) != filepath.Join(dest, "missing") {
		t.Errorf("binds not rewritten: %v", vols)
	}
	if src0(3) != filepath.Join(volumes, "data") || src0(4) != filepath.Join(files, "1") {
		t.Errorf("the panel's own folders must stay: %v", vols)
	}
	if ctx := web["build"].(map[string]any)["context"]; ctx != filepath.Join(src, "ctx") {
		t.Errorf("the build context is only read by this release's build: %v", ctx)
	}
	if _, err := os.Stat(filepath.Join(dest, "other")); err == nil {
		t.Error("files the model does not reference must not be copied")
	}
	if _, err := os.Stat(filepath.Join(dest, "ctx")); err == nil {
		t.Error("the build context must not be copied")
	}
	if fi, err := os.Stat(filepath.Join(dest, "config", "a")); err != nil || fi.Mode().Perm() != 0o640 {
		t.Errorf("mode not kept: %v %v", fi, err)
	}

	// A later deploy rewrites the checkout: config becomes a link to "/", the env file changes.
	if err := os.Rename(filepath.Join(src, "config"), filepath.Join(src, "config.old")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/", filepath.Join(src, "config")); err != nil {
		t.Fatal(err)
	}
	writeTree(t, src, map[string]string{"app.env": "A=2\n", "sec.txt": "segredo-2"})
	if fi, err := os.Lstat(src0(0)); err != nil || !fi.IsDir() {
		t.Fatalf("the release's bind source must stay a real folder: %v %v", fi, err)
	}
	for p, want := range map[string]string{
		src0(1):                            "v1",
		filepath.Join(src0(0), "sub", "b"): "b1",
		web["env_file"].([]any)[0].(map[string]any)["path"].(string):         "A=1\n",
		web["env_file"].([]any)[2].(string):                                  "P=1\n",
		m["secrets"].(map[string]any)["s"].(map[string]any)["file"].(string): "segredo-1",
		m["configs"].(map[string]any)["c"].(map[string]any)["file"].(string): "cfg-1",
	} {
		b, err := os.ReadFile(p)
		if err != nil || string(b) != want {
			t.Errorf("%s = %q, %v; want %q", p, b, err, want)
		}
	}
	if opt := web["env_file"].([]any)[1].(map[string]any)["path"]; opt != filepath.Join(dest, "opt.env") {
		t.Errorf("a missing optional env file must still move to the release: %v", opt)
	}
}

func TestComposeSnapshotRefusesLinksAndSpecialFiles(t *testing.T) {
	cases := []struct {
		name  string
		setup func(t *testing.T, src string)
		want  string
	}{
		{"link inside a bound folder", func(t *testing.T, src string) {
			if err := os.Symlink("/etc", filepath.Join(src, "config", "x")); err != nil {
				t.Fatal(err)
			}
		}, "atalho"},
		{"link in a deeper folder", func(t *testing.T, src string) {
			if err := os.Symlink("../../../..", filepath.Join(src, "config", "sub", "up")); err != nil {
				t.Fatal(err)
			}
		}, "atalho"},
		{"env file is a link", func(t *testing.T, src string) {
			_ = os.Remove(filepath.Join(src, "app.env"))
			if err := os.Symlink("/etc/passwd", filepath.Join(src, "app.env")); err != nil {
				t.Fatal(err)
			}
		}, "atalho"},
		{"secret is a link", func(t *testing.T, src string) {
			_ = os.Remove(filepath.Join(src, "sec.txt"))
			if err := os.Symlink("sec2.txt", filepath.Join(src, "sec.txt")); err != nil {
				t.Fatal(err)
			}
		}, "atalho"},
		{"bound folder is a link", func(t *testing.T, src string) {
			if err := os.RemoveAll(filepath.Join(src, "config")); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink("/", filepath.Join(src, "config")); err != nil {
				t.Fatal(err)
			}
		}, "atalho"},
		{"named pipe inside a bound folder", func(t *testing.T, src string) {
			if err := syscall.Mkfifo(filepath.Join(src, "config", "fifo"), 0o644); err != nil {
				t.Skip("mkfifo:", err)
			}
		}, "não é um arquivo comum"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			base := t.TempDir()
			src, dest := filepath.Join(base, "src"), filepath.Join(base, "files-1")
			writeTree(t, src, map[string]string{"config/a": "v1", "config/sub/b": "b", "app.env": "A=1\n", "plain.env": "P=1\n",
				"sec.txt": "s", "sec2.txt": "s2", "cfg.txt": "c"})
			tc.setup(t, src)
			m := snapModel(src, filepath.Join(base, "volumes"), filepath.Join(base, "files"))
			_, err := snapshotComposeFiles(m, src, dest, testSnapLimits)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("want an error with %q, got %v", tc.want, err)
			}
			if _, err := os.Stat(dest); err == nil {
				t.Error("a refused copy must leave nothing behind")
			}
		})
	}
}

func TestComposeSnapshotCaps(t *testing.T) {
	for _, tc := range []struct {
		lim  snapLimits
		want string
	}{
		{snapLimits{bytes: 4, entries: 100}, "MiB"},
		{snapLimits{bytes: 1 << 20, entries: 3}, "itens"},
	} {
		base := t.TempDir()
		src, dest := filepath.Join(base, "src"), filepath.Join(base, "files-1")
		writeTree(t, src, map[string]string{"config/a": "0123456789", "config/sub/b": "b", "app.env": "A=1\n", "plain.env": "P=1\n",
			"sec.txt": "s", "cfg.txt": "c"})
		m := snapModel(src, filepath.Join(base, "volumes"), filepath.Join(base, "files"))
		if _, err := snapshotComposeFiles(m, src, dest, tc.lim); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("limits %+v: want %q, got %v", tc.lim, tc.want, err)
		}
		if _, err := os.Stat(dest); err == nil {
			t.Errorf("limits %+v: a refused copy must leave nothing behind", tc.lim)
		}
	}
	if composeFilesMaxBytes != 256<<20 {
		t.Errorf("cap = %d", composeFilesMaxBytes)
	}
}

// Dropping releases removes their folders, except one a remaining model (a rollback release
// runs its target's model) still reads.
func TestComposeSweepRemovesReleaseFiles(t *testing.T) {
	r := newComposeRig(t)
	a := r.create(t, composeApp())
	cdir := r.d.composeDir("app")
	modelOf := func(files string) []byte {
		return []byte(`{"services":{"web":{"image":"nginx:alpine","volumes":[{"type":"bind","source":"` +
			filepath.Join(cdir, files, "config") + `","target":"/cfg","read_only":true}]}}}`)
	}
	for i := 1; i <= 2; i++ {
		rel, err := r.st.BeginRelease("app", "teste", "", "", store.ReleaseSnapshot{})
		if err != nil {
			t.Fatal(err)
		}
		if err := r.st.FinishRelease(rel.ID, store.ReleaseRetired, "", "", ""); err != nil {
			t.Fatal(err)
		}
		writeTree(t, filepath.Join(cdir, filepath.Base(r.d.composeFiles("app", i))), map[string]string{"config/a": "x"})
	}
	// v2 is a rollback to v1: it runs v1's model, so it reads files-1.
	for i, files := range []string{"files-1", "files-1"} {
		if err := os.WriteFile(r.d.composeModel("app", i+1), modelOf(files), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if got := r.d.composeFilesUsed("app", 2); len(got) != 1 || got[0] != r.d.composeFiles("app", 1) {
		t.Fatalf("files used by v2 = %v", got)
	}
	ctx := context.Background()
	if err := r.d.DeleteRelease(ctx, a, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(r.d.composeFiles("app", 1)); err != nil {
		t.Fatal("files-1 is still read by v2's model and must stay")
	}
	if _, err := os.Stat(r.d.composeModel("app", 1)); err == nil {
		t.Error("model-1 should be gone")
	}
	if err := r.d.DeleteRelease(ctx, a, 2); err != nil {
		t.Fatal(err)
	}
	for _, seq := range []int{1, 2} {
		if _, err := os.Stat(r.d.composeFiles("app", seq)); err == nil {
			t.Errorf("files-%d should be gone", seq)
		}
	}
}

// gitCommit replaces files of a test repository (a "" body makes path a link to "/") and commits.
func gitCommit(t *testing.T, repo string, files map[string]string) {
	t.Helper()
	for name, body := range files {
		p := filepath.Join(repo, name)
		if err := os.RemoveAll(p); err != nil {
			t.Fatal(err)
		}
		if body == "" {
			if err := os.Symlink("/", p); err != nil {
				t.Fatal(err)
			}
			continue
		}
		writeTree(t, repo, map[string]string{name: body})
	}
	for _, args := range [][]string{{"add", "-A"}, {"-c", "user.email=t@example.com", "-c", "user.name=t", "commit", "-q", "-m", "y"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
}

// The finding's scenario on the fake daemon: v1 binds ./config; the next commit turns config into
// a link to "/" and its deploy is refused, but the checkout keeps the link. v1's model (used by
// reconcile, rollback and the restore of a failed deploy) never names the checkout.
func TestComposeReleaseIgnoresALaterCheckout(t *testing.T) {
	hasGit(t)
	r := newComposeRig(t)
	r.seed(t)
	r.d.gitProtocols = "file:https:ssh"
	repo := gitRepo(t, map[string]string{"compose.yaml": "services: {}\n", "config/a": "v1", "app.env": "A=1\n"}, nil)
	src := r.d.Paths.SrcDir("app")
	cfg := strings.Replace(composeConfigJSON, `"environment": {"PW": "${PW}"},`, `"environment": {"PW": "${PW}"},
    "volumes": [{"type":"bind","source":"`+filepath.Join(src, "config")+`","target":"/cfg","read_only":true,"bind":{}}],
    "env_file": [{"path":"`+filepath.Join(src, "app.env")+`"}],`, 1)
	if err := os.WriteFile(filepath.Join(r.calls, "config.json"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	app := composeApp()
	app.Docker.ComposeInline, app.Repo = "", repo
	r.create(t, app)
	if log, err := r.deploy(t, "app"); err != nil {
		t.Fatalf("deploy 1: %v\n%s", err, log)
	}
	raw, err := os.ReadFile(r.d.composeModel("app", 1))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), src) || !strings.Contains(string(raw), r.d.composeFiles("app", 1)) {
		t.Fatalf("model-1 must read files-1, never the checkout:\n%s", raw)
	}

	gitCommit(t, repo, map[string]string{"config": "", "app.env": "A=2\n"})
	log, err := r.deploy(t, "app")
	if err == nil || !strings.Contains(err.Error(), "atalho") {
		t.Fatalf("deploy 2 must be refused by the sanitizer: %v\n%s", err, log)
	}
	if fi, err := os.Lstat(filepath.Join(src, "config")); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("the test needs the checkout to keep the link: %v %v", fi, err)
	}
	if b, err := os.ReadFile(filepath.Join(r.d.composeFiles("app", 1), "config", "a")); err != nil || string(b) != "v1" {
		t.Fatalf("v1's copy: %q %v", b, err)
	}
	if b, err := os.ReadFile(filepath.Join(r.d.composeFiles("app", 1), "app.env")); err != nil || string(b) != "A=1\n" {
		t.Fatalf("v1's env file: %q %v", b, err)
	}
	if rel, _ := r.st.ActiveRelease("app"); rel.Seq != 1 {
		t.Fatalf("active = v%d", rel.Seq)
	}
}

// Real daemon: v1 binds ./config and reads app.env; the next commit makes config a link to "/"
// and changes app.env. That deploy is refused, yet a restart of v1's container and a recreation
// by reconcile (compose reads the env file again) still see v1's files.
func TestRealComposeReleaseIgnoresALaterCheckout(t *testing.T) {
	hasGit(t)
	dk := dockertest.RequireDaemon(t)
	dockertest.RealImage(t, dk, realAlpine)
	d, st := realComposeDeployer(t, dk)
	r := &dockerRig{d: d, st: st}
	repo := gitRepo(t, map[string]string{
		"compose.yaml": "services:\n  w:\n    image: " + realAlpine + "\n    command: ['sleep','3000']\n    env_file: [app.env]\n    volumes: ['./config:/cfg:ro']\n",
		"config/a":     "v1", "app.env": "A=1\n"}, nil)
	name := dockertest.Unique("snap")
	a := store.App{Name: name, Repo: repo, Branch: "main", Replicas: 1, Port: freePair(t), Runtime: store.RuntimeDocker,
		Docker: store.DockerSpec{Source: "compose", Strategy: store.DockerStrategyRecreate, Stride: 1, HealthTimeout: 60}}
	if err := st.Create(a); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Remove(name) })
	if log, err := r.deploy(t, name); err != nil {
		t.Fatalf("deploy 1: %v\n%s", err, log)
	}
	look := func() string {
		t.Helper()
		id := projectContainers(t, dk, composeProject(name))["w"]
		out, err := exec.Command("docker", "exec", id, "sh", "-c", `cat /cfg/a; echo " A=$A"; ls /cfg`).CombinedOutput()
		if err != nil {
			t.Fatalf("docker exec: %v %s", err, out)
		}
		return string(out)
	}
	if got := look(); !strings.HasPrefix(got, "v1 A=1") {
		t.Fatalf("v1 sees %q", got)
	}

	gitCommit(t, repo, map[string]string{"config": "", "app.env": "A=2\n"})
	if log, err := r.deploy(t, name); err == nil {
		t.Fatalf("deploy 2 must be refused:\n%s", log)
	}
	id := projectContainers(t, dk, composeProject(name))["w"]
	if out, err := exec.Command("docker", "restart", "-t", "1", id).CombinedOutput(); err != nil {
		t.Fatalf("restart: %v %s", err, out)
	}
	if got := look(); !strings.HasPrefix(got, "v1 A=1") || strings.Contains(got, "etc") {
		t.Fatalf("after a restart v1 sees %q (the host / leaked into the container)", got)
	}
	// The containers vanish; reconcile recreates them from v1's model (compose reads env files again).
	if out, err := exec.Command("docker", "rm", "-f", id).CombinedOutput(); err != nil {
		t.Fatalf("rm: %v %s", err, out)
	}
	rel, _ := st.ActiveRelease(name)
	d.reconcileCompose(context.Background(), dk, mustApp(t, st, name), rel)
	if got := look(); !strings.HasPrefix(got, "v1 A=1") || strings.Contains(got, "etc") {
		t.Fatalf("after reconcile v1 sees %q", got)
	}
}
