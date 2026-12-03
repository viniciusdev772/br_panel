package server

import (
	"net/http"

	"github.com/viniciusdev772/br_panel/internal/cli"
)

// GET /api/v1/cli-catalog is the command list of the CLI (the single source of --help, the guide and
// the classic /cli page) for the "Acesso remoto" screen, plus the prompt pasted into AI agents. It
// is static content: no token, no server data.

type cliFlagView struct {
	Name  string `json:"name"`
	Value string `json:"value,omitempty"`
	Desc  string `json:"desc"`
}

type cliCmdView struct {
	Name     string        `json:"name"`
	Usage    string        `json:"usage"`
	Summary  string        `json:"summary"`
	Aliases  []string      `json:"aliases,omitempty"`
	Danger   bool          `json:"danger,omitempty"` // asks for --yes
	Flags    []cliFlagView `json:"flags,omitempty"`
	Examples []string      `json:"examples,omitempty"`
}

type cliGroupView struct {
	Name string       `json:"name"`
	Cmds []cliCmdView `json:"cmds"`
}

type cliCatalogView struct {
	Count  int            `json:"count"`
	Prompt string         `json:"prompt"`
	Groups []cliGroupView `json:"groups"`
}

func (s *Server) handleAPICLICatalog(w http.ResponseWriter, r *http.Request) {
	out := cliCatalogView{Count: len(cli.Catalog), Prompt: cli.Prompt, Groups: []cliGroupView{}}
	for _, g := range cli.Groups() {
		gv := cliGroupView{Name: g.Name, Cmds: []cliCmdView{}}
		for _, c := range g.Cmds {
			cv := cliCmdView{Name: c.Name, Usage: c.Usage(), Summary: c.Summary, Aliases: c.Aliases, Danger: c.Danger, Examples: c.Examples}
			for _, f := range c.Flags {
				cv.Flags = append(cv.Flags, cliFlagView{Name: f.Name, Value: f.Value, Desc: f.Desc})
			}
			gv.Cmds = append(gv.Cmds, cv)
		}
		out.Groups = append(out.Groups, gv)
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, out)
}
