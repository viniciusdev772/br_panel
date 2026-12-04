package agent

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/viniciusdev772/br_panel/internal/detect"
	"github.com/viniciusdev772/br_panel/internal/docker"
	"github.com/viniciusdev772/br_panel/internal/node"
	"github.com/viniciusdev772/br_panel/internal/validate"
)

// Building images and running compose on this server (docs/adr/0010, 0008). Everything runs here
// because the checkout lives here: nothing is uploaded. The panel never sends a command line:
// each request is a typed spec and the argv is built by docker.Client, from fields judged below.
// What a request may do is narrow on purpose: build or compose inside the panel's own app folders,
// image tags in the brpanel/ namespace, no host-level flags, the CLI's environment a whitelist, and
// registry credentials only in a throw-away DOCKER_CONFIG that exists for the length of the command.

const maxBuildSecrets = 32

var (
	composeProjectRe = regexp.MustCompile(`^brp-[a-z0-9][a-z0-9-]{0,62}$`)
	buildPlatformRe  = regexp.MustCompile(`^linux/[a-z0-9]{2,8}(/v[0-9])?$`)
	appNameRe        = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)
	registryRe       = regexp.MustCompile(`^(https://)?[A-Za-z0-9][A-Za-z0-9.-]{0,252}(:[0-9]{1,5})?(/v1/)?$`)
)

// dataRoot is the panel's data folder on this server (the first root that is not the unit folder).
func (p Policy) dataRoot() string {
	for _, r := range p.Roots {
		if r != "" && !unitRoot(r) {
			return filepath.Clean(r)
		}
	}
	return ""
}

// under reports whether child is parent or lies inside it (both clean absolute paths).
func under(parent, child string) bool {
	return child == parent || strings.HasPrefix(child, parent+string(filepath.Separator))
}

// appsPathOK accepts a path inside <data>/apps/<app>/ (or <data>/env/ with env set): where the
// panel puts checkouts, contexts, compose models and the env file compose reads.
func (p Policy) appsPathOK(path string, env bool) bool {
	root := p.dataRoot()
	if root == "" || !p.pathOK(path) {
		return false
	}
	if rel, ok := strings.CutPrefix(path, filepath.Join(root, "apps")+string(filepath.Separator)); ok {
		name, _, _ := strings.Cut(rel, string(filepath.Separator))
		return appNameRe.MatchString(name)
	}
	return env && strings.HasPrefix(path, filepath.Join(root, "env")+string(filepath.Separator))
}

// dockerClient is the agent's own client of the local daemon, with the CLI of this server.
func (p Policy) dockerClient() *docker.Client {
	opts := []docker.Option{docker.WithDataDir(p.dataRoot())}
	if p.DockerBin != "" {
		opts = append(opts, docker.WithBinary(p.DockerBin))
	}
	return docker.New(p.DockerSocket, opts...)
}

func authOf(a *node.RegistryAuth) (*docker.Auth, error) {
	if a == nil {
		return nil, nil
	}
	if !registryRe.MatchString(a.Server) {
		return nil, errors.New("registro inválido")
	}
	return &docker.Auth{Server: a.Server, Username: a.Username, Password: a.Password, IdentityToken: a.IdentityToken}, nil
}

// buildSpec judges a build request and turns it into the client's spec. docker.Client.Build
// validates the rest (names, build arguments, reserved secret names, the Dockerfile inside the
// context after symbolic links).
func (p Policy) buildSpec(in node.DockerBuildReq) (docker.BuildSpec, error) {
	var zero docker.BuildSpec
	if !p.appsPathOK(in.Dir, false) {
		return zero, fmt.Errorf("contexto fora das pastas das apps: %q", in.Dir)
	}
	if !releaseRe.MatchString(in.Tag) {
		return zero, fmt.Errorf("a etiqueta %q não é de uma versão do BR Panel", in.Tag)
	}
	if in.Platform != "" && !buildPlatformRe.MatchString(in.Platform) {
		return zero, fmt.Errorf("plataforma inválida: %q", in.Platform)
	}
	if len(in.Args) > 128 || len(in.SecretEnv) > maxBuildSecrets || len(in.Labels) > 16 {
		return zero, errors.New("pedido de build grande demais")
	}
	for k := range in.Labels {
		if !strings.HasPrefix(k, "brpanel.") {
			return zero, fmt.Errorf("rótulo %q não é permitido", k)
		}
	}
	au, err := authOf(in.Auth)
	if err != nil {
		return zero, err
	}
	return docker.BuildSpec{Dir: in.Dir, Dockerfile: in.Dockerfile, Tag: in.Tag, Target: in.Target, Platform: in.Platform,
		Args: in.Args, SecretEnv: in.SecretEnv, Labels: in.Labels, Pull: in.Pull, NoCache: in.NoCache, Auth: au}, nil
}

// composeSpec judges a compose request. The subcommand and its flags are judged by
// docker.ComposeSpec itself (a closed list: no -f, --env-file, --context, -H, --profile…).
func (p Policy) composeSpec(in node.DockerComposeReq) (docker.ComposeSpec, error) {
	var zero docker.ComposeSpec
	if !composeProjectRe.MatchString(in.Project) {
		return zero, fmt.Errorf("projeto do Compose inválido: %q", in.Project)
	}
	if !p.appsPathOK(in.Dir, false) {
		return zero, fmt.Errorf("pasta do projeto do Compose fora das pastas das apps: %q", in.Dir)
	}
	if in.EnvFile != "" && !p.appsPathOK(in.EnvFile, true) {
		return zero, fmt.Errorf("arquivo de ambiente fora das pastas do BR Panel: %q", in.EnvFile)
	}
	if len(in.Files) == 0 || len(in.Files) > 8 {
		return zero, errors.New("arquivos compose inválidos")
	}
	for _, f := range in.Files {
		if !p.appsPathOK(f, false) {
			return zero, fmt.Errorf("arquivo compose fora das pastas das apps: %q", f)
		}
	}
	au, err := authOf(in.Auth)
	if err != nil {
		return zero, err
	}
	return docker.ComposeSpec{Project: in.Project, Dir: in.Dir, EnvFile: in.EnvFile, Files: in.Files, Args: in.Args, Auth: au}, nil
}

// streamRoute registers a route that runs a command and streams its output like PathExec: the
// error of the command comes in the trailer after the output.
func streamRoute(mux *http.ServeMux, path string, prep func(r *http.Request) (func(ctx context.Context, out io.Writer) error, error)) {
	mux.HandleFunc("POST "+path, func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, maxBody)
		run, err := prep(r)
		if err != nil {
			http.Error(w, err.Error(), http.StatusForbidden)
			return
		}
		w.Header().Set("Trailer", node.ExecErrTrailer)
		w.Header().Set("Content-Type", "application/octet-stream")
		w.WriteHeader(http.StatusOK)
		fw := &flushWriter{w: w, rc: http.NewResponseController(w)}
		res := node.ExecOK
		if err := run(r.Context(), fw); err != nil {
			res = cmp.Or(strings.Join(strings.Fields(err.Error()), " "), "falhou")
		}
		w.Header().Set(node.ExecErrTrailer, res)
	})
}

func decodeBody(r *http.Request, v any) error {
	if err := json.NewDecoder(r.Body).Decode(v); err != nil && !errors.Is(err, io.EOF) {
		return errors.New("pedido inválido")
	}
	return nil
}

func jsonRoute(mux *http.ServeMux, path string, h func(r *http.Request) (any, error)) {
	mux.HandleFunc("POST "+path, func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, maxBody)
		out, err := h(r)
		if err != nil {
			http.Error(w, err.Error(), http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(out)
	})
}

// registerDockerCLI adds the build, compose and install routes.
func registerDockerCLI(mux *http.ServeMux, p Policy) {
	jsonRoute(mux, node.PathDockerPrepare, func(r *http.Request) (any, error) {
		var in node.DockerPrepareReq
		if err := decodeBody(r, &in); err != nil {
			return nil, err
		}
		rep, err := p.prepare(in)
		if err != nil {
			return node.DockerPrepareReply{Err: err.Error()}, nil
		}
		return rep, nil
	})
	streamRoute(mux, node.PathDockerBuild, func(r *http.Request) (func(context.Context, io.Writer) error, error) {
		var in node.DockerBuildReq
		if err := decodeBody(r, &in); err != nil {
			return nil, err
		}
		spec, err := p.buildSpec(in)
		if err != nil {
			return nil, err
		}
		return func(ctx context.Context, out io.Writer) error { return p.dockerClient().Build(ctx, out, spec) }, nil
	})
	streamRoute(mux, node.PathDockerCompose, func(r *http.Request) (func(context.Context, io.Writer) error, error) {
		var in node.DockerComposeReq
		if err := decodeBody(r, &in); err != nil {
			return nil, err
		}
		spec, err := p.composeSpec(in)
		if err != nil {
			return nil, err
		}
		if err := spec.Validate(); err != nil {
			return nil, err
		}
		return func(ctx context.Context, out io.Writer) error { return p.dockerClient().ComposeRun(ctx, out, spec) }, nil
	})
	jsonRoute(mux, node.PathDockerComposeOut, func(r *http.Request) (any, error) {
		var in node.DockerComposeReq
		if err := decodeBody(r, &in); err != nil {
			return nil, err
		}
		if in.Op != "config" && in.Op != "ps" {
			return nil, fmt.Errorf("operação compose não permitida: %q", in.Op)
		}
		in.Args = nil // the client sets the arguments of these two reads
		spec, err := p.composeSpec(in)
		if err != nil {
			return nil, err
		}
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
		defer cancel()
		var logb bytes.Buffer
		dk := p.dockerClient()
		var v any
		if in.Op == "config" {
			v, err = dk.ComposeConfig(ctx, &logb, spec)
		} else {
			v, err = dk.ComposePS(ctx, &logb, spec)
		}
		rep := node.DockerComposeReply{Log: logb.String()}
		if err != nil {
			rep.Err = err.Error()
			return rep, nil
		}
		b, _ := json.Marshal(v)
		rep.Out = string(b)
		return rep, nil
	})
	jsonRoute(mux, node.PathDockerVersion, func(r *http.Request) (any, error) {
		var in node.DockerVersionReq
		if err := decodeBody(r, &in); err != nil {
			return nil, err
		}
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		defer cancel()
		var v string
		var err error
		switch in.What {
		case "compose":
			v, err = p.dockerClient().ComposeVersion(ctx)
		case "buildx":
			v, err = p.dockerClient().BuildxVersion(ctx)
		default:
			return nil, fmt.Errorf("versão desconhecida: %q", in.What)
		}
		rep := node.Reply{Out: v}
		if err != nil {
			rep.Err = err.Error()
		}
		return rep, nil
	})
	streamRoute(mux, node.PathDockerInstall, func(*http.Request) (func(context.Context, io.Writer) error, error) {
		return func(ctx context.Context, out io.Writer) error {
			ctx, cancel := context.WithTimeout(ctx, 30*time.Minute)
			defer cancel()
			if p.DockerInstall != nil {
				return p.DockerInstall(ctx, out)
			}
			in := &docker.Installer{Log: out, Client: func() *docker.Client { return docker.New(p.DockerSocket) }}
			return in.Install(ctx)
		}, nil
	})
}

// ---- preparing a build context ----

const generatedDockerfile = "Dockerfile.brpanel"

// noSymlinks proves that no step of target below base is a symbolic link: the repository is
// hostile and this agent reads it as root.
func noSymlinks(base, target string) error {
	rel, err := filepath.Rel(base, target)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return fmt.Errorf("caminho fora do código baixado: %q", target)
	}
	cur := base
	for _, seg := range strings.Split(filepath.ToSlash(rel), "/") {
		if seg == "." {
			continue
		}
		cur = filepath.Join(cur, seg)
		fi, err := os.Lstat(cur)
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%q é um atalho no repositório; o caminho não pode passar por ele", seg)
		}
	}
	return nil
}

func orDefault(v, def string) string {
	if strings.TrimSpace(v) == "" {
		return def
	}
	return v
}

// writeFresh writes a file that did not exist: a link planted by the repository is removed, never
// followed.
func writeFresh(path, body string) error {
	_ = os.Remove(path)
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return fmt.Errorf("gravar %s: %w", filepath.Base(path), err)
	}
	_, werr := io.WriteString(f, body)
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	return werr
}

// prepare is buildInputs/autoInputs of the panel, run where the checkout is.
func (p Policy) prepare(in node.DockerPrepareReq) (node.DockerPrepareReply, error) {
	var rep node.DockerPrepareReply
	for _, d := range []string{in.AppDir, in.Src, in.Proj} {
		if !p.appsPathOK(d, false) {
			return rep, fmt.Errorf("pasta fora das pastas das apps: %q", d)
		}
	}
	if !under(in.AppDir, in.Src) || !under(in.Src, in.Proj) {
		return rep, errors.New("as pastas do pedido não se contêm")
	}
	if root, err := validate.RootDir(in.Root); err != nil || root != in.Root {
		return rep, fmt.Errorf("diretório raiz inválido: %q", in.Root)
	}
	switch {
	case in.Inline != "":
		dir := filepath.Join(in.AppDir, "inline")
		if err := os.RemoveAll(dir); err != nil {
			return rep, err
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return rep, err
		}
		rep.Dir, rep.Dockerfile = dir, filepath.Join(dir, generatedDockerfile)
		if err := writeFresh(rep.Dockerfile, in.Inline); err != nil {
			return rep, err
		}
	case in.Source == "auto":
		if err := p.prepareAuto(in, &rep); err != nil {
			return rep, err
		}
	case in.Source == "dockerfile":
		if err := p.prepareDockerfile(in, &rep); err != nil {
			return rep, err
		}
	default:
		return rep, fmt.Errorf("origem desconhecida: %q", in.Source)
	}
	rep.Froms = docker.FromImages(rep.Dockerfile)
	return rep, nil
}

func (p Policy) prepareDockerfile(in node.DockerPrepareReq, rep *node.DockerPrepareReply) error {
	file, rel := orDefault(in.Dockerfile, "Dockerfile"), orDefault(in.Context, ".")
	if err := validate.RelPath("Dockerfile", file); err != nil {
		return err
	}
	if err := validate.RelPath("Contexto do build", rel); err != nil {
		return err
	}
	ctxDir := filepath.Join(in.Proj, filepath.FromSlash(rel))
	dockerfile := filepath.Join(in.Proj, filepath.FromSlash(file))
	for _, f := range []string{ctxDir, dockerfile, filepath.Join(ctxDir, ".dockerignore"), dockerfile + ".dockerignore"} {
		if err := noSymlinks(in.Src, f); err != nil {
			return fmt.Errorf("build: %w", err)
		}
	}
	if fi, err := os.Stat(ctxDir); err != nil || !fi.IsDir() {
		return fmt.Errorf("o contexto do build %q não existe no repositório", rel)
	}
	if _, err := os.Stat(dockerfile); err != nil {
		return fmt.Errorf("o Dockerfile %q não existe no repositório; confira o caminho", file)
	}
	rep.Dir, rep.Dockerfile = ctxDir, dockerfile
	return nil
}

func (p Policy) prepareAuto(in node.DockerPrepareReq, rep *node.DockerPrepareReply) error {
	ctxDir := in.Proj
	if in.Root != "" {
		ctxDir = in.Src
	}
	for _, f := range detect.AutoReadFiles {
		for _, base := range []string{in.Proj, in.Src} {
			if err := noSymlinks(in.Src, filepath.Join(base, f)); err != nil {
				return fmt.Errorf("build: %w", err)
			}
		}
	}
	plan, err := detect.PlanDockerfile(in.Proj, in.Root, detect.DockerfileOptions{
		BaseImagePrefix: in.BaseImagePrefix, Port: in.Port, Build: in.Build, Start: in.Start})
	if err != nil {
		return err
	}
	rep.Kind, rep.Port, rep.Notes = plan.Kind, plan.Port, plan.Notes
	rep.Dir, rep.Dockerfile = ctxDir, filepath.Join(ctxDir, generatedDockerfile)
	if err := writeFresh(rep.Dockerfile, plan.Dockerfile); err != nil {
		return err
	}
	if !detect.HasDockerignore(ctxDir) {
		return writeFresh(rep.Dockerfile+".dockerignore", plan.Ignore)
	}
	return nil
}
