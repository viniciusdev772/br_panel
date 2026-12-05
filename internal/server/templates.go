package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/viniciusdev772/br_panel/internal/cli"
	"github.com/viniciusdev772/br_panel/internal/dbengine"
	"github.com/viniciusdev772/br_panel/internal/store"
	"github.com/viniciusdev772/br_panel/internal/sysinfo"
	"github.com/viniciusdev772/br_panel/internal/templates"
	"github.com/viniciusdev772/br_panel/internal/validate"
)

func templateInfo(t templates.Template) cli.TemplateInfo {
	kind := "arquivos do painel"
	switch {
	case !t.HasSystemd():
		kind = "imagem Docker"
		if t.Docker.Compose != "" {
			kind = "pilha Docker Compose"
		}
	case t.Repo != "":
		kind = "repositório Git"
	}
	if t.HasSystemd() && t.HasDocker() {
		kind += " ou imagem Docker"
	}
	version := t.DefaultVersion(t.DefaultRuntime())
	hint := t.VersionHintFor(t.DefaultRuntime())
	info := cli.TemplateInfo{ID: t.ID, Name: t.Name, Category: t.Category, Summary: t.Summary, Description: t.Description,
		Version: version, VersionHint: hint, Needs: t.Requires, Docs: t.Docs, After: t.After, Source: kind, MemoryMB: t.MemoryMB,
		Runtimes: t.Runtimes(), NeedsDomain: t.NeedsDomain, NeedsKVM: t.NeedsKVM()}
	for _, f := range t.Fields {
		hint := f.Hint
		if len(f.Choices) > 0 { // the CLI has no list to pick from: name the accepted values
			var vals []string
			for _, c := range f.Choices {
				vals = append(vals, c.Value)
			}
			hint = strings.TrimSpace(hint + " Opções: " + strings.Join(vals, ", ") + ".")
		}
		info.Fields = append(info.Fields, cli.TemplateField{Key: f.Key, Label: f.Label, Kind: f.KindOf(), Default: f.Default, Hint: hint})
	}
	if t.HasDocker() {
		info.DockerVersion = t.Docker.Version
		for _, n := range t.Docker.Needs {
			info.Databases = append(info.Databases, n.Kind)
		}
	}
	if !t.HasSystemd() {
		info.Needs = nil
	}
	return info
}

func (s *Server) handleAPITemplates(w http.ResponseWriter, r *http.Request) {
	out := []cli.TemplateInfo{}
	for _, t := range templates.All() {
		out = append(out, templateInfo(t))
	}
	writeJSON(w, out)
}

// templateFor loads the template named in the path, replying 404 if absent.
func (s *Server) templateFor(w http.ResponseWriter, r *http.Request) (templates.Template, bool) {
	if t, ok := templates.Get(r.PathValue("id")); ok {
		return t, true
	}
	http.NotFound(w, r)
	return templates.Template{}, false
}

// dockerReady refuses a container install early, with the same advice the Docker page gives.
func (s *Server) dockerReady() error {
	if s.dep.Docker == nil {
		return errors.New("o Docker não está instalado ou não está rodando: abra Docker no menu para instalar")
	}
	cl := s.dep.Docker()
	if cl == nil {
		return errors.New("o Docker não está instalado ou não está rodando: abra Docker no menu para instalar")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	if _, err := cl.Ping(ctx); err != nil {
		return errors.New("o Docker não está instalado ou não está rodando: abra Docker no menu para instalar")
	}
	return nil
}

// dockerSpecOf turns the container half of a plan into the app's spec. The strategy is recreate
// without a domain (there is no Nginx to switch versions) and for compose stacks.
func dockerSpecOf(dp *templates.DockerPlan, domain string) (store.DockerSpec, error) {
	caps, err := validate.Caps(dp.Caps)
	if err != nil {
		return store.DockerSpec{}, err
	}
	devices, err := validate.Devices(dp.Devices)
	if err == nil {
		err = validate.ShmMB(dp.ShmMB)
	}
	if err != nil {
		return store.DockerSpec{}, err
	}
	spec := store.DockerSpec{Source: "image", Image: dp.Image, ContainerPort: dp.Port, Command: dp.Cmd, User: dp.User,
		HealthPath: dp.HealthPath, CapAdd: caps, Devices: devices, ShmMB: dp.ShmMB, StopTimeout: dp.StopTimeout}
	if dp.Compose != "" {
		spec = store.DockerSpec{Source: "compose", ComposeInline: dp.Compose, ComposeService: dp.ComposeService, ComposePort: dp.Port,
			Strategy: store.DockerStrategyRecreate}
	} else if domain == "" {
		spec.Strategy = store.DockerStrategyRecreate
	}
	return spec, nil
}

// validateDockerPlan applies the checks of the app form to a plan's container half.
func validateDockerPlan(name string, dp *templates.DockerPlan, spec store.DockerSpec) error {
	var errs []error
	if dp.Image != "" {
		errs = append(errs, validate.ImageRef(dp.Image, name))
	}
	errs = append(errs, validate.ContainerPort(spec.ContainerPort+spec.ComposePort), validate.DockerUser(spec.User),
		validate.HealthPath(spec.HealthPath), validate.DockerStrategy(spec.Strategy))
	if spec.Command != "" {
		_, err := validate.CommandWords(spec.Command)
		errs = append(errs, err)
	}
	if spec.Source == "compose" && (len(spec.ComposeInline) > maxComposeInline || !composeServiceRe.MatchString(spec.ComposeService)) {
		errs = append(errs, errors.New("receita compose inválida"))
	}
	return errors.Join(errs...)
}

// handleTemplateInstall creates an app from a template and starts its first deploy. It applies the
// same checks as creating an app by hand, so a template can never produce something the form
// would have refused.
func (s *Server) handleTemplateInstall(w http.ResponseWriter, r *http.Request) {
	t, ok := s.templateFor(w, r)
	if !ok {
		return
	}
	form := map[string]string{
		"name":    strings.TrimSpace(r.PostFormValue("name")),
		"domain":  strings.ToLower(strings.TrimSpace(r.PostFormValue("domain"))),
		"version": strings.TrimSpace(r.PostFormValue("version")),
		"runtime": strings.TrimSpace(r.PostFormValue("runtime")),
	}
	if form["name"] == "" {
		form["name"] = s.freeName(t.ID)
	}
	fail := func(err error) {
		w.WriteHeader(http.StatusUnprocessableEntity)
		s.render(w, r, page{Error: err.Error()})
	}

	// "auto" asks for the automatic sslip.io address; an endpoint gets <name>-<endpoint>.
	var autoErr error
	expand := func(key, label string) string {
		d, err := s.expandAuto(label, form[key])
		if err != nil {
			autoErr = errors.Join(autoErr, err)
			return ""
		}
		return d
	}
	domain := expand("domain", form["name"])
	domains := map[string]string{}
	for _, e := range t.Endpoints() {
		f := templates.EndpointField(e)
		form[f] = strings.ToLower(strings.TrimSpace(r.PostFormValue(f)))
		domains[e.ID] = expand(f, form["name"]+"-"+e.ID)
	}
	answers, err := s.readTemplateFields(r, t, form)
	if err == nil {
		err = autoErr
	}
	project, perr := s.formProject(r) // the app and the databases it brings join it
	if err == nil {
		err = perr
	}
	var plan templates.Plan
	// The facts of the chosen server (processor, KVM, memory, cores), read only for the templates
	// that depend on them (emulators): the image of its processor, and options that fit it.
	var host *sysinfo.HostStats
	if t.ChecksHost() {
		host = s.hostOf(formNode(r, nil))
	}
	if err == nil {
		form["domain"] = domain
		for _, e := range t.Endpoints() {
			form[templates.EndpointField(e)] = domains[e.ID]
		}
		plan, err = t.Instantiate(templates.Input{Name: form["name"], Domain: domain, Version: form["version"], Runtime: form["runtime"],
			Domains: domains, Fields: answers, PlainHTTP: validate.IsAutoDomain(domain), Arch: fitHost(host).Arch})
	}
	if err == nil {
		err = errors.Join(validate.Name(form["name"]), validate.Domain(form["domain"]))
	}
	if err == nil && plan.Docker != nil {
		err = s.checkEndpointDomains(form["name"], form["domain"], plan.Docker.Endpoints)
	}
	a := store.App{Name: form["name"], Repo: plan.Repo, Branch: plan.Branch, BuildCmd: plan.Build, StartCmd: plan.Start,
		Domain: form["domain"], Env: plan.Env, Replicas: 1, Node: formNode(r, nil), Project: project}
	var mounts []store.Mount
	if err == nil && plan.Runtime == templates.RuntimeDocker {
		// Before the Docker check: "this VPS has no KVM" is the answer that matters for an emulator.
		var virt *sysinfo.Virt
		if host != nil {
			virt = host.Virt
		}
		err = errors.Join(checkVirt(t, virt, a.Node), t.CheckFit(answers, fitHost(host)))
	}
	if err == nil && plan.Runtime == templates.RuntimeDocker {
		err = s.planDocker(&a, plan, &mounts)
	} else if err == nil {
		err = s.planSystemd(&a, plan, &mounts)
	}
	if err == nil {
		err = s.checkTemplateNode(a, plan)
	}
	if err == nil {
		_, appTaken := s.store.Get(a.Name)
		_, dbTaken := s.store.GetDatabase(a.Name)
		switch {
		case appTaken || dbTaken:
			err = errors.New("já existe uma aplicação ou banco com esse nome")
		case s.domainTaken(a.Domain, a.Name):
			err = errors.New("domínio já usado por outra aplicação")
		}
	}
	if err == nil && plan.Docker != nil {
		for _, n := range plan.Docker.Needs {
			if _, taken := s.store.Get(n.Name); taken {
				err = fmt.Errorf("já existe uma aplicação ou banco chamado %s: escolha outro nome para a instalação", n.Name)
			} else if _, taken := s.store.GetDatabase(n.Name); taken {
				err = fmt.Errorf("já existe um banco chamado %s: escolha outro nome para a instalação", n.Name)
			}
			err = errors.Join(err, validate.Name(n.Name))
		}
	}
	var eps []templates.PlanEndpoint
	if plan.Docker != nil {
		eps = plan.Docker.Endpoints
	}
	if err == nil {
		// The endpoints are published right after the app's own block, on loopback only.
		if a.Port = s.dep.PickPortRangeOn(a.Node, "", a.Slots()+len(eps)); a.Port == 0 {
			err = errors.New("não há porta livre para a aplicação")
		}
	}
	if err == nil {
		for i, e := range eps {
			host := a.Port + a.Slots() + i
			a.Docker.Publish = append(a.Docker.Publish, store.PublishedPort{Host: host, Container: e.Port})
			if e.Domain != "" {
				a.Web.Domains = append(a.Web.Domains, store.WebDomain{Name: e.Domain, Port: host, Label: e.Label})
			}
		}
	}
	if err != nil {
		fail(err)
		return
	}
	if err := s.store.Create(a); err != nil {
		fail(errors.New("não consegui salvar: " + err.Error()))
		return
	}
	if len(a.Web.Domains) > 0 {
		if err := s.store.SetWeb(a.Name, a.Web); err != nil {
			_ = s.store.Delete(a.Name)
			fail(errors.New("não consegui salvar os domínios: " + err.Error()))
			return
		}
	}
	for _, m := range mounts {
		m.App = a.Name
		if _, err := s.store.AddMount(m); err != nil {
			_ = s.store.Delete(a.Name) // never leave a half-made app that would lose its data on the first deploy
			fail(errors.New("não consegui criar o armazenamento: " + err.Error()))
			return
		}
	}
	var dbs []string
	if plan.Docker != nil {
		for _, n := range plan.Docker.Needs {
			if _, err := s.dbm.CreateWith(n.Name, dbengine.Kind(n.Kind), dbengine.CreateOpts{Runtime: store.RuntimeDocker, Project: project}); err != nil {
				for _, name := range dbs {
					_ = s.dbm.Delete(name)
				}
				_ = s.store.Delete(a.Name)
				fail(errors.New("não consegui criar o banco " + n.Name + ": " + err.Error()))
				return
			}
			dbs = append(dbs, n.Name)
		}
	}
	s.store.SetKind(a.Name, "Template: "+t.Name)
	s.store.AddEvent("app", a.Name, "Aplicação criada a partir do template "+t.Name)
	if len(dbs) == 0 {
		s.dep.Start(a.Name, "template "+t.Name)
	} else {
		go s.startWhenDBsReady(a.Name, dbs, "template "+t.Name)
	}
	http.Redirect(w, r, "/apps/"+a.Name+"?msg="+url.QueryEscape(t.Name+" instalando em segundo plano. "+t.After), http.StatusSeeOther)
}

// planSystemd validates the systemd half of a plan like the app form would.
func (s *Server) planSystemd(a *store.App, plan templates.Plan, mounts *[]store.Mount) error {
	err := errors.Join(validate.Repo(a.Repo), validate.Branch(a.Branch), validate.Command("Comando de build", a.BuildCmd, false),
		validate.Command("Comando de início", a.StartCmd, true))
	_, perr := validate.ParseEnv(a.Env)
	err = errors.Join(err, perr)
	for _, m := range plan.Mounts {
		if err == nil {
			err = validate.Mount(store.MountVolume, m.Name, "", m.Target, "", s.dep.DataDir)
		}
		*mounts = append(*mounts, store.Mount{Name: m.Name, Kind: store.MountVolume, Target: m.Target})
	}
	return err
}

// planDocker fills the container fields of the app and lists its storage, with the checks of the
// docker form. It also refuses early when the daemon is not there.
func (s *Server) planDocker(a *store.App, plan templates.Plan, mounts *[]store.Mount) error {
	dp := plan.Docker
	a.Runtime, a.Branch, a.Repo, a.BuildCmd, a.StartCmd = store.RuntimeDocker, "main", "", "", ""
	spec, err := dockerSpecOf(dp, a.Domain)
	if err != nil {
		return err
	}
	if err := errors.Join(validateDockerPlan(a.Name, dp, spec), validate.Name(a.Name)); err != nil {
		return err
	}
	if _, err := validate.ParseEnv(a.Env); err != nil {
		return err
	}
	spec.Stride = 1
	if len(dp.Endpoints) > 0 || len(dp.Publish) > 0 {
		// A published host port belongs to one container: no blue/green block beside it.
		spec.Strategy = store.DockerStrategyRecreate
	}
	// The ports of the preset go to the whole world; the template refuses to get here without the
	// person's explicit confirmation (Field.Confirm, checked by Template.Instantiate), and the
	// public-ports rules of the app form (no SSH/HTTP/HTTPS ports, at most MaxPublish) still apply.
	for _, p := range dp.Publish {
		pp, err := validate.ParsePublish(fmt.Sprintf("%s:%d:%d", validate.PublishPublicIP, p.Host, p.Container),
			validate.PublishOptions{Public: true, Low: true})
		if err != nil {
			return err
		}
		spec.Publish = append(spec.Publish, store.PublishedPort{Host: pp.Host, Container: pp.Container, Proto: pp.Proto, HostIP: pp.HostIP})
	}
	if len(spec.Publish)+len(dp.Endpoints) > validate.MaxPublish {
		return fmt.Errorf("no máximo %d portas publicadas por app", validate.MaxPublish)
	}
	if err := validate.PublishWith(len(spec.Publish), spec.Strategy, 1, false); err != nil {
		return err
	}
	if dp.TLSDir != "" {
		if a.Domain == "" || validate.IsAutoDomain(a.Domain) {
			return errors.New("o certificado no contêiner precisa de um domínio próprio com SSL")
		}
		spec.TLSDir, spec.TLSReload = dp.TLSDir, dp.TLSReload
	}
	a.Docker = spec
	for _, m := range dp.Mounts {
		sm := store.Mount{Name: m.Name, Kind: store.MountVolume, Target: m.Target}
		if m.Content != "" {
			sm.Kind, sm.Content = store.MountFile, m.Content
		}
		if err := validateDockerMount(sm, s.dep.DataDir); err != nil {
			return err
		}
		*mounts = append(*mounts, sm)
	}
	if a.Remote() {
		return nil // the daemon that matters is the other server's; the first deploy says if it is missing
	}
	return s.dockerReady()
}

// startWhenDBsReady starts the first deploy once the databases of a template are provisioned (the
// app needs them to answer); a database that failed or is slow does not hold the deploy forever:
// it then starts anyway and the log shows why the app cannot reach the database.
func (s *Server) startWhenDBsReady(app string, dbs []string, reason string) {
	deadline := time.Now().Add(10 * time.Minute)
	reported := map[string]bool{}
	for time.Now().Before(deadline) {
		pending := false
		for _, name := range dbs {
			d, ok := s.store.GetDatabase(name)
			if !ok {
				return // deleted meanwhile
			}
			switch d.Status {
			case store.DBReady:
			case store.DBFailed:
				if !reported[name] {
					reported[name] = true
					s.store.AddEvent("app", app, "O banco "+name+" falhou ao ser criado: veja o log do banco")
				}
			default:
				pending = true
			}
		}
		if !pending {
			break
		}
		time.Sleep(time.Second)
	}
	if _, ok := s.store.Get(app); ok {
		s.dep.Start(app, reason)
	}
}

// checkEndpointDomains validates the domains given to a template's extra ports: each needs the
// main domain too (the app's vhost hangs on it), and all must be distinct and free.
func (s *Server) checkEndpointDomains(app, main string, eps []templates.PlanEndpoint) error {
	seen := map[string]bool{main: true}
	for _, e := range eps {
		if e.Domain == "" {
			continue
		}
		if err := validate.Domain(e.Domain); err != nil {
			return fmt.Errorf("domínio (%s): %w", e.Label, err)
		}
		switch {
		case main == "":
			return fmt.Errorf("para usar o domínio (%s), informe também o domínio principal", e.Label)
		case seen[e.Domain]:
			return fmt.Errorf("o domínio (%s) precisa ser diferente dos outros domínios", e.Label)
		case s.domainTaken(e.Domain, app):
			return fmt.Errorf("o domínio (%s) já é usado por outra aplicação", e.Label)
		}
		seen[e.Domain] = true
	}
	return nil
}

// fieldName is the form field of a template question.
func fieldName(f templates.Field) string { return "field_" + f.Key }

// readTemplateFields reads the answers of the install form into form (for a page shown again)
// and returns them by variable. A browser form marks itself with "fields_form", so an unchecked
// box means false there; the CLI sends only what it was given and the rest takes the default.
func (s *Server) readTemplateFields(r *http.Request, t templates.Template, form map[string]string) (map[string]string, error) {
	browser := r.PostFormValue("fields_form") != ""
	answers := map[string]string{}
	for _, f := range t.Fields {
		name := fieldName(f)
		_, sent := r.PostForm[name]
		v := strings.TrimSpace(r.PostFormValue(name))
		if v == "" && f.Key == jmapURLField {
			// The webmail points at the mail server the panel installed, unless told otherwise.
			if u := s.mailServerURL(); u != "" {
				v, sent = u, true
			}
		}
		switch f.KindOf() {
		case templates.FieldBool:
			if !sent && !browser {
				continue
			}
			v = fmt.Sprint(v == "on" || v == "true" || v == "1")
		case templates.FieldDatabase:
			if v != "" {
				d, ok := s.store.GetDatabase(v)
				if !ok || !slices.Contains(f.DBKinds, d.Kind) {
					return nil, fmt.Errorf("%s: o banco %q não existe ou não é de um tipo aceito (%s)", f.Label, v, strings.Join(f.DBKinds, ", "))
				}
			}
		}
		if f.KindOf() != templates.FieldPassword {
			form[name] = v
		}
		if sent || f.KindOf() == templates.FieldBool {
			answers[f.Key] = v
		}
	}
	return answers, nil
}
