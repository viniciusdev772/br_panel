package detect

// AutoReadFiles are the checkout files the Dockerfile generator (and the code that prepares its
// build context) reads. The repository is hostile and the reader runs as root, so none of them
// may be a symbolic link; the panel and the agent both check this list.
var AutoReadFiles = []string{
	"package.json", "pnpm-lock.yaml", "yarn.lock", "bun.lockb", "bun.lock", "package-lock.json", "npm-shrinkwrap.json",
	".yarnrc.yml", ".nvmrc", ".node-version", "go.mod", "go.work", "Cargo.toml", "Cargo.lock", "requirements.txt",
	"pyproject.toml", "Pipfile", ".python-version", "runtime.txt", "Gemfile", "Gemfile.lock", ".ruby-version",
	"composer.json", "composer.lock", "Procfile", "brpanel.json", ".dockerignore",
}
