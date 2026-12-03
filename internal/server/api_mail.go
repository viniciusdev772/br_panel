package server

import (
	"context"
	"errors"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/viniciusdev772/br_panel/internal/mailserver"
	"github.com/viniciusdev772/br_panel/internal/store"
	"github.com/viniciusdev772/br_panel/internal/validate"
)

// The mail server template (Stalwart): its screen reads the DNS records and mailboxes from the
// server's management API and sets the server up. Everything goes through internal/mailserver,
// only over the private path the panel already uses for the app's port (never the internet).

const (
	mailTemplateID = "stalwart"
	// jmapURLField is the question of the webmail template that names the mail server.
	jmapURLField = "JMAP_SERVER_URL"
	// mailBackupDir is the folder of the built-in backup inside the container (a stored folder).
	mailBackupDir = "/var/backups/stalwart"
	// mailRelayPasswordEnv is the variable of the container that holds the relay password.
	mailRelayPasswordEnv = "MAIL_RELAY_PASSWORD"
	mailCallTimeout      = 90 * time.Second
)

// mailApp is a mail server app with what the screen needs read out of its variables.
type mailApp struct {
	app                store.App
	hostname, domain   string
	adminUser, adminPW string
	relay              *mailserver.Relay
	certFile, keyFile  string
}

// mailFor loads the app named in the path and checks that it is a mail server made from the
// template; otherwise it answers and returns false.
func (s *Server) mailFor(w http.ResponseWriter, r *http.Request) (mailApp, bool) {
	a, ok := s.appFor(w, r)
	if !ok {
		return mailApp{}, false
	}
	t, isTpl := appTemplate(a)
	if !isTpl || t.ID != mailTemplateID || !a.IsDocker() || a.Docker.TLSDir == "" {
		http.Error(w, "esta aplicação não é um servidor de e-mail do painel", http.StatusNotFound)
		return mailApp{}, false
	}
	env := map[string]string{}
	pairs, _ := validate.ParseEnv(a.Env)
	for _, p := range pairs {
		env[p[0]] = p[1]
	}
	m := mailApp{app: a, hostname: a.Domain, domain: env["MAIL_DOMAIN"]}
	if m.domain == "" {
		if parts := strings.SplitN(a.Domain, ".", 2); len(parts) == 2 && strings.Contains(parts[1], ".") {
			m.domain = parts[1]
		} else {
			m.domain = a.Domain
		}
	}
	m.adminUser, m.adminPW, _ = strings.Cut(env["STALWART_RECOVERY_ADMIN"], ":")
	m.certFile = path.Join(a.Docker.TLSDir, "fullchain.pem")
	m.keyFile = path.Join(a.Docker.TLSDir, "privkey.pem")
	if host := env["MAIL_RELAY_HOST"]; host != "" {
		port, _ := strconv.Atoi(env["MAIL_RELAY_PORT"])
		m.relay = &mailserver.Relay{Host: host, Port: port, User: env["MAIL_RELAY_USER"], PasswordEnv: mailRelayPasswordEnv}
	}
	return m, true
}

// client opens the management API of the app's server.
func (s *Server) mailClient(m mailApp) (*mailserver.Client, error) {
	if m.adminUser == "" || m.adminPW == "" {
		return nil, errors.New("não achei o usuário e a senha do administrador nas variáveis da aplicação (STALWART_RECOVERY_ADMIN)")
	}
	return mailserver.New(s.dep.InternalURL(m.app), m.adminUser, m.adminPW, nil)
}

// publicIP is the address the PTR must point from: this server's, or the one of the server the
// app runs on.
func (s *Server) mailPublicIP(a store.App) string {
	if a.Remote() {
		if n, ok := s.store.GetNode(a.Node); ok {
			return n.PublicIP
		}
		return ""
	}
	return s.settings().PublicIP
}

func (s *Server) mailConfig(m mailApp, certReady bool) mailserver.Config {
	return mailserver.Config{Hostname: m.hostname, Domain: m.domain, CertFile: m.certFile, KeyFile: m.keyFile, CertReady: certReady,
		BackupDir: mailBackupDir, Relay: m.relay, PublicIP: s.mailPublicIP(m.app)}
}

// mailRelayView is the relay as the screen shows it; the password is never part of it.
type mailRelayView struct {
	Host string `json:"host"`
	Port int    `json:"port"`
	User string `json:"user,omitempty"`
}

// mailView is the answer of GET /api/v1/apps/{name}/mail. No secret is in it.
type mailView struct {
	App      string `json:"app"`
	Hostname string `json:"hostname"`
	Domain   string `json:"domain"`
	// Status is "ok" (configured and reachable), "not_provisioned" (reachable, the domain does not
	// exist yet: run the setup) or "unreachable" (the container does not answer: see Message).
	Status    string               `json:"status"`
	Message   string               `json:"message,omitempty"`
	CertReady bool                 `json:"cert_ready"`
	Records   []mailserver.Record  `json:"records"`
	PTR       *mailserver.PTR      `json:"ptr,omitempty"`
	DKIM      []mailserver.DKIMKey `json:"dkim,omitempty"`
	Mailboxes []mailserver.Mailbox `json:"mailboxes"`
	Relay     *mailRelayView       `json:"relay,omitempty"`
	Ports     []int                `json:"ports"`
	Webmail   string               `json:"webmail,omitempty"`
	// Extras are the extra domains MTA-STS and the autoconfig need on the app (see handleMailExtras).
	Extras []mailExtra `json:"extras,omitempty"`
	// Cloudflare is true when the integration is on, so the screen offers "create the records".
	Cloudflare bool `json:"cloudflare"`
}

// handleAPIMail reads the state of the mail server: DNS records to create, mailboxes, relay.
func (s *Server) handleAPIMail(w http.ResponseWriter, r *http.Request) {
	m, ok := s.mailFor(w, r)
	if !ok {
		return
	}
	v := mailView{App: m.app.Name, Hostname: m.hostname, Domain: m.domain, Status: "unreachable", Records: []mailserver.Record{}, Mailboxes: []mailserver.Mailbox{}}
	for _, p := range m.app.Docker.Publish {
		v.Ports = append(v.Ports, p.Host)
	}
	if m.relay != nil {
		port := m.relay.Port
		if port == 0 {
			port = 587
		}
		v.Relay = &mailRelayView{Host: m.relay.Host, Port: port, User: m.relay.User}
	}
	v.Webmail = s.webmailAddress()
	v.Cloudflare = s.mailCF() != nil
	v.PTR = mailserver.ReversePTR(s.mailPublicIP(m.app), m.hostname)
	v.CertReady = s.dep.CertReady(m.app)
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	c, err := s.mailClient(m)
	if err != nil {
		v.Message = err.Error()
		writeJSON(w, v)
		return
	}
	recs, err := c.ReadRecords(ctx, m.domain)
	switch {
	case errors.Is(err, mailserver.ErrNoDomain):
		v.Status = "not_provisioned"
		v.Message = "O servidor está no ar, mas ainda não foi configurado: use \"Configurar\"."
	case err != nil:
		v.Message = "O servidor de e-mail não respondeu: " + err.Error()
	default:
		v.Status = "ok"
		v.Records, v.DKIM = s.mailAllRecords(m, recs, s.mailPublicIP(m.app)), mailserver.DKIMKeys(recs)
		v.Extras = m.mailExtras()
		if boxes, err := c.ListMailboxes(ctx, m.domain); err == nil {
			v.Mailboxes = boxes
		}
	}
	writeJSON(w, v)
}

// mailProvisionReply is the result of the setup: the action contract (ok, message, error, token)
// plus the steps. The token is the password of postmaster@ when it was created now.
type mailProvisionReply struct {
	result
	Steps         []mailserver.Step `json:"steps"`
	RestartNeeded bool              `json:"restart_needed,omitempty"`
}

// handleMailProvision sets the mail server up (idempotent) and returns what it did.
func (s *Server) handleMailProvision(w http.ResponseWriter, r *http.Request) {
	m, ok := s.mailFor(w, r)
	if !ok {
		return
	}
	fail := func(status int, err error) {
		w.WriteHeader(status)
		s.render(w, r, page{Error: err.Error()})
	}
	c, err := s.mailClient(m)
	if err != nil {
		fail(http.StatusUnprocessableEntity, err)
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), mailCallTimeout)
	defer cancel()
	ready, err := s.dep.EnsureTLS(ctx, m.app)
	if err != nil {
		ready = false // the setup goes on; the certificate step stays pending
	}
	res, err := c.Provision(ctx, s.mailConfig(m, ready))
	if err != nil {
		fail(http.StatusBadGateway, err)
		return
	}
	reply := mailProvisionReply{Steps: res.Steps, RestartNeeded: res.RestartNeeded}
	reply.OK = !res.Failed()
	reply.Token = res.Postmaster
	switch {
	case res.Failed():
		reply.Error = "Algumas etapas falharam: veja a lista."
		w.WriteHeader(http.StatusUnprocessableEntity)
	case !ready:
		reply.Message = "Servidor configurado. O certificado de " + m.hostname + " ainda não foi emitido: confira o DNS e use \"Configurar\" de novo depois."
	default:
		reply.Message = "Servidor de e-mail configurado."
	}
	s.store.AddEvent("app", m.app.Name, "Servidor de e-mail configurado pelo painel")
	writeJSON(w, reply)
}

// handleMailAccountCreate creates a mailbox. The password is the one typed or, when blank, a
// generated one; either way it comes back once, in token.
func (s *Server) handleMailAccountCreate(w http.ResponseWriter, r *http.Request) {
	m, ok := s.mailFor(w, r)
	if !ok {
		return
	}
	fail := func(status int, err error) {
		w.WriteHeader(status)
		s.render(w, r, page{Error: err.Error()})
	}
	name := strings.ToLower(strings.TrimSpace(r.PostFormValue("name")))
	pw := r.PostFormValue("password")
	if err := mailserver.ValidLocalPart(name); err != nil {
		fail(http.StatusUnprocessableEntity, err)
		return
	}
	if pw == "" {
		var err error
		if pw, err = mailserver.RandomPassword(); err != nil {
			fail(http.StatusInternalServerError, err)
			return
		}
	}
	if err := mailserver.ValidPassword(pw); err != nil {
		fail(http.StatusUnprocessableEntity, err)
		return
	}
	c, err := s.mailClient(m)
	if err != nil {
		fail(http.StatusUnprocessableEntity, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	mb, err := c.CreateMailbox(ctx, m.domain, name, pw)
	if err != nil {
		fail(mailStatus(err), err)
		return
	}
	s.store.AddEvent("app", m.app.Name, "Caixa de e-mail criada: "+mb.Email)
	s.render(w, r, page{Flash: "Caixa " + mb.Email + " criada. Guarde a senha: ela não aparece de novo.", NewToken: pw})
}

// handleMailAccountDelete removes a mailbox (and its messages).
func (s *Server) handleMailAccountDelete(w http.ResponseWriter, r *http.Request) {
	m, ok := s.mailFor(w, r)
	if !ok {
		return
	}
	name := r.PathValue("account")
	fail := func(status int, err error) {
		w.WriteHeader(status)
		s.render(w, r, page{Error: err.Error()})
	}
	if err := mailserver.ValidLocalPart(name); err != nil {
		fail(http.StatusUnprocessableEntity, err)
		return
	}
	c, err := s.mailClient(m)
	if err != nil {
		fail(http.StatusUnprocessableEntity, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	if err := c.DeleteMailbox(ctx, m.domain, name); err != nil {
		fail(mailStatus(err), err)
		return
	}
	s.store.AddEvent("app", m.app.Name, "Caixa de e-mail apagada: "+name+"@"+m.domain)
	s.render(w, r, page{Flash: "Caixa " + name + "@" + m.domain + " apagada."})
}

// mailStatus maps an error of the mail package to an HTTP status.
func mailStatus(err error) int {
	switch {
	case errors.Is(err, mailserver.ErrMailboxExist):
		return http.StatusConflict
	case errors.Is(err, mailserver.ErrMailboxGone):
		return http.StatusNotFound
	case errors.Is(err, mailserver.ErrNoDomain), errors.Is(err, mailserver.ErrAuth):
		return http.StatusUnprocessableEntity
	}
	var se *mailserver.ServerError
	if errors.As(err, &se) {
		return http.StatusUnprocessableEntity
	}
	return http.StatusBadGateway
}

// mailServerApps lists the mail servers the panel installed.
func (s *Server) mailServerApps() []store.App {
	var out []store.App
	for _, a := range s.store.List() {
		if t, ok := appTemplate(a); ok && t.ID == mailTemplateID && a.Domain != "" {
			out = append(out, a)
		}
	}
	return out
}

// mailServerURL is the JMAP address the webmail template proposes: the first mail server made by
// the panel, or "" when there is none.
func (s *Server) mailServerURL() string {
	if apps := s.mailServerApps(); len(apps) > 0 {
		return "https://" + apps[0].Domain
	}
	return ""
}

// webmailAddress is the address of the webmail the panel installed, if any.
func (s *Server) webmailAddress() string {
	for _, a := range s.store.List() {
		if t, ok := appTemplate(a); ok && t.ID == "bulwark" && a.Domain != "" {
			return "https://" + a.Domain
		}
	}
	return ""
}
