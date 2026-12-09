package server

import (
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/viniciusdev772/br_panel/internal/node"
	"github.com/viniciusdev772/br_panel/internal/store"
	"github.com/viniciusdev772/br_panel/internal/validate"
)

// vários servidores (docs/adr/0010): the server an app runs on is the form field "node"; empty or
// "local" is this server.

// formNode reads the posted server. On an edit a form that does not send the field (the CLI, an
// older screen) keeps the app where it is.
func formNode(r *http.Request, old *store.App) string {
	v := strings.TrimSpace(r.PostFormValue("node"))
	if old != nil && !r.PostForm.Has("node") {
		return old.Node
	}
	if v == node.LocalName {
		return ""
	}
	return v
}

// formEdge reads the posted edge ("", "panel" or "node"). On an edit a form that does not send
// the field keeps the stored edge.
func formEdge(r *http.Request, old *store.App) string {
	v := strings.TrimSpace(r.PostFormValue("edge"))
	if old != nil && !r.PostForm.Has("edge") {
		return old.Edge
	}
	return v
}

// checkAppNode accepts this server or an existing other one for a systemd app, and refuses to move
// an app that was already published (moving is not supported yet).
func (s *Server) checkAppNode(a store.App, old *store.App) error {
	if old != nil && old.Node != a.Node && (old.Status != store.StatusIdle || !old.LastDeploy.IsZero()) {
		return errors.New("para mudar o servidor de uma aplicação já publicada use \"Mover\" (POST /apps/NOME/move): ela sobe no servidor novo antes de sair do antigo")
	}
	if a.Node == "" {
		return nil
	}
	if validate.Name(a.Node) != nil {
		return errors.New("servidor inválido")
	}
	if _, ok := s.store.GetNode(a.Node); !ok {
		return fmt.Errorf("o servidor %q não existe; veja a lista em Servidores", a.Node)
	}
	if a.IsDocker() {
		// The containers run through the agent's Docker proxy. An image needs no apps user; a
		// build clones the repository there, as that user (see deploy/docker_remote.go).
		if err := s.dep.CheckRemoteDocker(a); err != nil {
			return err
		}
		if a.Docker.NeedsRepo() && s.settings().AppUser == "" {
			return errors.New("construir a imagem em outro servidor exige o usuário das apps (Configurações → usuário das aplicações)")
		}
		return nil
	}
	if s.settings().AppUser == "" {
		return errors.New("publicar em outro servidor exige o usuário das apps (Configurações → usuário das aplicações)")
	}
	return nil
}
