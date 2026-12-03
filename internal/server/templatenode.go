package server

import (
	"errors"

	"github.com/viniciusdev772/br_panel/internal/store"
	"github.com/viniciusdev772/br_panel/internal/templates"
)

// checkTemplateNode validates the server chosen for a template install (the form field "node",
// docs/adr/0010): the same checks as an app made by hand, plus what a template brings along that a
// server other than this one cannot serve yet.
func (s *Server) checkTemplateNode(a store.App, plan templates.Plan) error {
	if a.Node == "" {
		return nil
	}
	if err := s.checkAppNode(a, nil); err != nil {
		return err
	}
	if plan.Docker != nil && len(plan.Docker.Needs) > 0 {
		// The databases a template creates are containers of this server, listening on its
		// loopback: an app on another server would never reach them.
		return errors.New("este modelo cria um banco de dados junto, e o banco em contêiner ainda só roda em \"Este servidor\": instale este modelo em \"Este servidor\"")
	}
	if len(plan.Mounts) > 0 || (plan.Docker != nil && len(plan.Docker.Mounts) > 0) {
		return errors.New("este modelo guarda dados numa pasta guardada, que ainda não é criada em outro servidor; instale-o em \"Este servidor\"")
	}
	return nil
}
