package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/viniciusdev772/br_panel/internal/cli"
	"github.com/viniciusdev772/br_panel/internal/store"
)

func TestProjectRoutesRequireSessionAndCSRF(t *testing.T) {
	s, h := newTestServer(t)
	c := setup(t, s, h, nil)
	if err := s.store.CreateProject(store.Project{Name: "loja"}); err != nil {
		t.Fatal(err)
	}
	if err := s.store.Create(store.App{Name: "web", Repo: "https://github.com/o/r", Branch: "main", StartCmd: "x", Port: 3001}); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"/api/v1/projects", "/api/v1/projects/loja"} {
		if w := do(h, "GET", p, nil); w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/login" {
			t.Errorf("GET %s sem sessão: %d", p, w.Code)
		}
	}
	posts := map[string]url.Values{
		"/projects":             {"name": {"outro"}},
		"/projects/loja/edit":   {"title": {"x"}},
		"/projects/loja/delete": {},
		"/projects/loja/add":    {"service": {"web"}},
		"/projects/loja/remove": {"service": {"web"}},
	}
	for p, form := range posts {
		if w := do(h, "POST", p, form); w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/login" {
			t.Errorf("POST %s sem sessão: %d", p, w.Code)
		}
		if w := do(h, "POST", p, form, c); w.Code != http.StatusForbidden {
			t.Errorf("POST %s sem CSRF: %d", p, w.Code)
		}
	}
	if _, ok := s.store.GetProject("outro"); ok {
		t.Error("projeto criado sem CSRF")
	}
	if p, _ := s.store.GetProject("loja"); p.Title != "" {
		t.Error("projeto editado sem CSRF")
	}
	if a, _ := s.store.Get("web"); a.Project != "" {
		t.Error("app movida sem CSRF")
	}
	if w := do(h, "GET", "/projects/loja/delete", nil, c); w.Code == http.StatusSeeOther {
		t.Error("GET não pode excluir")
	}
	if _, ok := s.store.GetProject("loja"); !ok {
		t.Fatal("o projeto não pode sumir sem POST com CSRF")
	}
}

func TestProjectsLifecycle(t *testing.T) {
	s, h := newTestServer(t)
	c := setup(t, s, h, nil)
	csrf := csrfOf(t, h, "/projects", c)
	post := func(path string, v url.Values) *httptest.ResponseRecorder {
		v.Set("csrf", csrf)
		return do(h, "POST", path, v, c)
	}
	listJSON := func() cli.ProjectList {
		t.Helper()
		w := do(h, "GET", "/api/v1/projects", nil, c)
		var l cli.ProjectList
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &l) != nil {
			t.Fatalf("lista: %d %s", w.Code, w.Body.String())
		}
		return l
	}

	// An empty panel answers empty lists, never null.
	if body := do(h, "GET", "/api/v1/projects", nil, c).Body.String(); !strings.Contains(body, `"projects":[]`) ||
		!strings.Contains(body, `"unassigned":{"apps":[],"databases":[]}`) {
		t.Errorf("lista vazia: %s", body)
	}

	// Malicious or invalid input is refused before anything is stored.
	for name, v := range map[string]url.Values{
		"nome vazio":        {},
		"nome com barra":    {"name": {"../etc"}},
		"nome com shell":    {"name": {"loja;rm -rf /"}},
		"nome maiúsculo":    {"name": {"Loja"}},
		"nome com espaço":   {"name": {"lo ja"}},
		"título longo":      {"name": {"loja"}, "title": {strings.Repeat("a", 61)}},
		"título com escape": {"name": {"loja"}, "title": {"x\x1b[31m"}},
		"título bidi":       {"name": {"loja"}, "title": {"x‮y"}},
		"descrição longa":   {"name": {"loja"}, "description": {strings.Repeat("d", 301)}},
	} {
		if w := post("/projects", v); w.Code != http.StatusUnprocessableEntity {
			t.Errorf("%s: %d %s", name, w.Code, w.Body.String())
		}
	}
	if len(s.store.ListProjects()) != 0 {
		t.Fatal("nada deveria ter sido criado")
	}

	w := post("/projects", url.Values{"name": {"loja"}, "title": {"  Loja da Ana  "}, "description": {"Site, API\r\ne banco"}})
	if w.Code != http.StatusSeeOther || !strings.HasPrefix(w.Header().Get("Location"), "/projects/loja?msg=") {
		t.Fatalf("criar: %d %s", w.Code, w.Header().Get("Location"))
	}
	if p, _ := s.store.GetProject("loja"); p.Title != "Loja da Ana" || p.Description != "Site, API\ne banco" {
		t.Errorf("projeto: %+v", p)
	}
	if w := post("/projects", url.Values{"name": {"loja"}}); w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "já existe") {
		t.Errorf("nome repetido: %d %s", w.Code, w.Body.String())
	}
	if w := post("/projects", url.Values{"name": {"blog"}}); w.Code != http.StatusSeeOther {
		t.Fatalf("criar blog: %d", w.Code)
	}

	// Services: an app and a database (one name space, so no kind is needed).
	if err := s.store.Create(store.App{Name: "loja", Repo: "https://github.com/o/r", Branch: "main", StartCmd: "x", Port: 3001, Env: "SEGREDO=1"}); err != nil {
		t.Fatal(err) // a project may share its name with an app
	}
	if err := s.store.CreateDatabase(store.Database{Name: "pg", Kind: "postgres", Port: 5433, Username: "u", Password: "senha-de-exemplo", DBName: "app"}); err != nil {
		t.Fatal(err)
	}
	s.store.SetDatabaseStatus("pg", store.DBFailed)
	if w := post("/projects/loja/add", url.Values{"service": {"loja"}}); w.Code != http.StatusSeeOther || strings.Contains(w.Header().Get("Location"), "Falha") {
		t.Fatalf("pôr a app: %d %s", w.Code, w.Header().Get("Location"))
	}
	if w := post("/projects/blog/add", url.Values{"service": {"pg"}, "kind": {"database"}}); w.Code != http.StatusSeeOther {
		t.Fatalf("pôr o banco no blog: %d", w.Code)
	}
	// Moving from another project is allowed.
	w = post("/projects/loja/add", url.Values{"service": {"pg"}})
	if w.Code != http.StatusSeeOther || !strings.Contains(w.Header().Get("Location"), "blog") {
		t.Fatalf("mudar o banco de projeto: %d %s", w.Code, w.Header().Get("Location"))
	}
	if d, _ := s.store.GetDatabase("pg"); d.Project != "loja" {
		t.Errorf("banco: %q", d.Project)
	}
	for name, v := range map[string]url.Values{
		"serviço inexistente": {"service": {"nada"}},
		"serviço vazio":       {},
		"serviço malicioso":   {"service": {"../loja"}},
		"tipo errado":         {"service": {"pg"}, "kind": {"app"}},
		"tipo inválido":       {"service": {"pg"}, "kind": {"volume"}},
	} {
		if w := post("/projects/blog/add", v); w.Code != http.StatusUnprocessableEntity {
			t.Errorf("%s: %d", name, w.Code)
		}
	}
	for _, p := range []string{"/projects/nada/add", "/projects/..%2fx/add", "/projects/Loja/add"} {
		if w := post(p, url.Values{"service": {"pg"}}); w.Code != http.StatusNotFound {
			t.Errorf("%s: %d", p, w.Code)
		}
	}

	l := listJSON()
	if len(l.Projects) != 2 || l.Projects[0].Name != "blog" || len(l.Projects[0].Apps)+len(l.Projects[0].Databases) != 0 {
		t.Fatalf("lista: %+v", l)
	}
	lj := l.Projects[1]
	if lj.Title != "Loja da Ana" || len(lj.Apps) != 1 || lj.Apps[0] != "loja" || len(lj.Databases) != 1 || lj.Databases[0] != "pg" || lj.Failing != 1 || lj.Created == "" {
		t.Errorf("projeto loja na lista: %+v", lj)
	}
	if len(l.Unassigned.Apps) != 0 || len(l.Unassigned.Databases) != 0 {
		t.Errorf("sem projeto: %+v", l.Unassigned)
	}

	// The project page: the same shapes as /api/apps and /api/databases, without variable values.
	w = do(h, "GET", "/api/v1/projects/loja", nil, c)
	var d cli.ProjectDetail
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &d) != nil {
		t.Fatalf("detalhe: %d %s", w.Code, w.Body.String())
	}
	if len(d.Apps) != 1 || d.Apps[0].Name != "loja" || d.Apps[0].Project != "loja" || d.Apps[0].Repo != "https://github.com/o/r" ||
		len(d.Databases) != 1 || d.Databases[0].Project != "loja" || d.Databases[0].Kind != "postgres" || d.Failing != 1 {
		t.Errorf("detalhe: %+v", d)
	}
	if strings.Contains(w.Body.String(), "SEGREDO") || strings.Contains(w.Body.String(), "senha-de-exemplo") {
		t.Error("o detalhe não pode levar variáveis nem senhas")
	}
	for _, p := range []string{"/api/v1/projects/nada", "/api/v1/projects/..%2fetc", "/api/v1/projects/LOJA"} {
		if w := do(h, "GET", p, nil, c); w.Code != http.StatusNotFound {
			t.Errorf("%s: %d", p, w.Code)
		}
	}
	// The project shows up in the app and database reads too.
	if body := do(h, "GET", "/api/v1/apps/loja", nil, c).Body.String(); !strings.Contains(body, `"project":"loja"`) {
		t.Errorf("detalhe da app sem projeto: %s", body)
	}
	if body := do(h, "GET", "/api/v1/databases/pg", nil, c).Body.String(); !strings.Contains(body, `"project":"loja"`) {
		t.Errorf("detalhe do banco sem projeto: %s", body)
	}

	// Editing the app keeps it in its project.
	if w := post("/apps/loja/edit", url.Values{"repo": {"https://github.com/o/r"}, "start_cmd": {"y"}, "port": {"3001"}, "project": {""}}); w.Code != http.StatusSeeOther {
		t.Fatalf("editar a app: %d %s", w.Code, w.Body.String())
	}
	if a, _ := s.store.Get("loja"); a.Project != "loja" || a.StartCmd != "y" {
		t.Errorf("a edição tirou a app do projeto: %+v", a)
	}

	// Edit: a field that is not sent keeps its value.
	if w := post("/projects/loja/edit", url.Values{"title": {"Loja"}}); w.Code != http.StatusSeeOther {
		t.Fatalf("editar: %d", w.Code)
	}
	if p, _ := s.store.GetProject("loja"); p.Title != "Loja" || p.Description != "Site, API\ne banco" {
		t.Errorf("edição: %+v", p)
	}
	if w := post("/projects/loja/edit", url.Values{"title": {strings.Repeat("x", 61)}}); w.Code != http.StatusUnprocessableEntity {
		t.Errorf("título longo na edição: %d", w.Code)
	}

	// Delete is refused while there are services, and says how many.
	w = post("/projects/loja/delete", url.Values{})
	if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "1 aplicação e 1 banco de dados") {
		t.Errorf("excluir com serviços: %d %s", w.Code, w.Body.String())
	}
	if _, ok := s.store.Get("loja"); !ok {
		t.Fatal("excluir o projeto não pode apagar a app")
	}

	// Remove: only from the project the service is in.
	if w := post("/projects/blog/remove", url.Values{"service": {"pg"}}); w.Code != http.StatusUnprocessableEntity {
		t.Errorf("tirar de um projeto em que não está: %d", w.Code)
	}
	for _, sv := range []string{"loja", "pg"} {
		if w := post("/projects/loja/remove", url.Values{"service": {sv}}); w.Code != http.StatusSeeOther {
			t.Fatalf("tirar %s: %d %s", sv, w.Code, w.Body.String())
		}
	}
	if l := listJSON(); len(l.Unassigned.Apps) != 1 || len(l.Unassigned.Databases) != 1 {
		t.Errorf("sem projeto depois de tirar: %+v", l.Unassigned)
	}
	w = post("/projects/loja/delete", url.Values{})
	if w.Code != http.StatusSeeOther || !strings.HasPrefix(w.Header().Get("Location"), "/projects?msg=") {
		t.Fatalf("excluir vazio: %d %s", w.Code, w.Header().Get("Location"))
	}
	if _, ok := s.store.GetProject("loja"); ok {
		t.Error("o projeto continua lá")
	}
	if _, ok := s.store.Get("loja"); !ok {
		t.Error("a app sumiu junto")
	}
	if w := post("/projects/loja/delete", url.Values{}); w.Code != http.StatusNotFound {
		t.Errorf("excluir de novo: %d", w.Code)
	}

	// The JSON door of the interface gets results with real status codes.
	r := httptest.NewRequest("POST", "/projects/blog/delete", strings.NewReader(""))
	r.Header.Set("Accept", "application/json")
	r.Header.Set("X-CSRF-Token", csrf)
	r.AddCookie(c)
	rec := httptest.NewRecorder()
	jsonAPI(h).ServeHTTP(rec, r)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"ok":true`) {
		t.Errorf("JSON: %d %s", rec.Code, rec.Body.String())
	}
}

// The project of a new app, database or template must exist; it is checked before anything is made.
func TestCreateWithUnknownProjectIsRefused(t *testing.T) {
	s, h := newTestServer(t)
	c := setup(t, s, h, nil)
	// "apps" becomes a file: any deploy that starts fails at once.
	apps := filepath.Join(s.cfg.DataDir, "apps")
	if err := os.RemoveAll(apps); err != nil || os.WriteFile(apps, nil, 0o600) != nil {
		t.Fatal("preparo do teste")
	}
	csrf := csrfOf(t, h, "/apps/new", c)
	for _, proj := range []string{"nada", "../x", "Loja", "a;id"} {
		app := url.Values{"csrf": {csrf}, "name": {"web"}, "repo": {"https://github.com/o/r"}, "start_cmd": {"x"}, "project": {proj}}
		if w := do(h, "POST", "/apps", app, c); w.Code != http.StatusUnprocessableEntity {
			t.Errorf("app em %q: %d", proj, w.Code)
		}
		db := url.Values{"csrf": {csrf}, "name": {"pg"}, "kind": {"redis"}, "project": {proj}}
		if w := do(h, "POST", "/databases", db, c); w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "projeto") {
			t.Errorf("banco em %q: %d %s", proj, w.Code, w.Body.String())
		}
		tpl := url.Values{"csrf": {csrf}, "name": {"flows"}, "project": {proj}}
		if w := do(h, "POST", "/templates/n8n", tpl, c); w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "projeto") {
			t.Errorf("template em %q: %d %s", proj, w.Code, w.Body.String())
		}
	}
	if s.store.CountApps() != 0 || len(s.store.ListDatabases()) != 0 {
		t.Fatal("nada deveria ter sido criado")
	}

	if err := s.store.CreateProject(store.Project{Name: "loja"}); err != nil {
		t.Fatal(err)
	}
	app := url.Values{"csrf": {csrf}, "name": {"web"}, "repo": {"https://github.com/o/r"}, "start_cmd": {"x"}, "project": {"loja"}}
	if w := do(h, "POST", "/apps", app, c); w.Code != http.StatusSeeOther {
		t.Fatalf("criar app no projeto: %d %s", w.Code, w.Body.String())
	}
	waitIdle(t, s, "web")
	if a, _ := s.store.Get("web"); a.Project != "loja" {
		t.Errorf("app: %q", a.Project)
	}
	if w := do(h, "POST", "/templates/n8n", url.Values{"csrf": {csrf}, "name": {"flows"}, "project": {"loja"}}, c); w.Code != http.StatusSeeOther {
		t.Fatalf("template no projeto: %d %s", w.Code, w.Body.String())
	}
	waitIdle(t, s, "flows")
	if a, _ := s.store.Get("flows"); a.Project != "loja" {
		t.Errorf("template: %q", a.Project)
	}
	var list []cli.AppInfo
	if err := json.Unmarshal(do(h, "GET", "/api/apps", nil, c).Body.Bytes(), &list); err != nil || len(list) != 2 || list[0].Project != "loja" {
		t.Errorf("/api/apps: %v %+v", err, list)
	}
}

// A database (and the databases a template brings) joins the project named in the form.
func TestDockerDatabaseAndTemplateJoinProject(t *testing.T) {
	s, h, c, _ := dbDockerServer(t)
	csrf := csrfOf(t, h, "/databases/new", c)
	if err := s.store.CreateProject(store.Project{Name: "metricas"}); err != nil {
		t.Fatal(err)
	}
	form := url.Values{"csrf": {csrf}, "kind": {"redis"}, "name": {"cache"}, "runtime": {"docker"}, "project": {"metricas"}}
	if w := do(h, "POST", "/databases", form, c); w.Code != http.StatusSeeOther {
		t.Fatalf("criar banco: %d %s", w.Code, w.Body.String())
	}
	waitDBReady(t, s, "cache")
	if d, _ := s.store.GetDatabase("cache"); d.Project != "metricas" {
		t.Errorf("banco: %q", d.Project)
	}
	if r := tplPost(t, h, c, csrf, "umami", url.Values{"name": {"stats"}, "project": {"metricas"}}); r.Code != http.StatusSeeOther {
		t.Fatalf("instalar umami: %d %s", r.Code, r.Body)
	}
	waitDBReady(t, s, "stats-pg")
	waitIdle(t, s, "stats")
	if a, _ := s.store.Get("stats"); a.Project != "metricas" {
		t.Errorf("app do template: %q", a.Project)
	}
	if d, _ := s.store.GetDatabase("stats-pg"); d.Project != "metricas" {
		t.Errorf("banco do template: %q", d.Project)
	}
	var p cli.ProjectDetail
	if err := json.Unmarshal(do(h, "GET", "/api/v1/projects/metricas", nil, c).Body.Bytes(), &p); err != nil || len(p.Apps) != 1 || len(p.Databases) != 2 {
		t.Fatalf("projeto: %v %+v", err, p)
	}
	if p.Running < 2 { // both containers of the fake daemon are up
		t.Errorf("rodando: %d", p.Running)
	}
}

func TestProjectsCLI(t *testing.T) {
	s, h := newTestServer(t)
	setup(t, s, h, nil)
	if err := s.store.Create(store.App{Name: "web", Repo: "https://github.com/o/r", Branch: "main", StartCmd: "x", Port: 3001}); err != nil {
		t.Fatal(err)
	}
	if err := s.store.CreateDatabase(store.Database{Name: "pg", Kind: "postgres", Port: 5433, Username: "u", Password: "p"}); err != nil {
		t.Fatal(err)
	}
	ok := func(args ...string) string {
		t.Helper()
		code, out, errs := runCLI(t, s, "", args...)
		if code != 0 {
			t.Fatalf("%v: código %d\n%s%s", args, code, out, errs)
		}
		return out
	}
	bad := func(want string, args ...string) {
		t.Helper()
		code, out, errs := runCLI(t, s, "", args...)
		if code != 1 || !strings.HasPrefix(errs, "ERRO:") || !strings.Contains(errs, want) {
			t.Fatalf("%v: queria falha com %q, veio %d\n%s%s", args, want, code, out, errs)
		}
	}
	if out := ok("projects"); !strings.Contains(out, "Nenhum projeto") || !strings.Contains(out, "Sem projeto: apps web; bancos pg") {
		t.Errorf("lista vazia: %q", out)
	}
	ok("projects", "create", "loja", "--title", "Loja da Ana", "--description", "site e banco")
	bad("já existe", "projects", "create", "loja")
	bad("nome de projeto inválido", "projects", "create", "Loja!")
	ok("projects", "add", "loja", "web")
	ok("projeto", "add", "loja", "pg")
	bad("não existe aplicação nem banco", "projects", "add", "loja", "nada")
	bad("projeto não encontrado", "projects", "add", "nada", "web")
	if out := ok("projects", "list"); !strings.Contains(out, "loja") || !strings.Contains(out, "Loja da Ana") || !strings.Contains(out, "web") {
		t.Errorf("lista: %q", out)
	}
	var l cli.ProjectList
	if err := json.Unmarshal([]byte(ok("projects", "list", "--json")), &l); err != nil || len(l.Projects) != 1 || len(l.Projects[0].Apps) != 1 {
		t.Errorf("lista --json: %v %+v", err, l)
	}
	if out := ok("projects", "show", "loja"); !strings.Contains(out, "web") || !strings.Contains(out, "banco postgres") {
		t.Errorf("show: %q", out)
	}
	if out := ok("apps", "show", "web"); !strings.Contains(out, "projeto:") || !strings.Contains(out, "loja") {
		t.Errorf("apps show sem projeto: %q", out)
	}
	bad("projeto não encontrado", "projects", "show", "nada")
	ok("projects", "edit", "loja", "--title", "Loja nova")
	if p, _ := s.store.GetProject("loja"); p.Title != "Loja nova" || p.Description != "site e banco" {
		t.Errorf("edit: %+v", p)
	}
	bad("ainda tem", "projects", "delete", "loja", "--yes")
	ok("projects", "remove", "loja", "web")
	bad("não está no projeto", "projects", "remove", "loja", "web")
	ok("projects", "remove", "loja", "pg")
	ok("projects", "delete", "loja", "--yes")
	if _, ok := s.store.GetProject("loja"); ok {
		t.Error("projeto não foi excluído")
	}
	if _, ok := s.store.Get("web"); !ok {
		t.Error("a app sumiu")
	}
	bad("não existe", "dbs", "create", "--kind", "redis", "--name", "cache", "--project", "nada")
}
