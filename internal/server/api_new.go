package server

import (
	"net/http"
	"sort"
)

// newProjectInfo is what the "Novo serviço" assistant of the new interface (ADR 0009) needs before
// its first question and that the classic form gets from its template: whether repositories can be
// listed from the GitHub App, the automatic address and the names already in use.
type newProjectInfo struct {
	// GitHub is true when the GitHub App is configured: GET /api/github/repos lists repositories and
	// pushes can publish again.
	GitHub bool `json:"github"`
	// AutoBase is what follows the app name in the automatic address ("192-0-2-10.sslip.io"); empty
	// when the server's public IP is unknown, and then domain=auto is refused.
	AutoBase string `json:"auto_base,omitempty"`
	// Taken are the names of apps and databases, which share one name space.
	Taken []string `json:"taken"`
}

// handleNewProjectInfo is a read: the assistant creates the app with the same POST /apps the
// classic form, the CLI and the AI use.
func (s *Server) handleNewProjectInfo(w http.ResponseWriter, r *http.Request) {
	info := newProjectInfo{GitHub: s.githubApp() != nil, AutoBase: s.autoBase(), Taken: []string{}}
	for _, a := range s.store.List() {
		info.Taken = append(info.Taken, a.Name)
	}
	for _, d := range s.store.ListDatabases() {
		info.Taken = append(info.Taken, d.Name)
	}
	sort.Strings(info.Taken)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, info)
}
