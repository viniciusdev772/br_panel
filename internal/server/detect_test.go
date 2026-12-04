package server

import (
	"strings"
	"testing"

	"github.com/viniciusdev772/br_panel/internal/deploy"
	"github.com/viniciusdev772/br_panel/internal/detect"
)

// The hint carries the Dockerfile path and context from the repository root: a Docker app has no
// project folder, so the form must send them as they are (zapleads: apps/api/Dockerfile, ".").
func TestHintDockerPaths(t *testing.T) {
	for _, c := range []struct {
		name              string
		res               deploy.RepoDetection
		source, file, ctx string
		noteHas           string
	}{
		{"na raiz", deploy.RepoDetection{Dockerfile: "Dockerfile", DockerContext: "."}, "dockerfile", "Dockerfile", ".", "tem um Dockerfile:"},
		{"monorepo, contexto na raiz", deploy.RepoDetection{Dockerfile: "apps/api/Dockerfile", DockerContext: "."}, "dockerfile", "apps/api/Dockerfile", ".", "a raiz do repositório"},
		{"monorepo, contexto na pasta", deploy.RepoDetection{Dockerfile: "apps/web/Dockerfile", DockerContext: "apps/web"}, "dockerfile", "apps/web/Dockerfile", "apps/web", "a pasta apps/web"},
		{"compose em subpasta", deploy.RepoDetection{Compose: "infra/compose.yaml"}, "compose", "infra/compose.yaml", "", "infra/compose.yaml"},
	} {
		c.res.Det = &detect.Detection{Kind: "Node.js (npm)"}
		h := hintDocker(c.res)
		if h == nil || h.Source != c.source || h.File != c.file || h.Context != c.ctx {
			t.Errorf("%s: %+v", c.name, h)
			continue
		}
		if n := c.res.Det.Notes; len(n) != 1 || !strings.Contains(n[0], c.noteHas) {
			t.Errorf("%s: notas %q", c.name, n)
		}
	}
	if hintDocker(deploy.RepoDetection{}) != nil {
		t.Error("sem Dockerfile nem Compose não há sugestão")
	}
}
