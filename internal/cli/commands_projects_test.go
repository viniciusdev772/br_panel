package cli

import (
	"strings"
	"testing"
)

func TestResolveProjects(t *testing.T) {
	for _, tc := range []struct {
		in, want string
		rest     int
	}{
		{"projects", "projects list", 0},
		{"projetos ls", "projects list", 0},
		{"project show loja", "projects show", 1},
		{"projects new loja", "projects create", 1},
		{"projects set loja --title x", "projects edit", 3},
		{"projects add loja pg", "projects add", 2},
		{"projects remove loja pg", "projects remove", 2}, // remove here takes a service out, it never deletes
		{"projects rm loja --yes", "projects delete", 2},
	} {
		c, rest := resolve(strings.Fields(tc.in))
		if c == nil || c.Name != tc.want || len(rest) != tc.rest {
			t.Errorf("%q -> %v, rest %v; quero %s com %d resto", tc.in, c, rest, tc.want, tc.rest)
		}
	}
}

// Mistakes are caught before the panel is contacted.
func TestProjectsUsageErrors(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"projects", "delete", "loja"}, "--yes"},
		{[]string{"projects", "edit", "loja"}, "--title"},
		{[]string{"projects", "add", "loja"}, "USO: brpanel projects add NOME SERVICO"},
		{[]string{"projects", "create"}, "USO: brpanel projects create NOME"},
	} {
		code, _, errs := runCLI(t, tc.args...)
		if code != 2 || !strings.HasPrefix(errs, "ERRO:") || !strings.Contains(errs, tc.want) {
			t.Errorf("%v: %d %q", tc.args, code, errs)
		}
	}
}
