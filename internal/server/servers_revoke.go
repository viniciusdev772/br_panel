package server

import (
	"net/http"
	"net/url"

	"github.com/viniciusdev772/br_panel/internal/validate"
)

// handleInviteRevoke cancels the pending invitations of a server name: the command already handed
// out stops working at once (POST /servers/invites/{name}/revoke).
func (s *Server) handleInviteRevoke(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	msg := "Falha: não há convite pendente para esse servidor."
	if validate.Name(name) == nil {
		if n := s.store.RevokeInvites(name); n > 0 {
			msg = "Convite do servidor " + name + " revogado. O comando que ele gerou não funciona mais."
			s.store.AddEvent("app", name, "Convite de servidor revogado")
		}
	}
	http.Redirect(w, r, "/servers/?msg="+url.QueryEscape(msg), http.StatusSeeOther)
}
