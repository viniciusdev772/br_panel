package server

import (
	"fmt"
	"slices"
	"strings"

	"github.com/viniciusdev772/br_panel/internal/deploy"
	"github.com/viniciusdev772/br_panel/internal/store"
	"github.com/viniciusdev772/br_panel/internal/templates"
	"github.com/viniciusdev772/br_panel/internal/validate"
)

// accessLink is one way into an app, as the "Como acessar" card shows it.
type accessLink struct {
	Label string // what it is ("Console web", "API S3")
	URL   string // full address, or "" when it only exists inside the server
	Local string // loopback address reachable only from the server itself
	Note  string // how to use it
}

// appTemplate finds the template an app was installed from (its kind is "Template: <name>").
func appTemplate(a store.App) (templates.Template, bool) {
	name, ok := strings.CutPrefix(a.Kind, "Template: ")
	if !ok {
		return templates.Template{}, false
	}
	for _, t := range templates.All() {
		if t.Name == name {
			return t, true
		}
	}
	return templates.Template{}, false
}

// accessLinks lists the addresses of an app: the main domain, the domains that open another port
// of the container, and the published loopback ports that have no domain yet.
func (s *Server) accessLinks(a store.App) []accessLink {
	mgr := deploy.NginxFromSettings(s.settings())
	tpl, fromTpl := appTemplate(a)
	scheme := func(domain string) string {
		if mgr.HasCert(domain) {
			return "https://"
		}
		return "http://"
	}
	var out []accessLink
	if a.Domain != "" {
		l := accessLink{Label: "Endereço principal", URL: scheme(a.Domain) + a.Domain}
		if fromTpl && tpl.MainLabel != "" {
			l.Label = tpl.MainLabel
		}
		if fromTpl {
			l.Note = strings.ReplaceAll(tpl.MainUse, "{{url}}", l.URL)
		}
		if validate.IsAutoDomain(a.Domain) {
			l.Note = strings.TrimSpace(l.Note + " Endereço automático de teste (sslip.io), só em HTTP. Para HTTPS, troque por um domínio próprio em Editar.")
		}
		out = append(out, l)
	}
	uses := map[int]templates.Endpoint{} // container port -> endpoint of the template
	if fromTpl {
		for _, e := range tpl.Endpoints() {
			uses[e.Port] = e
		}
	}
	served := map[int]bool{}
	for _, d := range a.Web.Domains {
		if d.Port == 0 || d.To != "" {
			continue
		}
		served[d.Port] = true
		cp := a.PortTarget(d)
		l := accessLink{Label: d.Label, URL: scheme(d.Name) + d.Name, Note: fmt.Sprintf("Porta %d do contêiner.", cp)}
		if e, ok := uses[cp]; ok {
			if l.Label == "" {
				l.Label = e.Label
			}
			l.Note = e.Use
		}
		if l.Label == "" {
			l.Label = fmt.Sprintf("Porta %d", cp)
		}
		out = append(out, l)
	}
	if a.IsDocker() {
		for _, p := range a.Docker.Publish {
			if served[p.Host] || p.Public() || p.Protocol() != "tcp" {
				continue
			}
			l := accessLink{Label: fmt.Sprintf("Porta %d", p.Container), Local: fmt.Sprintf("http://127.0.0.1:%d", p.Host),
				Note: "Só dentro do servidor. Para acessar de fora, dê um domínio a ela na aba Site."}
			if e, ok := uses[p.Container]; ok {
				l.Label = e.Label
			}
			out = append(out, l)
		}
	}
	return out
}

// appGuide is the "what now" text of the template the app came from, or "".
func appGuide(a store.App) string {
	if t, ok := appTemplate(a); ok {
		return t.After
	}
	return ""
}

// checkPortDomains refuses an edit that stops publishing a port a domain of the app still opens:
// the domain would answer 502 with nothing in the form saying why.
func checkPortDomains(web store.Web, publish []store.PublishedPort) error {
	for _, d := range web.Domains {
		if d.Port > 0 && !slices.ContainsFunc(publish, func(p store.PublishedPort) bool { return p.Host == d.Port && !p.Public() }) {
			return fmt.Errorf("o domínio %s abre a porta %d: remova esse domínio na aba Site antes de tirar a porta", d.Name, d.Port)
		}
	}
	return nil
}

// credView is a login shown under "Como acessar"; secrets stay masked until asked for.
type credView struct {
	Label, Value string
	Secret       bool
}

// appCredentials reads the logins of the template an app came from out of the app's variables
// (which the Variáveis tab already shows in full), so the person does not have to dig for them.
// A variable the person removed is skipped.
func appCredentials(a store.App) []credView {
	t, ok := appTemplate(a)
	if !ok || len(t.Credentials) == 0 {
		return nil
	}
	env := map[string]string{}
	pairs, _ := validate.ParseEnv(a.Env) // validated on every save; nothing to show otherwise
	for _, p := range pairs {
		env[p[0]] = p[1]
	}
	var out []credView
	for _, c := range t.Credentials {
		v := c.Value
		if c.Key != "" {
			v = env[c.Key]
		}
		if v != "" {
			out = append(out, credView{Label: c.Label, Value: v, Secret: c.Secret})
		}
	}
	return out
}
