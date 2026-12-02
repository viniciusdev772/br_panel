package server

import (
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/viniciusdev772/br_panel/internal/docker"
	"github.com/viniciusdev772/br_panel/internal/store"
	"github.com/viniciusdev772/br_panel/internal/templates"
)

func tplPost(t *testing.T, h http.Handler, c *http.Cookie, csrf, id string, v url.Values) *httptestResp {
	t.Helper()
	v.Set("csrf", csrf)
	w := do(h, "POST", "/templates/"+id, v, c)
	return &httptestResp{Code: w.Code, Body: w.Body.String(), Loc: w.Header().Get("Location")}
}

type httptestResp struct {
	Code      int
	Body, Loc string
}

func TestTemplatesInstallDockerRuntime(t *testing.T) {
	// The app images are not registered in the fake daemon: the first deploy fails fast, which is
	// all these tests need (they check what the install created, not the running container).
	s, h, c, _ := dbDockerServer(t)
	csrf := csrfOf(t, h, "/templates", c)

	// The catalog and the form show both runtimes.
	body := do(h, "GET", "/templates", nil, c).Body.String()
	for _, want := range []string{"Vaultwarden", "WordPress", "chip"} {
		if !strings.Contains(body, want) {
			t.Errorf("/templates sem %q", want)
		}
	}
	if strings.Contains(body, "sem precisar de Docker") {
		t.Error("o texto ainda diz que não precisa de Docker")
	}
	if b := do(h, "GET", "/templates/n8n", nil, c).Body.String(); !strings.Contains(b, `name="runtime"`) || !strings.Contains(b, "Contêiner Docker") {
		t.Error("n8n deveria oferecer a escolha de como rodar")
	}
	if b := do(h, "GET", "/templates/vaultwarden", nil, c).Body.String(); !strings.Contains(b, `type="hidden" name="runtime" value="docker"`) {
		t.Error("vaultwarden só roda em Docker")
	}

	// Docker-only template without a domain: the strategy is recreate, no host folders.
	if r := tplPost(t, h, c, csrf, "it-tools", url.Values{"name": {"ferramentas"}}); r.Code != http.StatusSeeOther {
		t.Fatalf("instalar it-tools: %d %s", r.Code, r.Body)
	}
	waitIdle(t, s, "ferramentas")
	a, _ := s.store.Get("ferramentas")
	if !a.IsDocker() || a.Docker.Source != "image" || a.Docker.Image != "corentinth/it-tools:2024.10.22-7ca5933" || a.Docker.ContainerPort != 80 ||
		a.Docker.Strategy != "recreate" || a.Repo != "" || a.Kind != "Template: IT Tools" || a.Port == 0 {
		t.Fatalf("app: %+v", a)
	}

	// Both runtimes: the container form with a domain keeps blue/green and absolute mounts.
	if r := tplPost(t, h, c, csrf, "n8n", url.Values{"name": {"flows"}, "domain": {"flows.example.com"}, "runtime": {"docker"}}); r.Code != http.StatusSeeOther {
		t.Fatalf("instalar n8n em Docker: %d %s", r.Code, r.Body)
	}
	waitIdle(t, s, "flows")
	n, _ := s.store.Get("flows")
	if !n.IsDocker() || n.Docker.Image != "n8nio/n8n:2.50.6" || n.Docker.Strategy != "" || n.Docker.User != "1000:1000" || n.Docker.HealthPath != "/healthz" {
		t.Fatalf("n8n: %+v", n.Docker)
	}
	if n.Slots() != 2 || n.Port == 0 {
		t.Errorf("reserva de portas: %d slots, porta %d", n.Slots(), n.Port)
	}
	for _, want := range []string{"N8N_ENCRYPTION_KEY=", "WEBHOOK_URL=https://flows.example.com/"} {
		if !strings.Contains(n.Env, want) {
			t.Errorf("faltou %q:\n%s", want, n.Env)
		}
	}
	if strings.Contains(n.Env, "TPL_VERSION") {
		t.Error("contêiner não usa TPL_VERSION")
	}
	if m := s.store.ListMounts("flows"); len(m) != 1 || m[0].Kind != store.MountVolume || m[0].Target != "/home/node/.n8n" {
		t.Errorf("armazenamento: %+v", m)
	}

	// A template that needs a database creates it, points the variable at it and waits for it.
	if r := tplPost(t, h, c, csrf, "umami", url.Values{"name": {"stats"}}); r.Code != http.StatusSeeOther {
		t.Fatalf("instalar umami: %d %s", r.Code, r.Body)
	}
	waitDBReady(t, s, "stats-pg")
	waitIdle(t, s, "stats")
	d, ok := s.store.GetDatabase("stats-pg")
	if !ok || d.Runtime != store.RuntimeDocker || d.Kind != "postgres" {
		t.Fatalf("banco: %+v %v", d, ok)
	}
	if u, _ := s.store.Get("stats"); !strings.Contains(u.Env, "DATABASE_URL=${{stats-pg.URL}}") || !strings.Contains(u.Env, "APP_SECRET=") {
		t.Errorf("env do umami:\n%s", u.Env)
	}

	// Compose template.
	if r := tplPost(t, h, c, csrf, "wordpress", url.Values{"name": {"blog"}, "domain": {"blog.example.com"}}); r.Code != http.StatusSeeOther {
		t.Fatalf("instalar wordpress: %d %s", r.Code, r.Body)
	}
	waitIdle(t, s, "blog")
	w, _ := s.store.Get("blog")
	if w.Docker.Source != "compose" || w.Docker.ComposeService != "wordpress" || w.Docker.ComposePort != 80 || w.Docker.Strategy != "recreate" ||
		!strings.Contains(w.Docker.ComposeInline, "wordpress:6.9-apache") || !strings.Contains(w.Env, "DB_PASSWORD=") {
		t.Errorf("wordpress: %+v\n%s", w.Docker, w.Env)
	}

	// Refusals leave nothing behind.
	before := s.store.CountApps()
	for name, tc := range map[string]struct {
		id string
		v  url.Values
	}{
		"execução inválida":        {"n8n", url.Values{"name": {"x1"}, "runtime": {"podman"}}},
		"systemd não existe":       {"vaultwarden", url.Values{"name": {"x1"}, "runtime": {"systemd"}}},
		"versão perigosa":          {"vaultwarden", url.Values{"name": {"x1"}, "version": {"1;rm -rf /"}}},
		"nome repetido":            {"it-tools", url.Values{"name": {"ferramentas"}}},
		"banco com nome em uso":    {"umami", url.Values{"name": {"stats"}}},
		"domínio em uso":           {"vaultwarden", url.Values{"name": {"senhas"}, "domain": {"flows.example.com"}}},
		"nome longo demais p/ DB":  {"umami", url.Values{"name": {strings.Repeat("a", 31)}}},
		"nome de banco já ocupado": {"umami", url.Values{"name": {"flows"}, "runtime": {"docker"}}},
	} {
		if r := tplPost(t, h, c, csrf, tc.id, tc.v); r.Code != http.StatusUnprocessableEntity {
			t.Errorf("%s: %d", name, r.Code)
		}
	}
	if s.store.CountApps() != before || len(s.store.ListDatabases()) != 1 {
		t.Errorf("apps %d (antes %d), bancos %d", s.store.CountApps(), before, len(s.store.ListDatabases()))
	}

	// From the CLI.
	if code, out, errs := runCLI(t, s, "", "templates", "list"); code != 0 || !strings.Contains(out, "vaultwarden") || !strings.Contains(out, "systemd/docker") {
		t.Errorf("templates list: %d %q %q", code, out, errs)
	}
	if code, out, errs := runCLI(t, s, "", "templates", "show", "umami"); code != 0 || !strings.Contains(out, "postgres") || !strings.Contains(out, "docker") {
		t.Errorf("templates show: %d %q %q", code, out, errs)
	}
	if code, out, errs := runCLI(t, s, "", "templates", "install", "it-tools", "--name", "cli-tools", "--runtime", "docker"); code != 0 || !strings.Contains(out, "OK:") {
		t.Errorf("install docker: %d %q %q", code, out, errs)
	}
	waitIdle(t, s, "cli-tools")
	if code, _, errs := runCLI(t, s, "", "templates", "install", "n8n", "--name", "outro", "--runtime", "podman"); code != 1 || !strings.Contains(errs, "execução inválida") {
		t.Errorf("runtime inválido: %d %q", code, errs)
	}

	// The same template as a systemd service still works from the same form. "apps" becomes a
	// file so that the deploy that follows fails at once instead of running npm.
	apps := filepath.Join(s.cfg.DataDir, "apps")
	if err := os.RemoveAll(apps); err != nil || os.WriteFile(apps, nil, 0o600) != nil {
		t.Fatal("preparo do teste")
	}
	if r := tplPost(t, h, c, csrf, "n8n", url.Values{"name": {"flows2"}, "runtime": {"systemd"}}); r.Code != http.StatusSeeOther {
		t.Fatalf("n8n systemd: %d", r.Code)
	}
	waitIdle(t, s, "flows2")
	if f, _ := s.store.Get("flows2"); f.IsDocker() || f.Repo != "template:n8n" {
		t.Errorf("flows2: %+v", f)
	}
}

func TestTemplatesInstallDockerWithoutDaemon(t *testing.T) {
	s, h := newTestServer(t)
	c := setup(t, s, h, nil)
	s.dep.Docker = docker.Factory(func() string { return filepath.Join(t.TempDir(), "nao-existe.sock") })
	csrf := csrfOf(t, h, "/templates", c)
	r := tplPost(t, h, c, csrf, "it-tools", url.Values{"name": {"x1"}})
	if r.Code != http.StatusUnprocessableEntity || !strings.Contains(r.Body, "Docker não está instalado") || s.store.CountApps() != 0 {
		t.Errorf("sem daemon: %d apps=%d", r.Code, s.store.CountApps())
	}
}

func TestTemplatePlanDockerMounts(t *testing.T) {
	s, _ := newTestServer(t)
	cases := []struct {
		name  string
		m     templates.DockerMount
		okay  bool
		wantK string
	}{
		{"volume", templates.DockerMount{Name: "data", Target: "/data"}, true, store.MountVolume},
		{"arquivo de configuração", templates.DockerMount{Name: "conf", Target: "/etc/app/app.conf", Content: "a=1\n"}, true, store.MountFile},
		{"alvo relativo", templates.DockerMount{Name: "data", Target: "data"}, false, ""},
		{"socket do Docker", templates.DockerMount{Name: "sock", Target: "/var/run/docker.sock"}, false, ""},
		{"sistema do contêiner", templates.DockerMount{Name: "p", Target: "/proc/x"}, false, ""},
	}
	for _, tc := range cases {
		a := store.App{Name: "app", Env: "A=1"}
		var mounts []store.Mount
		plan := templates.Plan{Runtime: templates.RuntimeDocker, Docker: &templates.DockerPlan{Image: "nginx:1.27", Port: 80, Mounts: []templates.DockerMount{tc.m}}}
		err := s.planDocker(&a, plan, &mounts)
		// Without a daemon the final readiness check may fail; the mount checks come before it.
		if tc.okay {
			if len(mounts) != 1 || mounts[0].Kind != tc.wantK {
				t.Errorf("%s: %+v (err %v)", tc.name, mounts, err)
			}
		} else if err == nil || len(mounts) != 0 {
			t.Errorf("%s deveria ser recusado: %v", tc.name, err)
		}
	}
}
