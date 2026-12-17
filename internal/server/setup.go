package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/viniciusdev772/br_panel/internal/auth"
	"github.com/viniciusdev772/br_panel/internal/cloudflare"
	"github.com/viniciusdev772/br_panel/internal/deploy"
	"github.com/viniciusdev772/br_panel/internal/nginx"
	"github.com/viniciusdev772/br_panel/internal/nodeenv"
	"github.com/viniciusdev772/br_panel/internal/settings"
)

var setupMu sync.Mutex

// announceSetup creates the one-time setup token and tells the operator where to find it.
func (s *Server) announceSetup() {
	s.setupToken = auth.RandomToken(12)
	file := filepath.Join(s.cfg.DataDir, "setup_token")
	if err := os.WriteFile(file, []byte(s.setupToken+"\n"), 0o600); err != nil {
		log.Fatal(err)
	}
	host, port, _ := net.SplitHostPort(s.cfg.Addr)
	log.Printf("PRIMEIRO INÍCIO: abra o link http://%s/setup/?code=%s", net.JoinHostPort(linkHost(host), port), s.setupToken)
	log.Printf("(o token também está em %s e é removido ao concluir)", file)
}

// linkHost picks the address to print in the setup link: the listen host when it is specific,
// otherwise the IP this machine uses to reach the internet (a UDP "connect" sends no packet).
func linkHost(listen string) string {
	if listen != "" && listen != "0.0.0.0" && listen != "::" {
		return listen
	}
	if c, err := net.Dial("udp4", "8.8.8.8:80"); err == nil {
		defer c.Close()
		if a, ok := c.LocalAddr().(*net.UDPAddr); ok && !a.IP.IsUnspecified() {
			return a.IP.String()
		}
	}
	return "<IP-do-servidor>"
}

func (s *Server) setupError(w http.ResponseWriter, r *http.Request, code int, msg string) {
	w.WriteHeader(code)
	s.render(w, r, page{Error: msg})
}

// handleSetup completes the first-run wizard: admin account plus initial settings.
func (s *Server) handleSetup(w http.ResponseWriter, r *http.Request) {
	setupMu.Lock()
	defer setupMu.Unlock()
	if s.configured.Load() {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	set := readSettingsForm(r, settings.Default(), true)
	if _, posted := r.PostForm["app_user"]; !posted && wantsJSON(r) { // the new interface does not ask: same default as the classic form
		set.AppUser = defaultAppUser()
	}
	ip := auth.ClientIP(r)
	if s.auth.Locked(ip) {
		s.setupError(w, r, http.StatusTooManyRequests, "Muitas tentativas. Aguarde um minuto.")
		return
	}
	// An empty token is never a credential: without one announced, nobody may claim the panel.
	if s.setupToken == "" || !auth.ConstEqual(strings.TrimSpace(r.PostFormValue("token")), s.setupToken) {
		s.auth.Fail(ip)
		s.setupError(w, r, http.StatusForbidden, "Código de instalação inválido. Ele aparece na tela do terminal onde o painel foi instalado.")
		return
	}

	set.AdminUser = strings.TrimSpace(r.PostFormValue("username"))
	pw := r.PostFormValue("password")
	var err error
	switch {
	case !settings.ValidUsername(set.AdminUser):
		err = errMsg("usuário inválido: 3 a 32 caracteres (a-z, 0-9, _ e -), começando com letra")
	case pw != r.PostFormValue("password2"):
		err = errMsg("as senhas não conferem")
	default:
		if err = settings.ValidatePassword(pw); err == nil {
			err = settings.Validate(set)
		}
	}
	if err == nil {
		err = settings.EnsureAppUser(set.AppUser)
	}
	if err == nil {
		set.AdminHash, err = settings.HashPassword(pw)
	}
	if err == nil {
		err = s.applySettings(set)
	}
	if err != nil {
		s.setupError(w, r, http.StatusUnprocessableEntity, err.Error())
		return
	}

	s.setupToken = ""
	_ = os.Remove(filepath.Join(s.cfg.DataDir, "setup_token"))
	log.Printf("configuração inicial concluída (usuário %q)", set.AdminUser)
	if set.PanelDomain != "" {
		go s.publishPanel()
	}
	s.auth.Start(w, r)
	http.Redirect(w, r, "/?msg=Configura%C3%A7%C3%A3o+conclu%C3%ADda.+Bem-vindo%21", http.StatusSeeOther)
}

// defaultAppUser is the unprivileged account apps run as; the setup form submits it without asking,
// and it can only be created when the panel runs as root.
func defaultAppUser() string {
	if os.Geteuid() == 0 {
		return "brapps"
	}
	return ""
}

type errMsg string

func (e errMsg) Error() string { return string(e) }

// readSettingsForm overlays submitted values on cur. Empty secret fields keep the stored value.
func readSettingsForm(r *http.Request, cur settings.Settings, setup bool) settings.Settings {
	v := func(k string) string { return strings.TrimSpace(r.PostFormValue(k)) }
	set := cur
	set.PanelDomain = strings.ToLower(v("panel_domain"))
	set.AcmeEmail = v("acme_email")
	if r.PostForm.Has("public_ip") {
		set.PublicIP = v("public_ip")
	}
	set.AppUser = v("app_user")
	if !setup && r.PostForm.Has("node_version") {
		if set.NodeVersion = v("node_version"); set.NodeVersion == "" {
			set.NodeVersion = nodeenv.DefaultVersion
		}
	}
	if !setup {
		for k, dst := range map[string]*string{"nginx_dir": &set.NginxDir, "acme_root": &set.AcmeRoot, "cert_dir": &set.CertDir, "unit_dir": &set.UnitDir, "db_user": &set.DBUser, "cluster_port": &set.ClusterPort, "wg_port": &set.WGPort, "wg_mode": &set.WGMode, "wg_firewall": &set.WGFirewall} {
			if r.PostForm.Has(k) {
				*dst = v(k)
			}
		}
	}
	if !setup {
		if r.PostFormValue("clear_cloudflare") == "on" {
			set.CloudflareToken, set.CloudflareEmail = "", ""
		} else {
			set.CloudflareEmail = v("cloudflare_email")
			if t := v("cloudflare_token"); t != "" {
				set.CloudflareToken = t
			}
		}
	}
	if !setup && r.PostForm.Has("ai_model") { // the AI card was part of the submitted form
		if r.PostFormValue("clear_ai") == "on" {
			set.AIKey, set.AIModel = "", ""
		} else {
			set.AIFormat, set.AIBaseURL, set.AIModel = v("ai_format"), strings.TrimRight(v("ai_base_url"), "/"), v("ai_model")
			if k := v("ai_key"); k != "" {
				set.AIKey = k
			}
		}
	}
	if !setup && r.PostFormValue("clear_github") == "on" {
		set.GitHubAppID, set.GitHubKey, set.GitHubWebhookSecret, set.GitHubAppSlug = "", "", "", ""
		return set
	}
	set.GitHubAppID = v("github_app_id")
	if key := strings.TrimSpace(strings.ReplaceAll(r.PostFormValue("github_key"), "\r\n", "\n")); key != "" {
		set.GitHubKey = key + "\n"
	} else if setup {
		set.GitHubKey = ""
	}
	if secret := v("webhook_secret"); secret != "" || setup {
		set.GitHubWebhookSecret = secret
	}
	return set
}

func (s *Server) handleSettings(w http.ResponseWriter, r *http.Request) {
	cur := s.settings()
	fail := func(code int, msg string) {
		w.WriteHeader(code)
		s.render(w, r, page{Error: msg})
	}
	set := readSettingsForm(r, cur, false)
	passwordChanged := false
	if np := r.PostFormValue("new_password"); np != "" {
		switch {
		case !settings.VerifyPassword(r.PostFormValue("current_password"), cur.AdminHash):
			fail(http.StatusForbidden, "senha atual incorreta")
			return
		case np != r.PostFormValue("new_password2"):
			fail(http.StatusUnprocessableEntity, "as novas senhas não conferem")
			return
		}
		if err := settings.ValidatePassword(np); err != nil {
			fail(http.StatusUnprocessableEntity, err.Error())
			return
		}
		h, err := settings.HashPassword(np)
		if err != nil {
			fail(http.StatusInternalServerError, err.Error())
			return
		}
		set.AdminHash, passwordChanged = h, true
	}
	if err := settings.Validate(set); err != nil {
		fail(http.StatusUnprocessableEntity, err.Error())
		return
	}
	if set.CloudflareToken != "" && (set.CloudflareToken != cur.CloudflareToken || set.CloudflareEmail != cur.CloudflareEmail) {
		// Reject a wrong credential now instead of failing silently at the next deploy.
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		err := cloudflare.New(set.CloudflareEmail, set.CloudflareToken).Check(ctx)
		cancel()
		if err != nil {
			fail(http.StatusUnprocessableEntity, err.Error())
			return
		}
	}
	if set.AppUser != cur.AppUser {
		if err := settings.EnsureAppUser(set.AppUser); err != nil {
			fail(http.StatusUnprocessableEntity, err.Error())
			return
		}
	}
	if err := s.applySettings(set); err != nil {
		fail(http.StatusInternalServerError, err.Error())
		return
	}
	if set.NodeVersion != cur.NodeVersion && nodeenv.Available() {
		s.node.Start() // installs the new version in the background and relinks node/npm
	}
	if set.WGModeN() != cur.WGModeN() || set.WGPortN() != cur.WGPortN() {
		s.resyncNetwork() // the shape of the private network changed: every server gets its new peers
	}
	if passwordChanged { // end every session, including attackers', then keep this one
		s.auth.RevokeAll()
		s.auth.Start(w, r)
	}
	if set.PanelDomain != cur.PanelDomain || set.AcmeEmail != cur.AcmeEmail {
		if set.PanelDomain != "" {
			go s.publishPanel()
		} else {
			go func() { _ = deploy.NginxFromSettings(cur).Remove(context.Background(), os.Stderr, "_panel") }()
		}
	}
	http.Redirect(w, r, "/settings?msg=Configura%C3%A7%C3%B5es+salvas.", http.StatusSeeOther)
}

// tailBuf keeps the last bytes written to it; certbot's and nginx's output goes through it
// so a failed publication can say why. Safe for the concurrent stdout/stderr copies.
type tailBuf struct {
	mu sync.Mutex
	b  []byte
}

func (t *tailBuf) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.b = append(t.b, p...)
	if len(t.b) > 8192 {
		t.b = t.b[len(t.b)-8192:]
	}
	return len(p), nil
}

// reason picks the most telling line: Let's Encrypt's "Detail:" if present, else the last line.
func (t *tailBuf) reason() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	var last, detail string
	for _, l := range strings.Split(string(t.b), "\n") {
		if l = strings.TrimSpace(l); l == "" {
			continue
		}
		last = l
		if strings.HasPrefix(l, "Detail:") {
			detail = l
		}
	}
	if detail != "" {
		return detail
	}
	return last
}

// publishPanel exposes the panel itself on the configured panel domain (needed to receive GitHub
// webhooks) and records the outcome for the GitHub page. One run at a time.
func (s *Server) publishPanel() {
	s.pubMu.Lock()
	if s.pubRunning {
		s.pubMu.Unlock()
		return
	}
	s.pubRunning, s.pubErr = true, ""
	s.pubMu.Unlock()

	err := s.publishPanelNow()
	s.pubMu.Lock()
	s.pubRunning, s.pubErr = false, ""
	if err != nil {
		s.pubErr = err.Error()
		log.Printf("publicação do painel: %v", err)
	}
	s.pubMu.Unlock()
}

func (s *Server) publishPanelNow() error {
	set := s.settings()
	host, port, err := net.SplitHostPort(s.cfg.Addr)
	if err != nil {
		return fmt.Errorf("endereço de escuta inválido: %w", err)
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	tail := &tailBuf{}
	site := nginx.Site{Key: "_panel", Domain: set.PanelDomain, Upstream: net.JoinHostPort(host, port), MaxBody: "6m"}
	out := io.MultiWriter(os.Stderr, tail)
	// Without the A record the certificate can never be issued: create it first, so it propagates
	// while nginx is prepared.
	s.dep.PointDNS(ctx, out, set.PanelDomain)
	// The panel's own server may lack nginx (installed without the script, or removed since).
	if err := deploy.EnsureEdgeTools(ctx, out, s.dep.Server, "neste servidor"); err != nil {
		return err
	}
	mgr := deploy.NginxFromSettings(set)
	if err := mgr.Ensure(ctx, out, site); err != nil {
		return err
	}
	if !mgr.HasCert(set.PanelDomain) { // Ensure keeps the site on HTTP when issuance fails
		if set.AcmeEmail == "" {
			return errors.New("informe o e-mail do Let's Encrypt em Configurações para emitir o SSL")
		}
		return fmt.Errorf("o certificado não foi emitido (%s)", tail.reason())
	}
	log.Printf("painel publicado em %s", set.PanelDomain)
	return nil
}

// handleGitHubPublish retries the panel publication (Nginx + SSL) for the saved domain.
func (s *Server) handleGitHubPublish(w http.ResponseWriter, r *http.Request) {
	if s.settings().PanelDomain == "" {
		s.githubPage(w, r, http.StatusUnprocessableEntity, "Defina o domínio do painel primeiro.")
		return
	}
	go s.publishPanel()
	http.Redirect(w, r, "/github?msg="+url.QueryEscape("Tentando publicar o painel de novo; a página atualiza sozinha."), http.StatusSeeOther)
}
