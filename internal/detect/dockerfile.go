package detect

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// DockerfileOptions tunes the generated Dockerfile.
type DockerfileOptions struct {
	// BaseImagePrefix is prepended to every base image name (a registry mirror such as
	// "mirror.gcr.io/library/"); it ends with "/" or is empty.
	BaseImagePrefix string
	// Port is the port INSIDE the container; 0 uses the one of the detected kind.
	Port int
	// Build and Start replace the derived commands. They are the admin's own (the app form), so
	// they are written as given after a control-character check, exactly like a Dockerfile of
	// their own would.
	Build, Start string
}

// DockerPlan is the result of inspecting a checkout for a generated Dockerfile.
type DockerPlan struct {
	Kind       string   // "Node.js (pnpm)", "Go", "Site estático"...
	Port       int      // port the app listens on inside the container
	Dockerfile string   // the file's text
	Ignore     string   // content of a default .dockerignore, for repositories without one
	Notes      []string // things worth telling the user
}

// ErrNoProject is returned when the checkout is none of the kinds the generator knows.
var ErrNoProject = errors.New("não reconheci o tipo do projeto para gerar o Dockerfile (procurei package.json, go.mod, Cargo.toml, requirements.txt, pyproject.toml, Gemfile, composer.json e index.html). Adicione um Dockerfile ao repositório e use a origem \"Dockerfile\"")

// Dockerfile generates the Dockerfile of the project in dir. rootDir is the folder of the app
// inside the repository ("" for the repository root); when set, the build context is the whole
// repository and the app's folder becomes the WORKDIR, so workspaces build from their lockfile.
func Dockerfile(dir, rootDir string, o DockerfileOptions) (string, error) {
	p, err := PlanDockerfile(dir, rootDir, o)
	if err != nil {
		return "", err
	}
	return p.Dockerfile, nil
}

// PlanDockerfile is Dockerfile plus what the generator learnt about the project. It re-inspects
// the checkout (lockfiles, engines, go.mod, workspace roots...) instead of trusting the strings
// of Detect: everything that reaches a RUN line is either a fixed command, a name validated by
// the same patterns as Detect, or a value passed through shellQuote.
func PlanDockerfile(dir, rootDir string, o DockerfileOptions) (*DockerPlan, error) {
	if rootDir != "" {
		rootDir = path.Clean(filepath.ToSlash(rootDir))
		if !safeRel(rootDir) {
			return nil, fmt.Errorf("diretório raiz %q inválido", rootDir)
		}
	}
	if o.BaseImagePrefix != "" && !strings.HasSuffix(o.BaseImagePrefix, "/") {
		o.BaseImagePrefix += "/"
	}
	for _, c := range []string{o.Build, o.Start} {
		if err := cleanCommand(c); err != nil {
			return nil, err
		}
	}
	root := repoRootOf(dir, rootDir)
	g := &gen{prefix: o.BaseImagePrefix, rel: rootDir, dir: dir, root: root, o: o}
	// A Procfile or brpanel.json of the repository wins over the derived start, as for native apps.
	if g.o.Start == "" {
		g.o.Start = procfileWeb(dir)
	}
	if ov := readOverride(dir); ov != nil {
		if g.o.Start == "" && ov.Start != nil {
			g.o.Start = *ov.Start
		}
		if g.o.Build == "" && ov.Build != nil {
			g.o.Build = *ov.Build
		}
		if g.o.Port == 0 {
			g.o.Port = ov.Port
		}
	}
	for _, c := range []string{g.o.Build, g.o.Start} {
		if err := cleanCommand(c); err != nil {
			return nil, fmt.Errorf("brpanel.json/Procfile: %w", err)
		}
	}
	var (
		plan *DockerPlan
		err  error
	)
	switch {
	case exists(dir, "package.json"):
		plan, err = g.node()
	case exists(dir, "go.mod"):
		plan, err = g.golang()
	case exists(dir, "Cargo.toml"):
		plan, err = g.rust()
	case exists(dir, "requirements.txt"), exists(dir, "pyproject.toml"), exists(dir, "Pipfile"):
		plan, err = g.python()
	case exists(dir, "Gemfile"):
		plan, err = g.ruby()
	case exists(dir, "composer.json"):
		plan, err = g.php()
	case exists(dir, "index.html"), exists(dir, "public/index.html"):
		plan, err = g.static()
	default:
		return nil, ErrNoProject
	}
	if err != nil {
		return nil, err
	}
	if g.o.Port > 0 {
		plan.Port = g.o.Port
	}
	return plan, nil
}

// DefaultDockerignore is written next to the generated Dockerfile when the repository has no
// .dockerignore of its own: it keeps secrets, history and local build output out of the image.
const DefaultDockerignore = `.git
.gitignore
.env
.env.*
*.log
.DS_Store
node_modules
**/node_modules
.next
.venv
__pycache__
*.pyc
target
vendor/bundle
`

// ---- helpers ----

// gen holds what every kind needs while it writes the Dockerfile.
type gen struct {
	prefix    string
	rel       string // folder of the app inside the repository
	dir, root string
	o         DockerfileOptions
	b         bytes.Buffer
	notes     []string
}

func (g *gen) w(format string, args ...any) { fmt.Fprintf(&g.b, format+"\n", args...) }

// img is a base image name with the configured prefix.
func (g *gen) img(name string) string { return g.prefix + name }

// work is the working directory of the app below base ("/app" or "/app/apps/web").
func (g *gen) work(base string) string {
	if g.rel == "" {
		return base
	}
	return base + "/" + g.rel
}

// src is a path of the project folder relative to the build context (the repository root).
func (g *gen) src(file string) string {
	if g.rel == "" {
		return file
	}
	return g.rel + "/" + file
}

func (g *gen) header() {
	g.w("# Gerado pelo BR Panel (origem automática). Não edite: o arquivo é refeito a cada deploy.")
	g.w("# Para controlar o build, adicione um Dockerfile ao repositório e use a origem \"Dockerfile\".")
}

func (g *gen) plan(kind string, port int) *DockerPlan {
	return &DockerPlan{Kind: kind, Port: port, Dockerfile: g.b.String(), Ignore: DefaultDockerignore, Notes: g.notes}
}

func (g *gen) note(s string) { g.notes = append(g.notes, s) }

// repoRootOf climbs from the app's folder to the repository root.
func repoRootOf(dir, rootDir string) string {
	if rootDir == "" {
		return dir
	}
	root := dir
	for range strings.Split(rootDir, "/") {
		root = filepath.Dir(root)
	}
	return root
}

// cleanCommand refuses a command that could add instructions to the Dockerfile.
func cleanCommand(c string) error {
	if len(c) > 2000 {
		return errors.New("comando longo demais")
	}
	if strings.ContainsAny(c, "\x00\r\n") {
		return errors.New("o comando não pode ter quebras de linha")
	}
	return nil
}

// shellQuote quotes s as one POSIX shell word.
func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

var assignRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=\S*\s`)

// cmdLine is the CMD instruction for a start command: a shell, so $PORT and $HOST expand, and
// exec, so the app (not the shell) is PID 1 and receives SIGTERM.
func cmdLine(start string) string {
	start = strings.TrimSpace(start)
	if assignRe.MatchString(start) {
		start = "env " + start
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode([]string{"sh", "-c", "exec " + start})
	return "CMD " + strings.TrimSpace(buf.String())
}

var versionRe = regexp.MustCompile(`(\d+)(?:\.(\d+))?`)

// firstVersion extracts "major" or "major.minor" from text such as ">=18", "^20.x" or "3.12.1".
func firstVersion(s string) (major, minor int, ok bool) {
	m := versionRe.FindStringSubmatch(s)
	if m == nil {
		return 0, 0, false
	}
	major, _ = strconv.Atoi(m[1])
	if m[2] != "" {
		minor, _ = strconv.Atoi(m[2])
	}
	return major, minor, true
}

// ---- Node.js ----

var serverDeps = []string{"next", "nuxt", "express", "fastify", "koa", "hono", "@hono/node-server", "@nestjs/core", "@sveltejs/kit", "@remix-run/node", "@remix-run/serve", "hapi", "@hapi/hapi", "restify", "astro"}

// DefaultNodeMajor is the Node.js line of a generated Dockerfile when the project pins none. It
// matches nodeenv.DefaultVersion (a test in deploy checks it), so a project behaves the same
// natively and in a container: Node 24 runs TypeScript with no build step, 22 needs a flag.
const DefaultNodeMajor = 24

func (g *gen) nodeMajor(engines string) int {
	for _, d := range []string{g.dir, g.root} {
		for _, f := range []string{".nvmrc", ".node-version"} {
			if v := strings.TrimSpace(readSmall(d, f)); v != "" {
				if maj, _, ok := firstVersion(strings.TrimPrefix(v, "v")); ok && maj >= 16 && maj <= 30 {
					return maj
				}
			}
		}
	}
	if maj, _, ok := firstVersion(engines); ok && maj >= 16 && maj <= 30 {
		if strings.Contains(engines, ">") { // ">=18" is satisfied by the current LTS
			return max(maj, DefaultNodeMajor)
		}
		return maj
	}
	return DefaultNodeMajor
}

func (g *gen) node() (*DockerPlan, error) {
	var pkg struct {
		Name            string            `json:"name"`
		Scripts         map[string]string `json:"scripts"`
		Dependencies    map[string]string `json:"dependencies"`
		DevDependencies map[string]string `json:"devDependencies"`
		Engines         map[string]string `json:"engines"`
	}
	_ = json.Unmarshal([]byte(readSmall(g.dir, "package.json")), &pkg)
	has := func(dep string) bool {
		_, a := pkg.Dependencies[dep]
		_, b := pkg.DevDependencies[dep]
		return a || b
	}
	det := detectNode(g.dir, g.root) // package manager, start command, workspace build
	lockDir := findLockDir(g.dir, g.root)
	workspace := lockDir != g.dir
	pm := strings.TrimSuffix(strings.TrimPrefix(det.Kind, "Node.js ("), ")")
	berry := yarnBerry(lockDir)
	_, hasBuild := pkg.Scripts["build"]

	isSPA := hasBuild && (has("react-scripts") || (has("vite") && pkg.Scripts["start"] == ""))
	for _, d := range serverDeps {
		if has(d) {
			isSPA = false
		}
	}

	install, runBuild := "npm install", "npm run build"
	var cacheDir string
	switch pm {
	case "pnpm":
		install, runBuild, cacheDir = "pnpm install --frozen-lockfile", "pnpm run build", "/home/node/.pnpm-store"
	case "yarn":
		install, runBuild, cacheDir = "yarn install --frozen-lockfile", "yarn build", "/home/node/.cache/yarn"
		if berry {
			install, cacheDir = "yarn install --immutable", ""
		}
	case "bun":
		install, runBuild, cacheDir = "bun install", "bun run build", "/home/node/.bun/install/cache"
	default:
		cacheDir = "/home/node/.npm"
		if exists(lockDir, "package-lock.json") || exists(lockDir, "npm-shrinkwrap.json") {
			install = "npm ci"
		}
	}
	mount := ""
	if cacheDir != "" {
		mount = "--mount=type=cache,target=" + cacheDir + ",uid=1000,gid=1000 "
	}
	major := g.nodeMajor(pkg.Engines["node"])

	g.header()
	g.w("FROM %s AS build", g.img(fmt.Sprintf("node:%d-slim", major)))
	switch {
	case pm == "pnpm", pm == "yarn" && berry:
		g.w("RUN corepack enable")
	case pm == "bun":
		g.w("RUN npm install -g bun")
	}
	g.w("ENV npm_config_store_dir=/home/node/.pnpm-store NEXT_TELEMETRY_DISABLED=1")
	g.w("RUN install -d -o node -g node %s", g.work("/app"))
	g.w("WORKDIR %s", g.work("/app"))
	g.w("USER node")
	switch {
	case g.o.Build != "":
		g.w("COPY --chown=node:node . /app/")
		g.w("RUN %s%s", mount, g.o.Build)
	case workspace:
		g.w("COPY --chown=node:node . /app/")
		g.w("RUN %s%s", mount, det.Build)
		g.notes = append(g.notes, det.Notes...) // here, so a workspace SPA keeps them too
	default:
		files := []string{g.src("package.json")}
		for _, l := range lockFiles {
			if exists(g.dir, l) {
				files = append(files, g.src(l))
			}
		}
		g.w("COPY --chown=node:node %s ./", strings.Join(files, " "))
		g.w("RUN %s%s", mount, install)
		g.w("COPY --chown=node:node . /app/")
		if hasBuild {
			g.w("RUN %s%s", mount, runBuild)
		}
	}

	if isSPA && g.o.Start == "" {
		out := "dist"
		if has("react-scripts") {
			out = "build"
		}
		g.note("site estático gerado por " + map[bool]string{true: "react-scripts", false: "Vite"}[has("react-scripts")] + ": a pasta " + out + " é servida pelo Nginx (rotas do SPA caem em index.html)")
		g.nginxStage(8080, g.work("/app")+"/"+out, true, "build")
		return g.plan("Site estático ("+pm+")", 8080), nil
	}
	if det.Start == "" && g.o.Start == "" {
		return nil, errors.New("não achei como iniciar o projeto Node (sem script start, next, nuxt nem arquivo principal): informe o comando de início ou adicione um Dockerfile")
	}
	start := det.Start
	if g.o.Start != "" {
		start = g.o.Start
	}
	if !workspace || g.o.Build != "" { // the workspace case above already added them
		g.notes = append(g.notes, det.Notes...)
	}
	g.w("ENV NODE_ENV=production")
	port := cmpOr(det.Port, 3000)
	g.w("EXPOSE %d", cmpOr(g.o.Port, port))
	g.w("%s", cmdLine(start))
	p := g.plan(det.Kind, port)
	return p, nil
}

func cmpOr(v, def int) int {
	if v != 0 {
		return v
	}
	return def
}

// ---- static sites ----

// nginxStage writes the final stage: an unprivileged nginx serving dir (from the stage `from`, or
// from the build context when from is ""). The official image is used with a config of its own so
// that it runs as the nginx user on a high port, with its temporary files under /tmp.
func (g *gen) nginxStage(port int, dir string, spa bool, from string) {
	if g.o.Port > 0 {
		port = g.o.Port
	}
	fallback := "=404"
	if spa {
		fallback = "/index.html"
	}
	conf := []string{
		"worker_processes auto;",
		"pid /tmp/nginx.pid;",
		"error_log /dev/stderr warn;",
		"events { worker_connections 1024; }",
		"http {",
		"  include /etc/nginx/mime.types;",
		"  default_type application/octet-stream;",
		"  access_log /dev/stdout;",
		"  client_body_temp_path /tmp/client_temp;",
		"  proxy_temp_path /tmp/proxy_temp;",
		"  fastcgi_temp_path /tmp/fastcgi_temp;",
		"  uwsgi_temp_path /tmp/uwsgi_temp;",
		"  scgi_temp_path /tmp/scgi_temp;",
		"  sendfile on;",
		"  gzip on;",
		"  gzip_types text/css application/javascript application/json image/svg+xml text/plain;",
		"  server {",
		fmt.Sprintf("    listen %d;", port),
		"    root /usr/share/nginx/html;",
		"    index index.html;",
		"    location / { try_files $uri $uri/ " + fallback + "; }",
		"  }",
		"}",
	}
	quoted := make([]string, len(conf))
	for i, l := range conf {
		quoted[i] = shellQuote(l)
	}
	if from != "" {
		g.w("")
	}
	g.w("FROM %s", g.img("nginx:1.27-alpine"))
	g.w("RUN printf '%%s\\n' %s > /etc/nginx/nginx.conf", strings.Join(quoted, " "))
	if from != "" {
		g.w("COPY --from=%s %s/ /usr/share/nginx/html/", from, dir)
	} else {
		g.w("COPY %s/ /usr/share/nginx/html/", dir)
	}
	g.w("USER nginx")
	g.w("EXPOSE %d", port)
	g.w("ENTRYPOINT []")
	g.w(`CMD ["nginx", "-g", "daemon off;"]`)
}

func (g *gen) static() (*DockerPlan, error) {
	dir := g.rel
	if !exists(g.dir, "index.html") && exists(g.dir, "public/index.html") {
		dir = path.Join(g.rel, "public")
	}
	if dir == "" {
		dir = "."
	}
	g.header()
	g.nginxStage(8080, dir, false, "")
	return g.plan("Site estático", 8080), nil
}

// ---- Go ----

var goVersionRe = regexp.MustCompile(`(?m)^go\s+(\d+)\.(\d+)`)

func (g *gen) golang() (*DockerPlan, error) {
	mod := readSmall(g.dir, "go.mod")
	ver := "1.24"
	if m := goVersionRe.FindStringSubmatch(mod); m != nil {
		ver = m[1] + "." + m[2]
	}
	target := goTarget(g.dir)
	local := strings.Contains(mod, "=> ./") || strings.Contains(mod, "=> ../") || exists(g.root, "go.work")
	g.header()
	g.w("FROM %s AS build", g.img("golang:"+ver+"-alpine"))
	g.w("WORKDIR %s", g.work("/src"))
	if local {
		g.w("COPY . /src/")
	} else {
		g.w("COPY %s %s* ./", g.src("go.mod"), g.src("go.sum"))
		g.w("RUN --mount=type=cache,target=/go/pkg/mod go mod download")
		g.w("COPY . /src/")
	}
	g.w("RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build CGO_ENABLED=0 go build -trimpath -o /out/app %s", shellQuote(target))
	g.w("")
	g.w("FROM %s", g.img("alpine:3.20"))
	g.w("RUN adduser -D -u 10001 app")
	g.w("WORKDIR /app")
	g.w("COPY --from=build /out/app /app/app")
	g.w("USER app")
	port := cmpOr(g.o.Port, 8080)
	g.w("EXPOSE %d", port)
	start := "./app"
	if g.o.Start != "" {
		start = g.o.Start
	}
	g.w("%s", cmdLine(start))
	g.note("o programa deve ler a porta da variável PORT")
	if g.o.Build != "" {
		g.note("o comando de build informado é ignorado em projetos Go: o binário é compilado com go build")
	}
	return g.plan("Go", 8080), nil
}

// ---- Rust ----

func (g *gen) rust() (*DockerPlan, error) {
	toml := readSmall(g.dir, "Cargo.toml")
	m := cargoNameRe.FindStringSubmatch(toml)
	if m == nil {
		return nil, errors.New("não achei o nome do pacote no Cargo.toml (workspace sem [package]?): adicione um Dockerfile ao repositório")
	}
	name := m[1]
	workspace := strings.Contains(toml, "[workspace]") || cargoWorkspaceDir(g.dir, g.root) != ""
	lock := exists(g.dir, "Cargo.lock") || exists(g.root, "Cargo.lock")
	build := "cargo build --release"
	if lock {
		build += " --locked"
	}
	if workspace {
		build += " -p " + shellQuote(name)
	}
	g.header()
	g.w("FROM %s AS build", g.img("rust:1-slim-bookworm"))
	g.w("WORKDIR %s", g.work("/src"))
	g.w("COPY . /src/")
	g.w("ENV CARGO_TARGET_DIR=/target")
	g.w("RUN --mount=type=cache,target=/usr/local/cargo/registry --mount=type=cache,target=/target %s && install -D /target/release/%s /out/app", build, name)
	g.w("")
	g.w("FROM %s", g.img("debian:bookworm-slim"))
	g.w("RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates && rm -rf /var/lib/apt/lists/* && useradd --uid 10001 --create-home --shell /usr/sbin/nologin app")
	g.w("WORKDIR /app")
	g.w("COPY --from=build /out/app /app/app")
	g.w("USER app")
	g.w("EXPOSE %d", cmpOr(g.o.Port, 8080))
	start := "./app"
	if g.o.Start != "" {
		start = g.o.Start
	}
	g.w("%s", cmdLine(start))
	g.note("o programa deve ler a porta da variável PORT")
	if workspace {
		g.note("workspace Cargo: o binário \"" + name + "\" é compilado com -p e fica na pasta target da raiz do workspace")
	}
	return g.plan("Rust", 8080), nil
}

// ---- Python ----

func (g *gen) python() (*DockerPlan, error) {
	det := detectPython(g.dir)
	start := strings.ReplaceAll(det.Start, ".venv/bin/", "")
	if g.o.Start != "" {
		start = g.o.Start
	}
	if start == "" {
		return nil, errors.New("não achei como iniciar o projeto Python (main.py, app.py, Django, FastAPI ou Flask): informe o comando de início ou adicione um Dockerfile")
	}
	reqs := strings.ToLower(readSmall(g.dir, "requirements.txt") + readSmall(g.dir, "pyproject.toml") + readSmall(g.dir, "Pipfile"))
	ver := "3.12"
	for _, f := range []string{".python-version", "runtime.txt"} {
		if v := strings.TrimPrefix(strings.TrimSpace(readSmall(g.dir, f)), "python-"); v != "" {
			if maj, min, ok := firstVersion(v); ok && maj == 3 && min >= 8 && min <= 14 && strings.Contains(v, ".") {
				ver = fmt.Sprintf("3.%d", min)
				break
			}
		}
	}
	extra := ""
	for _, pkg := range []string{"gunicorn", "uvicorn"} {
		if strings.HasPrefix(start, pkg+" ") && !strings.Contains(reqs, pkg) {
			extra = " && pip install " + pkg
		}
	}
	g.header()
	g.w("FROM %s", g.img("python:"+ver+"-slim"))
	g.w("ENV PYTHONDONTWRITEBYTECODE=1 PYTHONUNBUFFERED=1 PIP_DISABLE_PIP_VERSION_CHECK=1 PATH=/opt/venv/bin:$PATH")
	g.w("RUN python -m venv /opt/venv && useradd --uid 10001 --create-home --shell /usr/sbin/nologin app && install -d -o app -g app %s", g.work("/app"))
	g.w("WORKDIR %s", g.work("/app"))
	pip := "RUN --mount=type=cache,target=/root/.cache/pip "
	switch {
	case exists(g.dir, "requirements.txt"):
		g.w("COPY %s ./", g.src("requirements.txt"))
		g.w("%spip install -r requirements.txt%s", pip, extra)
		g.w("COPY --chown=app:app . /app/")
	case exists(g.dir, "pyproject.toml"):
		g.w("COPY --chown=app:app . /app/")
		g.w("%spip install .%s", pip, extra)
	default: // Pipfile
		g.w("COPY --chown=app:app . /app/")
		g.w("%spip install pipenv && pipenv requirements > /tmp/requirements.txt && pip install -r /tmp/requirements.txt%s", pip, extra)
	}
	g.w("USER app")
	port := cmpOr(det.Port, 8000)
	g.w("EXPOSE %d", cmpOr(g.o.Port, port))
	g.w("%s", cmdLine(start))
	g.notes = append(g.notes, det.Notes...)
	if g.o.Build != "" {
		g.note("o comando de build informado é ignorado em projetos Python: as dependências são instaladas com pip")
	}
	return g.plan(det.Kind, port), nil
}

// ---- Ruby ----

var gemfileRubyRe = regexp.MustCompile(`(?m)^\s*ruby\s+["'](\d+\.\d+)`)

func (g *gen) ruby() (*DockerPlan, error) {
	det := detectRuby(g.dir)
	start := det.Start
	if g.o.Start != "" {
		start = g.o.Start
	}
	if start == "" {
		return nil, errors.New("não achei como iniciar o projeto Ruby (Rails ou config.ru): informe o comando de início ou adicione um Dockerfile")
	}
	ver := "3.3"
	if v := strings.TrimSpace(readSmall(g.dir, ".ruby-version")); v != "" {
		if maj, min, ok := firstVersion(strings.TrimPrefix(v, "ruby-")); ok && maj == 3 && min <= 5 {
			ver = fmt.Sprintf("%d.%d", maj, min)
		}
	} else if m := gemfileRubyRe.FindStringSubmatch(readSmall(g.dir, "Gemfile")); m != nil {
		if maj, min, ok := firstVersion(m[1]); ok && maj == 3 && min <= 5 {
			ver = fmt.Sprintf("%d.%d", maj, min)
		}
	}
	g.header()
	g.w("FROM %s", g.img("ruby:"+ver+"-slim"))
	g.w("RUN apt-get update && apt-get install -y --no-install-recommends build-essential git libyaml-dev libpq-dev pkg-config && rm -rf /var/lib/apt/lists/*")
	g.w("RUN useradd --uid 10001 --create-home --shell /usr/sbin/nologin app && install -d -o app -g app %s", g.work("/app"))
	env := "BUNDLE_PATH=/app/vendor/bundle BUNDLE_WITHOUT=development:test"
	if exists(g.dir, "Gemfile.lock") {
		env += " BUNDLE_DEPLOYMENT=1"
	}
	g.w("ENV %s", env)
	g.w("WORKDIR %s", g.work("/app"))
	g.w("USER app")
	g.w("COPY --chown=app:app %s %s* ./", g.src("Gemfile"), g.src("Gemfile.lock"))
	g.w("RUN bundle install")
	g.w("COPY --chown=app:app . /app/")
	if det.Kind == "Ruby on Rails" && (isDir(g.dir, "app/assets") || isDir(g.dir, "app/javascript")) {
		g.w("RUN SECRET_KEY_BASE_DUMMY=1 RAILS_ENV=production bundle exec rails assets:precompile")
	}
	port := cmpOr(det.Port, 3000)
	g.w("EXPOSE %d", cmpOr(g.o.Port, port))
	g.w("%s", cmdLine(start))
	g.notes = append(g.notes, det.Notes...)
	if g.o.Build != "" {
		g.note("o comando de build informado é ignorado em projetos Ruby: as gems são instaladas com bundle install")
	}
	return g.plan(det.Kind, port), nil
}

// ---- PHP ----

func (g *gen) php() (*DockerPlan, error) {
	det := detectPHP(g.dir)
	start := det.Start
	if g.o.Start != "" {
		start = g.o.Start
	}
	ver := "8.3"
	var comp struct {
		Require map[string]string `json:"require"`
	}
	_ = json.Unmarshal([]byte(readSmall(g.dir, "composer.json")), &comp)
	if maj, min, ok := firstVersion(comp.Require["php"]); ok && maj == 8 && min <= 4 && !strings.Contains(comp.Require["php"], ">") {
		ver = fmt.Sprintf("8.%d", min)
	} else if ok && maj == 7 {
		ver = "7.4"
	}
	g.header()
	g.w("FROM %s", g.img("php:"+ver+"-cli"))
	g.w("RUN apt-get update && apt-get install -y --no-install-recommends git unzip && rm -rf /var/lib/apt/lists/*")
	g.w("COPY --from=%s /usr/bin/composer /usr/bin/composer", g.img("composer:2"))
	g.w("ENV COMPOSER_HOME=/tmp/composer COMPOSER_CACHE_DIR=/tmp/composer-cache")
	g.w("RUN install -d -o www-data -g www-data %s", g.work("/app"))
	g.w("WORKDIR %s", g.work("/app"))
	g.w("USER www-data")
	g.w("COPY --chown=www-data:www-data %s %s* ./", g.src("composer.json"), g.src("composer.lock"))
	g.w("RUN --mount=type=cache,target=/tmp/composer-cache,uid=33,gid=33 composer install --no-dev --no-scripts --no-autoloader --prefer-dist --no-interaction")
	g.w("COPY --chown=www-data:www-data . /app/")
	g.w("RUN composer dump-autoload --optimize --no-dev")
	port := cmpOr(det.Port, 8000)
	g.w("EXPOSE %d", cmpOr(g.o.Port, port))
	g.w("%s", cmdLine(start))
	g.notes = append(g.notes, det.Notes...)
	g.note("imagem php:" + ver + "-cli sem extensões extras (pdo_mysql, gd...): se faltar alguma, use um Dockerfile próprio")
	return g.plan("PHP", port), nil
}

// HasDockerignore reports whether dir has a .dockerignore of its own.
func HasDockerignore(dir string) bool {
	_, err := os.Lstat(filepath.Join(dir, ".dockerignore"))
	return err == nil
}
