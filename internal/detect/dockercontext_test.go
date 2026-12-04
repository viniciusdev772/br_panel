package detect

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDockerContext(t *testing.T) {
	// A monorepo like zapleads: the API's Dockerfile copies the root lockfile and the workspace
	// manifests, so it only builds with the whole repository as the context.
	monorepo := map[string]string{
		"package.json":           `{"workspaces":["apps/*"]}`,
		"package-lock.json":      "{}",
		"apps/api/package.json":  `{"name":"api"}`,
		"apps/api/src/server.ts": "",
		"apps/web/package.json":  `{"name":"web"}`,
	}
	with := func(df string) map[string]string {
		m := map[string]string{"apps/api/Dockerfile": df}
		for k, v := range monorepo {
			m[k] = v
		}
		return m
	}
	for _, c := range []struct {
		name       string
		files      map[string]string
		dockerfile string
		want       string
	}{
		{"na raiz", map[string]string{"Dockerfile": "FROM x\nCOPY . .\n"}, "Dockerfile", "."},
		{"monorepo com o lockfile da raiz", with("FROM node:24-slim\nWORKDIR /app\nCOPY package.json package-lock.json ./\nCOPY apps/api/package.json apps/api/\nCOPY apps/web/package.json apps/web/\nRUN npm ci -w api\nCOPY apps/api apps/api\n"), "apps/api/Dockerfile", "."},
		{"escrito para a própria pasta", with("FROM node:24-slim\nCOPY package.json ./\nCOPY src ./src\n"), "apps/api/Dockerfile", "apps/api"},
		{"só COPY . .", with("FROM node:24-slim\nCOPY . .\n"), "apps/api/Dockerfile", "apps/api"},
		{"sem COPY", with("FROM nginx\n"), "apps/api/Dockerfile", "apps/api"},
		{"linha continuada e forma JSON", with("FROM x\nCOPY --chown=node:node \\\n  package-lock.json \\\n  ./\nCOPY [\"apps/api/src\", \"/app/src\"]\n"), "apps/api/Dockerfile", "."},
		{"curinga", with("FROM x\nCOPY apps/*/package.json ./\n"), "apps/api/Dockerfile", "."},
		{"estágio, URL e variável não contam", with("FROM x AS b\nFROM y\nCOPY --from=b /out/package-lock.json ./\nADD https://example.com/x.tgz /x\nCOPY $SRC ./\nCOPY src ./src\n"), "apps/api/Dockerfile", "apps/api"},
		{"comentário não conta", with("FROM x\n# COPY package-lock.json ./\nCOPY src ./src\n"), "apps/api/Dockerfile", "apps/api"},
		{"subir de pasta não acha nada", with("FROM x\nCOPY ../../package-lock.json ./\nCOPY src ./src\n"), "apps/api/Dockerfile", "apps/api"},
		{"caminho do Dockerfile malicioso", with("FROM x\n"), "../../etc/Dockerfile", "."},
		{"caminho com injeção", with("FROM x\n"), "apps/api/Dockerfile;rm -rf /", "."},
	} {
		repo := project(t, c.files)
		if got := DockerContext(repo, c.dockerfile); got != c.want {
			t.Errorf("%s: contexto %q, queria %q", c.name, got, c.want)
		}
	}
}

// A link inside the repository that points out of it must not make a source "exist".
func TestDockerContextIgnoresLinksOut(t *testing.T) {
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "package-lock.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	repo := project(t, map[string]string{
		"apps/api/Dockerfile":   "FROM x\nCOPY fora/package-lock.json ./\nCOPY package.json ./\n",
		"apps/api/package.json": "{}",
		"apps/api/fora/.keep":   "",
		"package.json":          "{}",
	})
	if err := os.Symlink(outside, filepath.Join(repo, "fora")); err != nil {
		t.Skip(err)
	}
	if err := os.Remove(filepath.Join(repo, "apps/api/fora/.keep")); err != nil {
		t.Fatal(err)
	}
	if got := DockerContext(repo, "apps/api/Dockerfile"); got != "apps/api" {
		t.Errorf("contexto %q: o atalho para fora contou como arquivo do repositório", got)
	}
}
