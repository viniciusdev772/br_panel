package server

import (
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/viniciusdev772/br_panel/internal/auth"
	"github.com/viniciusdev772/br_panel/internal/store"
)

// The deploy trigger is a secret URL for CI: a POST to it starts a deploy of one app. It is the
// second route outside protected() (the first is the GitHub webhook), so it is deliberately small:
//
//   - the secret has 256 random bits and only its SHA-256 is stored (shown once, like an API token);
//   - the secret is the whole credential: Authorization: Bearer <token> on /hooks/deploy is the
//     documented form, POST /hooks/deploy/<token> exists for tools that cannot set headers;
//   - an unknown, regenerated or disabled token is a 404 (no way to tell them apart), and every
//     failure counts against a separate lockout so an attacker cannot lock the admin out of /login;
//   - the body is read up to 1 KiB and ignored.
const (
	deployTokenPrefix = "brd_"
	hookMaxBody       = 1 << 10
	hookPath          = "/hooks/deploy"
)

// isHookPath is true for the trigger routes: they carry their own credential, so the panel's
// API-token check must not look at their Authorization header.
func isHookPath(p string) bool { return p == hookPath || strings.HasPrefix(p, hookPath+"/") }

// validDeployToken is the cheap shape check done before any lookup.
func validDeployToken(t string) bool {
	if !strings.HasPrefix(t, deployTokenPrefix) || len(t) > 128 {
		return false
	}
	for _, c := range t {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

func (s *Server) handleDeployHook(w http.ResponseWriter, r *http.Request) {
	ip := auth.ClientIP(r)
	if s.hookFails.Locked(ip) {
		http.Error(w, "muitas tentativas; aguarde um minuto", http.StatusTooManyRequests)
		return
	}
	secret := r.PathValue("token")
	if secret == "" && hasBearer(r) {
		secret = strings.TrimSpace(r.Header.Get("Authorization")[len("Bearer "):])
	}
	a, ok := s.appByDeploySecret(secret)
	if !ok {
		s.hookFails.Fail(ip)
		http.NotFound(w, r)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, hookMaxBody)
	if _, err := io.Copy(io.Discard, r.Body); err != nil {
		http.Error(w, "corpo grande demais (máximo 1 KiB)", http.StatusRequestEntityTooLarge)
		return
	}
	reason := "URL de deploy (CI)"
	var started bool
	if r.URL.Query().Get("clean") == "1" {
		started = s.dep.StartClean(a.Name, reason+", do zero")
	} else {
		started = s.dep.Start(a.Name, reason)
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusAccepted)
	if started {
		fmt.Fprintf(w, "deploy de %s iniciado\n", a.Name)
		return
	}
	s.dep.MarkPending(a.Name) // one more run after the one in progress, like a push during a deploy
	fmt.Fprintf(w, "já há um deploy de %s em andamento; outro roda quando ele terminar\n", a.Name)
}

// appByDeploySecret finds the app a secret belongs to. The stored hash is compared again in
// constant time, so the answer does not depend on how much of it matched.
func (s *Server) appByDeploySecret(secret string) (store.App, bool) {
	if !validDeployToken(secret) {
		return store.App{}, false
	}
	hash := hashToken(secret)
	a, ok := s.store.AppByDeployToken(hash)
	if !ok || !auth.ConstEqual(s.store.DeployTokenHash(a.Name), hash) {
		return store.App{}, false
	}
	return a, true
}

// handleHookManage turns the deploy URL of an app on (action=create), replaces its secret
// (action=regenerate) or turns it off (action=off). The new secret is shown once, on the page
// that answers the POST (never in a redirect, which would put it in the browser history).
func (s *Server) handleHookManage(w http.ResponseWriter, r *http.Request) {
	a, ok := s.appFor(w, r)
	if !ok {
		return
	}
	fail := func(msg string) {
		http.Redirect(w, r, "/apps/"+a.Name+"?msg="+url.QueryEscape("Falha: "+msg)+"#configuracoes", http.StatusSeeOther)
	}
	action := r.PostFormValue("action")
	switch action {
	case "off":
		if err := s.store.SetDeployToken(a.Name, ""); err != nil {
			fail(err.Error())
			return
		}
		s.store.AddEvent("app", a.Name, "URL de deploy desativada")
		http.Redirect(w, r, "/apps/"+a.Name+"?msg="+url.QueryEscape("URL de deploy desativada.")+"#configuracoes", http.StatusSeeOther)
	case "create", "regenerate":
		if action == "create" && s.store.HasDeployToken(a.Name) {
			fail("a URL de deploy já está ativa; use regenerar para trocar o segredo")
			return
		}
		secret := deployTokenPrefix + auth.RandomToken(32)
		if err := s.store.SetDeployToken(a.Name, hashToken(secret)); err != nil {
			fail(err.Error())
			return
		}
		s.store.AddEvent("app", a.Name, "URL de deploy "+map[string]string{"create": "ativada", "regenerate": "regenerada"}[action])
		if viaCLI(r) {
			writeJSON(w, map[string]string{"flash": "URL de deploy pronta.", "token": secret, "url": s.hookBase(r) + hookPath})
			return
		}
		p := s.appPage(a)
		p.Flash = "URL de deploy pronta. Copie agora: o segredo não será mostrado de novo."
		p.NewToken, p.HookBase = secret, s.hookBase(r)
		s.render(w, r, "app", p)
	default:
		fail("ação inválida (use create, regenerate ou off)")
	}
}

// hookBase is the address CI should call: the panel domain over https when there is one.
func (s *Server) hookBase(r *http.Request) string {
	if d := s.settings().PanelDomain; d != "" {
		return "https://" + d
	}
	scheme := "http"
	if auth.IsHTTPS(r) {
		scheme = "https"
	}
	return scheme + "://" + r.Host
}
