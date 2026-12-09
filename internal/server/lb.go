package server

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/viniciusdev772/br_panel/internal/deploy"
	"github.com/viniciusdev772/br_panel/internal/store"
	"github.com/viniciusdev772/br_panel/internal/validate"
)

// handleAPILBList returns every configured DNS load-balancing group with its members, public IPs,
// in-memory health state and live DNS A records (GET /api/lb).
func (s *Server) handleAPILBList(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	list := s.dep.LBList(ctx)
	if list == nil {
		list = []deploy.LBGroupStatus{}
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, list)
}

// handleAPILBShow returns the status of a single DNS load-balancing group (GET /api/lb/{domain}).
func (s *Server) handleAPILBShow(w http.ResponseWriter, r *http.Request) {
	domain := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(r.PathValue("domain")), "."))
	if err := validate.Domain(domain); err != nil {
		http.Error(w, "domínio inválido", http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	st, err := s.dep.LBStatus(ctx, domain)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			http.NotFound(w, r)
			return
		}
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, st)
}

// handleLBAdd adds a clone (or leader) to the DNS load-balancing group of domain (POST /lb/{domain}/add).
// Form field: "app".
func (s *Server) handleLBAdd(w http.ResponseWriter, r *http.Request) {
	fail := func(msg string) {
		w.WriteHeader(http.StatusUnprocessableEntity)
		s.render(w, r, page{Error: msg})
	}
	domain := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(r.PathValue("domain")), "."))
	if err := validate.Domain(domain); err != nil {
		fail("domínio inválido: " + err.Error())
		return
	}
	appName := strings.TrimSpace(r.PostFormValue("app"))
	if appName == "" {
		fail("informe a aplicação (campo app)")
		return
	}
	if err := validate.Name(appName); err != nil {
		fail("nome de aplicação inválido: " + err.Error())
		return
	}

	// Installing nginx/certbot and requesting certificates on the remote server can exceed the
	// default 30 s HTTP write timeout; bound the call by context instead.
	_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Minute)
	defer cancel()

	if _, err := s.dep.LBAdd(ctx, domain, appName); err != nil {
		fail(err.Error())
		return
	}
	msg := appName + " adicionado ao balanceamento DNS de " + domain + "."
	http.Redirect(w, r, "/?msg="+url.QueryEscape(msg), http.StatusSeeOther)
}

// handleLBRemove removes a member from the DNS load-balancing group of domain (POST /lb/{domain}/remove).
// Form field: "app".
func (s *Server) handleLBRemove(w http.ResponseWriter, r *http.Request) {
	fail := func(msg string) {
		w.WriteHeader(http.StatusUnprocessableEntity)
		s.render(w, r, page{Error: msg})
	}
	domain := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(r.PathValue("domain")), "."))
	if err := validate.Domain(domain); err != nil {
		fail("domínio inválido: " + err.Error())
		return
	}
	appName := strings.TrimSpace(r.PostFormValue("app"))
	if appName == "" {
		fail("informe a aplicação (campo app)")
		return
	}
	if err := validate.Name(appName); err != nil {
		fail("nome de aplicação inválido: " + err.Error())
		return
	}

	_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()

	if err := s.dep.LBRemove(ctx, domain, appName); err != nil {
		fail(err.Error())
		return
	}
	msg := appName + " removido do balanceamento DNS de " + domain + "."
	http.Redirect(w, r, "/?msg="+url.QueryEscape(msg), http.StatusSeeOther)
}
