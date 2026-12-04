package server

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/viniciusdev772/br_panel/internal/cli"
	"github.com/viniciusdev772/br_panel/internal/store"
	"github.com/viniciusdev772/br_panel/internal/validate"
)

// Projects group apps and databases (their "services"), like the projects of EasyPanel. A service
// belongs to at most one project; deleting a project that still has services is refused, so a
// project never takes an app or a database with it.

// Service kinds accepted by POST /projects/{name}/add and /remove.
const (
	serviceApp      = "app"
	serviceDatabase = "database"
)

// projectFor loads the project named in the path, replying 404 if absent.
func (s *Server) projectFor(w http.ResponseWriter, r *http.Request) (store.Project, bool) {
	name := r.PathValue("name")
	if validate.ProjectName(name) == nil {
		if p, ok := s.store.GetProject(name); ok {
			return p, true
		}
	}
	http.NotFound(w, r)
	return store.Project{}, false
}

// formProject reads the optional "project" field of a creation form: "" (no project) or the name
// of a project that exists.
func (s *Server) formProject(r *http.Request) (string, error) {
	name := strings.TrimSpace(r.PostFormValue("project"))
	if name == "" {
		return "", nil
	}
	if err := validate.ProjectName(name); err != nil {
		return "", err
	}
	if _, ok := s.store.GetProject(name); !ok {
		return "", fmt.Errorf("o projeto %q não existe: crie-o antes em Projetos", name)
	}
	return name, nil
}

// projectText reads and checks the title and the description of a project form.
func projectText(r *http.Request) (title, description string, err error) {
	title = strings.TrimSpace(r.PostFormValue("title"))
	description = strings.TrimSpace(strings.ReplaceAll(r.PostFormValue("description"), "\r\n", "\n"))
	return title, description, errors.Join(validate.ProjectTitle(title), validate.ProjectDescription(description))
}

// health counts one service as running (state active) or failing (state failed, or a failed
// deploy or provisioning with nothing running). The states are the ones /api/overview shows.
func health(state, status string) (running, failing int) {
	switch {
	case state == "active":
		return 1, 0
	case state == "failed", status == store.StatusFailed, status == store.DBFailed:
		return 0, 1
	}
	return 0, 0
}

// handleAPIProjects answers GET /api/v1/projects.
func (s *Server) handleAPIProjects(w http.ResponseWriter, r *http.Request) {
	projects := s.store.ListProjects()
	out := cli.ProjectList{Projects: []cli.ProjectInfo{}, Unassigned: cli.ProjectServices{Apps: []string{}, Databases: []string{}}}
	idx := map[string]int{}
	for _, p := range projects {
		idx[p.Name] = len(out.Projects)
		out.Projects = append(out.Projects, cli.ProjectInfo{Name: p.Name, Title: p.Title, Description: p.Description,
			Created: p.CreatedAt.Format(time.RFC3339), Apps: []string{}, Databases: []string{}})
	}
	states := s.overview() // the same states the overview shows, asked once for everything
	for _, a := range s.store.List() {
		i, ok := idx[a.Project]
		if !ok {
			out.Unassigned.Apps = append(out.Unassigned.Apps, a.Name)
			continue
		}
		p := &out.Projects[i]
		p.Apps = append(p.Apps, a.Name)
		run, bad := health(states[a.Name].State, a.Status)
		p.Running, p.Failing = p.Running+run, p.Failing+bad
	}
	for _, d := range s.store.ListDatabases() {
		i, ok := idx[d.Project]
		if !ok {
			out.Unassigned.Databases = append(out.Unassigned.Databases, d.Name)
			continue
		}
		p := &out.Projects[i]
		p.Databases = append(p.Databases, d.Name)
		run, bad := health(states[d.Name].State, d.Status)
		p.Running, p.Failing = p.Running+run, p.Failing+bad
	}
	writeJSON(w, out)
}

// handleAPIProject answers GET /api/v1/projects/{name}.
func (s *Server) handleAPIProject(w http.ResponseWriter, r *http.Request) {
	p, ok := s.projectFor(w, r)
	if !ok {
		return
	}
	out := cli.ProjectDetail{Name: p.Name, Title: p.Title, Description: p.Description, Created: p.CreatedAt.Format(time.RFC3339),
		Apps: []cli.AppInfo{}, Databases: []cli.DBInfo{}}
	for _, a := range s.store.List() {
		if a.Project != p.Name {
			continue
		}
		info := s.appInfo(a)
		info.Env = "" // values leave only through /api/v1/apps/{name}/secrets
		run, bad := health(info.State, info.Status)
		out.Running, out.Failing = out.Running+run, out.Failing+bad
		out.Apps = append(out.Apps, info)
	}
	for _, d := range s.store.ListDatabases() {
		if d.Project != p.Name {
			continue
		}
		info := s.dbInfo(d)
		run, bad := health(info.State, info.Status)
		out.Running, out.Failing = out.Running+run, out.Failing+bad
		out.Databases = append(out.Databases, info)
	}
	writeJSON(w, out)
}

// projectFail answers a refused project action (422 with the reason).
func (s *Server) projectFail(w http.ResponseWriter, r *http.Request, err error) {
	w.WriteHeader(http.StatusUnprocessableEntity)
	s.render(w, r, page{Error: err.Error()})
}

func projectDone(w http.ResponseWriter, r *http.Request, name, msg string) {
	http.Redirect(w, r, "/projects/"+url.PathEscape(name)+"?msg="+url.QueryEscape(msg), http.StatusSeeOther)
}

// handleProjectCreate answers POST /projects (name, title, description).
func (s *Server) handleProjectCreate(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimSpace(r.PostFormValue("name"))
	title, description, err := projectText(r)
	if err = errors.Join(validate.ProjectName(name), err); err != nil {
		s.projectFail(w, r, err)
		return
	}
	switch err := s.store.CreateProject(store.Project{Name: name, Title: title, Description: description}); {
	case errors.Is(err, store.ErrExists):
		s.projectFail(w, r, fmt.Errorf("já existe um projeto chamado %q", name))
		return
	case err != nil:
		http.Error(w, "erro ao salvar", http.StatusInternalServerError)
		return
	}
	s.store.AddEvent("project", name, "Projeto criado")
	projectDone(w, r, name, "Projeto criado.")
}

// handleProjectEdit answers POST /projects/{name}/edit (title, description). A field that is not
// posted at all keeps its value, so the CLI can change one of them.
func (s *Server) handleProjectEdit(w http.ResponseWriter, r *http.Request) {
	p, ok := s.projectFor(w, r)
	if !ok {
		return
	}
	title, description, err := projectText(r)
	if err != nil {
		s.projectFail(w, r, err)
		return
	}
	if _, sent := r.PostForm["title"]; !sent {
		title = p.Title
	}
	if _, sent := r.PostForm["description"]; !sent {
		description = p.Description
	}
	if err := s.store.UpdateProject(p.Name, title, description); err != nil {
		http.Error(w, "erro ao salvar", http.StatusInternalServerError)
		return
	}
	projectDone(w, r, p.Name, "Projeto salvo.")
}

// handleProjectDelete answers POST /projects/{name}/delete. A project with services is refused.
func (s *Server) handleProjectDelete(w http.ResponseWriter, r *http.Request) {
	p, ok := s.projectFor(w, r)
	if !ok {
		return
	}
	var inUse *store.ProjectInUseError
	switch err := s.store.DeleteProject(p.Name); {
	case errors.As(err, &inUse):
		s.projectFail(w, r, fmt.Errorf("o projeto %q ainda tem %s: mova esses serviços para outro projeto (ou tire-os do projeto) ou exclua-os antes de excluir o projeto",
			p.Name, servicesText(inUse.Apps, inUse.Databases)))
		return
	case errors.Is(err, store.ErrNotFound):
		http.NotFound(w, r)
		return
	case err != nil:
		http.Error(w, "erro ao excluir", http.StatusInternalServerError)
		return
	}
	go s.dep.RemoveProjectNetwork(p.Name) // empty by now; the containers already left it
	s.store.AddEvent("project", p.Name, "Projeto excluído")
	http.Redirect(w, r, "/projects?msg="+url.QueryEscape("Projeto excluído."), http.StatusSeeOther)
}

// servicesText says "2 aplicações e 1 banco" (leaving out a zero).
func servicesText(apps, dbs int) string {
	var parts []string
	switch {
	case apps == 1:
		parts = append(parts, "1 aplicação")
	case apps > 1:
		parts = append(parts, fmt.Sprintf("%d aplicações", apps))
	}
	switch {
	case dbs == 1:
		parts = append(parts, "1 banco de dados")
	case dbs > 1:
		parts = append(parts, fmt.Sprintf("%d bancos de dados", dbs))
	}
	return strings.Join(parts, " e ")
}

// service is an app or a database named in a project form.
type service struct {
	kind    string // serviceApp | serviceDatabase
	name    string
	project string // the project it is in now
}

func (sv service) label() string {
	if sv.kind == serviceApp {
		return fmt.Sprintf("o serviço %q", sv.name)
	}
	return fmt.Sprintf("o banco %q", sv.name)
}

// formService finds the service of an add/remove form: "service" names it and "kind" (app or
// database) says where to look; with no kind the name alone decides, since apps and databases
// share one name space.
func (s *Server) formService(r *http.Request) (service, error) {
	name := strings.TrimSpace(r.PostFormValue("service"))
	kind := strings.TrimSpace(r.PostFormValue("kind"))
	if name == "" {
		return service{}, errors.New("informe o serviço (o nome da aplicação ou do banco)")
	}
	if err := validate.Name(name); err != nil {
		return service{}, err
	}
	if kind != "" && kind != serviceApp && kind != serviceDatabase {
		return service{}, fmt.Errorf("tipo de serviço inválido: %q (use app ou database)", kind)
	}
	if kind != serviceDatabase {
		if a, ok := s.store.Get(name); ok {
			return service{kind: serviceApp, name: name, project: a.Project}, nil
		}
	}
	if kind != serviceApp {
		if d, ok := s.store.GetDatabase(name); ok {
			return service{kind: serviceDatabase, name: name, project: d.Project}, nil
		}
	}
	switch kind {
	case serviceApp:
		return service{}, fmt.Errorf("não existe aplicação chamada %q", name)
	case serviceDatabase:
		return service{}, fmt.Errorf("não existe banco chamado %q", name)
	}
	return service{}, fmt.Errorf("não existe aplicação nem banco chamado %q", name)
}

func (s *Server) setServiceProject(sv service, project string) error {
	if sv.kind == serviceApp {
		if err := s.store.SetAppProject(sv.name, project); err != nil {
			return err
		}
		// Running containers join the new project's network now (reached by name by their new
		// neighbours) instead of at the next deploy; best effort, in the background.
		go s.dep.SyncProjectNetwork(sv.name, sv.project, io.Discard)
		return nil
	}
	return s.store.SetDatabaseProject(sv.name, project)
}

// handleProjectAdd answers POST /projects/{name}/add (service, kind): the service joins the project,
// leaving the one it was in.
func (s *Server) handleProjectAdd(w http.ResponseWriter, r *http.Request) {
	p, ok := s.projectFor(w, r)
	if !ok {
		return
	}
	sv, err := s.formService(r)
	if err != nil {
		s.projectFail(w, r, err)
		return
	}
	if sv.project == p.Name {
		projectDone(w, r, p.Name, upperFirst(sv.label())+" já está neste projeto.")
		return
	}
	if err := s.setServiceProject(sv, p.Name); err != nil {
		s.projectFail(w, r, fmt.Errorf("não consegui mover %s: %w", sv.label(), err))
		return
	}
	msg := upperFirst(sv.label()) + " entrou no projeto."
	if sv.project != "" {
		msg = fmt.Sprintf("%s saiu do projeto %q e entrou neste.", upperFirst(sv.label()), sv.project)
	}
	s.store.AddEvent("project", p.Name, msg)
	projectDone(w, r, p.Name, msg)
}

// handleProjectRemove answers POST /projects/{name}/remove (service, kind): the service leaves the
// project and belongs to none. Nothing is deleted.
func (s *Server) handleProjectRemove(w http.ResponseWriter, r *http.Request) {
	p, ok := s.projectFor(w, r)
	if !ok {
		return
	}
	sv, err := s.formService(r)
	if err != nil {
		s.projectFail(w, r, err)
		return
	}
	if sv.project != p.Name {
		s.projectFail(w, r, fmt.Errorf("%s não está no projeto %q", sv.label(), p.Name))
		return
	}
	if err := s.setServiceProject(sv, ""); err != nil {
		s.projectFail(w, r, fmt.Errorf("não consegui tirar %s do projeto: %w", sv.label(), err))
		return
	}
	msg := upperFirst(sv.label()) + " saiu do projeto (nada foi apagado)."
	s.store.AddEvent("project", p.Name, msg)
	projectDone(w, r, p.Name, msg)
}

func upperFirst(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}
