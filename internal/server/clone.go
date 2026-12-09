package server

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/viniciusdev772/br_panel/internal/deploy"
	"github.com/viniciusdev772/br_panel/internal/node"
	"github.com/viniciusdev772/br_panel/internal/validate"
)

// handleAppClone creates a ready-image clone of a Docker app on another server (POST /apps/{name}/clone).
// Fields: "to" (destination server name or "local") and optional "name" (new app name).
func (s *Server) handleAppClone(w http.ResponseWriter, r *http.Request) {
	a, ok := s.appFor(w, r)
	if !ok {
		return
	}
	fail := func(msg string) {
		w.WriteHeader(http.StatusUnprocessableEntity)
		s.render(w, r, page{Error: msg})
	}
	to := strings.TrimSpace(r.PostFormValue("to"))
	if to == "" {
		fail("informe o servidor de destino (to)")
		return
	}
	if to != node.LocalName && validate.Name(to) != nil {
		fail("servidor de destino inválido")
		return
	}
	toNorm := to
	if toNorm == node.LocalName {
		toNorm = ""
	}
	if toNorm == a.Node {
		fail("o servidor de destino precisa ser diferente do servidor atual da aplicação")
		return
	}
	name := strings.TrimSpace(r.PostFormValue("name"))
	if name != "" {
		if err := validate.Name(name); err != nil {
			fail(err.Error())
			return
		}
	}

	// Shipping an image can exceed the default HTTP write timeout; bound it by context instead.
	_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Minute)
	defer cancel()

	clone, err := s.dep.Clone(ctx, a.Name, deploy.CloneSpec{Node: to, Name: name})
	if err != nil {
		fail(err.Error())
		return
	}
	msg := "Clone " + clone.Name + " criado em " + serverName(to) + " com a imagem pronta de " + a.Name + ". Teste antes de promover."
	http.Redirect(w, r, "/apps/"+clone.Name+"?msg="+url.QueryEscape(msg), http.StatusSeeOther)
}

// handleAppTest probes an app privately on its own server and returns JSON with status, latency
// and at most 4 KiB of the response body, without headers (POST /apps/{name}/test).
func (s *Server) handleAppTest(w http.ResponseWriter, r *http.Request) {
	a, ok := s.appFor(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	res, err := s.dep.TestClone(ctx, a.Name)
	if err != nil {
		w.WriteHeader(http.StatusUnprocessableEntity)
		s.render(w, r, page{Error: err.Error()})
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, res)
}

// handleAppPromote safely moves the main domain and extra domains from the origin app to a
// healthy clone (POST /apps/{name}/promote).
func (s *Server) handleAppPromote(w http.ResponseWriter, r *http.Request) {
	a, ok := s.appFor(w, r)
	if !ok {
		return
	}
	_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Minute)
	defer cancel()

	if err := s.dep.PromoteClone(ctx, a.Name); err != nil {
		w.WriteHeader(http.StatusUnprocessableEntity)
		s.render(w, r, page{Error: err.Error()})
		return
	}
	msg := "Clone promovido: " + a.Name + " agora atende o domínio. A origem segue rodando sem domínio."
	http.Redirect(w, r, "/apps/"+a.Name+"?msg="+url.QueryEscape(msg), http.StatusSeeOther)
}
