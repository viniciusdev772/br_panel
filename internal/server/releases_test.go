package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/viniciusdev772/br_panel/internal/cli"
	"github.com/viniciusdev772/br_panel/internal/docker"
	"github.com/viniciusdev772/br_panel/internal/docker/dockertest"
	"github.com/viniciusdev772/br_panel/internal/store"
)

// A retired compose release has no image of its own and can still be reverted to (the CLI's
// "apps rollback APP" picks the newest one that can).
func TestReleaseInfoComposeCanRollback(t *testing.T) {
	r := store.Release{Seq: 3, Status: store.ReleaseRetired}
	if !releaseInfo(r, true).CanRollback {
		t.Error("compose release without image should be revertible")
	}
	if releaseInfo(r, false).CanRollback {
		t.Error("image release without image cannot be reverted")
	}
}

// releasesRig is a panel with a Docker app "web" that has two finished versions: v1 retired (its
// image kept) and v2 in service with a running container on the fake daemon.
func releasesRig(t *testing.T) (*Server, http.Handler, *http.Cookie, *dockertest.Server) {
	t.Helper()
	s, h, c, fake, _ := dockerTestServer(t)
	fake.AddRemoteImage("nginx:alpine", dockertest.ImageSpec{ExposedPorts: []string{"80/tcp"}})
	ctx := context.Background()
	dk := fake.Client()
	if err := dk.PullImage(ctx, "nginx:alpine", nil, io.Discard); err != nil {
		t.Fatal(err)
	}
	for _, tag := range []string{"r1", "r2"} {
		if err := dk.TagImage(ctx, "nginx:alpine", "brpanel/web", tag); err != nil {
			t.Fatal(err)
		}
	}
	a := store.App{Name: "web", Port: 3300, Domain: "web.example.com", Replicas: 1, Runtime: store.RuntimeDocker, Branch: "main", Env: "FOO=um",
		Docker: store.DockerSpec{Source: "image", Image: "nginx:alpine", ContainerPort: 80, Stride: 1, HealthTimeout: 1}}
	if err := s.store.Create(a); err != nil {
		t.Fatal(err)
	}
	snap := store.ReleaseSnapshot{Env: "FOO=um", Spec: a.Docker, ContainerPort: 80}
	for i, tag := range []string{"r1", "r2"} {
		rel, err := s.store.BeginRelease("web", "teste", "abcdef1234567890", "mensagem", snap)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.store.FinishRelease(rel.ID, store.ReleaseRetired, "brpanel/web:"+tag, "sha256:x", ""); err != nil {
			t.Fatal(err)
		}
		if i == 1 {
			if err := s.store.ActivateRelease("web", rel.ID, 0, 1, 1); err != nil {
				t.Fatal(err)
			}
		}
	}
	created, err := dk.CreateContainer(ctx, docker.ContainerSpec{Name: "brp-web-r2-0", Image: "brpanel/web:r2",
		Labels: map[string]string{"brpanel.managed": "1", "brpanel.kind": "app", "brpanel.app": "web", "brpanel.release": "2", "brpanel.instance": "0"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := dk.StartContainer(ctx, created.ID); err != nil {
		t.Fatal(err)
	}
	return s, h, c, fake
}

func postForm(t *testing.T, h http.Handler, c *http.Cookie, path string, v url.Values) *httptest.ResponseRecorder {
	t.Helper()
	v.Set("csrf", csrfOf(t, h, "/", c))
	return do(h, "POST", path, v, c)
}

func TestReleaseRoutesNeedSessionAndCSRF(t *testing.T) {
	s, h, c, _ := releasesRig(t)
	for _, path := range []string{"/apps/web/rollback", "/apps/web/release-delete", "/apps/web/exec"} {
		form := url.Values{"seq": {"1"}, "cmd": {"echo oi"}}
		if w := do(h, "POST", path, form); w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/login" {
			t.Errorf("%s sem sessão: %d %s", path, w.Code, w.Header().Get("Location"))
		}
		if w := do(h, "POST", path, form, c); w.Code != http.StatusForbidden {
			t.Errorf("%s sem CSRF: %d", path, w.Code)
		}
		if w := do(h, "GET", path, nil, c); w.Code == http.StatusOK || w.Code == http.StatusSeeOther {
			t.Errorf("GET %s não pode executar nada: %d", path, w.Code)
		}
	}
	if w := do(h, "GET", "/api/apps/web/releases", nil); w.Code != http.StatusSeeOther {
		t.Errorf("API sem sessão: %d", w.Code)
	}
	if rel, _ := s.store.ActiveRelease("web"); rel.Seq != 2 || len(s.store.ListReleases("web", 0)) != 2 {
		t.Error("nada deveria ter mudado")
	}
}

func TestReleasesAPIAndTab(t *testing.T) {
	_, h, c, _ := releasesRig(t)
	var rs []cli.ReleaseInfo
	if err := json.Unmarshal(do(h, "GET", "/api/apps/web/releases", nil, c).Body.Bytes(), &rs); err != nil {
		t.Fatal(err)
	}
	if len(rs) != 2 || rs[0].Seq != 2 || !rs[0].Active || rs[0].CanRollback || rs[1].Seq != 1 || !rs[1].CanRollback || rs[1].Commit != "abcdef1" {
		t.Fatalf("releases = %+v", rs)
	}
	if strings.Contains(do(h, "GET", "/api/apps/web/releases", nil, c).Body.String(), "FOO=") {
		t.Error("o snapshot do env nunca sai na API")
	}
	body := do(h, "GET", "/apps/web", nil, c).Body.String()
	for _, want := range []string{`data-tab="versoes"`, `data-tab="console"`, "Reverter", "console-form", "as imagens e as versões anteriores?"} {
		if !strings.Contains(body, want) {
			t.Errorf("a página do app sem %q", want)
		}
	}
	// A template action written inside a quoted argument is not evaluated: it would reach the page.
	if strings.Contains(body, "{{if") || strings.Contains(body, "{{end") {
		t.Error("a página do app mostra uma ação de template sem avaliar ({{…}})")
	}
}

func TestRollbackAndDeleteRoutes(t *testing.T) {
	s, h, c, _ := releasesRig(t)
	// Refusals come back as a flash on the versions tab.
	for _, tc := range []struct {
		path string
		seq  string
		want string
	}{{"/apps/web/rollback", "2", "já está no ar"}, {"/apps/web/rollback", "abc", "informe o número"}, {"/apps/web/rollback", "7", "não existe"},
		{"/apps/web/release-delete", "2", "no ar"}} {
		w := postForm(t, h, c, tc.path, url.Values{"seq": {tc.seq}})
		loc := w.Header().Get("Location")
		if w.Code != http.StatusSeeOther || !strings.Contains(loc, "Falha") || !strings.HasSuffix(loc, "#versoes") || !strings.Contains(strings.ToLower(mustUnescape(t, loc)), strings.ToLower(tc.want)) {
			t.Errorf("%s seq=%s: %d %s", tc.path, tc.seq, w.Code, loc)
		}
	}
	// A valid rollback starts a run (the gate of the fake fails fast, which is not what is tested).
	w := postForm(t, h, c, "/apps/web/rollback", url.Values{"seq": {"1"}})
	if w.Code != http.StatusSeeOther || strings.Contains(w.Header().Get("Location"), "Falha") {
		t.Fatalf("rollback: %d %s", w.Code, w.Header().Get("Location"))
	}
	waitIdle(t, s, "web")
	if rels := s.store.ListReleases("web", 0); len(rels) != 3 || !strings.Contains(rels[0].Reason, "rollback para v1") {
		t.Errorf("releases = %+v", rels)
	}
	// Delete the retired v1.
	w = postForm(t, h, c, "/apps/web/release-delete", url.Values{"seq": {"1"}})
	if loc := w.Header().Get("Location"); w.Code != http.StatusSeeOther || !strings.Contains(mustUnescape(t, loc), "v1 removida") {
		t.Errorf("delete: %d %s", w.Code, loc)
	}
	if v, _ := s.store.GetRelease("web", 1); v.Status != store.ReleasePruned {
		t.Errorf("v1 = %+v", v)
	}
}

func mustUnescape(t *testing.T, loc string) string {
	t.Helper()
	u, err := url.Parse(loc)
	if err != nil {
		t.Fatal(err)
	}
	return u.Query().Get("msg") + u.Fragment
}

func TestExecRoute(t *testing.T) {
	s, h, c, fake := releasesRig(t)
	_ = fake
	w := postForm(t, h, c, "/apps/web/exec", url.Values{"cmd": {"echo oi; exit 3"}})
	if w.Code != http.StatusOK || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/plain") {
		t.Fatalf("exec: %d %s", w.Code, w.Header().Get("Content-Type"))
	}
	if body := w.Body.String(); !strings.Contains(body, "oi\n") || !strings.HasSuffix(body, "\n[exit 3]\n") {
		t.Errorf("corpo = %q", body)
	}
	// Validation answers 422 with a plain message.
	for _, form := range []url.Values{{"cmd": {""}}, {"cmd": {strings.Repeat("a", 2001)}}, {"cmd": {"ls\x00"}}, {"cmd": {"ls"}, "instance": {"x"}}} {
		if w := postForm(t, h, c, "/apps/web/exec", form); w.Code != http.StatusUnprocessableEntity {
			t.Errorf("%v: %d", form, w.Code)
		}
	}
	// An instance that does not exist is an error line, not a hang.
	w = postForm(t, h, c, "/apps/web/exec", url.Values{"cmd": {"echo a"}, "instance": {"4"}})
	if !strings.Contains(w.Body.String(), "instância 4") || !strings.Contains(w.Body.String(), "[exit 126]") {
		t.Errorf("instância ausente: %q", w.Body.String())
	}
	// The audit event masks KEY=value and credentials in URLs, and keeps 40 characters.
	postForm(t, h, c, "/apps/web/exec", url.Values{"cmd": {"curl https://user:s3cr3t@host/x TOKEN=abc123 echo aaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}})
	var found string
	for _, e := range s.store.Events(20) {
		if e.Kind == "console" {
			found += e.Message + "\n"
		}
	}
	if found == "" || strings.Contains(found, "s3cr3t") || strings.Contains(found, "abc123") || !strings.Contains(found, "TOKEN=***") {
		t.Errorf("auditoria = %q", found)
	}
}

func TestExecIsCutAtTheTimeLimit(t *testing.T) {
	old := execTimeout
	execTimeout = 400 * time.Millisecond
	t.Cleanup(func() { execTimeout = old })
	_, h, c, _ := releasesRig(t)
	start := time.Now()
	w := postForm(t, h, c, "/apps/web/exec", url.Values{"cmd": {"sleep 77"}})
	if !strings.Contains(w.Body.String(), "tempo esgotado") || !strings.HasSuffix(w.Body.String(), "[exit 124]\n") || time.Since(start) > 15*time.Second {
		t.Errorf("após %v: %q", time.Since(start), w.Body.String())
	}
}

func TestExecOutputIsCapped(t *testing.T) {
	_, h, c, fake := releasesRig(t)
	fake.ExecHook = func(container string, cmd []string, stdin string) (string, string, int, bool) {
		return strings.Repeat("x", maxConsoleBytes+5000), "", 0, true
	}
	w := postForm(t, h, c, "/apps/web/exec", url.Values{"cmd": {"gerar"}})
	body := w.Body.String()
	if !strings.Contains(body, "saída cortada") || strings.Count(body, "x") != maxConsoleBytes+1 || // +1: the x of "exit"
		!strings.HasSuffix(body, "[exit 0]\n") {
		t.Errorf("x=%d tail=%q", strings.Count(body, "x"), body[max(0, len(body)-60):])
	}
}

func TestExecRefusesNativeApps(t *testing.T) {
	s, h, c, _ := releasesRig(t)
	if err := s.store.Create(store.App{Name: "nativo", Repo: "https://github.com/o/r", Branch: "main", StartCmd: "x", Port: 3400, Replicas: 1}); err != nil {
		t.Fatal(err)
	}
	if w := postForm(t, h, c, "/apps/nativo/exec", url.Values{"cmd": {"ls"}}); w.Code != http.StatusUnprocessableEntity {
		t.Errorf("exec em app nativo: %d", w.Code)
	}
	if body := do(h, "GET", "/apps/nativo", nil, c).Body.String(); strings.Contains(body, `data-tab="console"`) || strings.Contains(body, `data-tab="versoes"`) {
		t.Error("app nativo não mostra as abas Versões e Console")
	}
}

func TestCLIReleasesRollbackExec(t *testing.T) {
	s, _, _, _ := releasesRig(t)
	run := func(want int, args ...string) (string, string) {
		t.Helper()
		code, out, errs := runCLI(t, s, "", args...)
		if code != want {
			t.Fatalf("%v: código %d (queria %d)\n%s%s", args, code, want, out, errs)
		}
		return out, errs
	}
	out, _ := run(0, "apps", "releases", "web")
	if !strings.Contains(out, "v2") || !strings.Contains(out, "no ar") || !strings.Contains(out, "pode reverter") {
		t.Errorf("releases:\n%s", out)
	}
	out, _ = run(0, "apps", "releases", "web", "--json")
	var rs []cli.ReleaseInfo
	if err := json.Unmarshal([]byte(out), &rs); err != nil || len(rs) != 2 {
		t.Errorf("json: %v %s", err, out)
	}
	out, _ = run(0, "apps", "exec", "web", "--", "echo oi; echo erro 1>&2")
	if !strings.Contains(out, "oi") || strings.Contains(out, "[exit") {
		t.Errorf("exec:\n%s", out)
	}
	_, errs := run(1, "apps", "exec", "web", "--", "exit 3")
	if !strings.Contains(errs, "código 3") {
		t.Errorf("exit 3: %s", errs)
	}
	out, _ = run(0, "apps", "exec", "web", "--json", "--", "exit 0")
	if !strings.Contains(out, `"exit": 0`) {
		t.Errorf("exec json: %s", out)
	}
	run(2, "apps", "rollback", "web") // dangerous: needs --yes
	_, errs = run(1, "apps", "rollback", "web", "2", "--yes")
	if !strings.Contains(errs, "já está no ar") {
		t.Errorf("rollback da atual: %s", errs)
	}
	run(0, "apps", "rollback", "web", "--yes") // default: the newest version that can run again
	waitIdle(t, s, "web")
	if rels := s.store.ListReleases("web", 0); len(rels) != 3 || !strings.Contains(rels[0].Reason, "rollback para v1") {
		t.Errorf("releases = %+v", rels)
	}
	_, errs = run(1, "apps", "exec", "nativo-inexistente", "--", "ls")
	if errs == "" {
		t.Error("app inexistente deve falhar com mensagem")
	}
}
