package docker

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/viniciusdev772/br_panel/internal/execx"
)

// BuildSpec describes one image build.
type BuildSpec struct {
	// Dir is the build context (an absolute path); the CLI runs there.
	Dir string
	// Dockerfile is its path, absolute or relative to Dir. The checkout is hostile, so Build itself
	// refuses ".." segments and any file that, after symlinks, lies outside Dir.
	Dockerfile string
	// Tag is the image tag to create (brpanel/<app>:r<seq>).
	Tag string
	// Target is the multi-stage target ("" = last stage); Platform e.g. "linux/amd64".
	Target, Platform string
	// Args are --build-arg pairs. They are visible in `docker history`, so they are non-secret by
	// contract; validate.BuildArgs refuses names that look secret.
	Args [][2]string
	// SecretEnv are build secrets, name and value. The value goes to the child's environment and
	// the CLI reads it with `--secret id=NAME,env=NAME`, so it is never in argv or the log.
	SecretEnv [][2]string
	Labels    map[string]string
	// Pull re-checks the base image's registry; NoCache disables layer cache (deploy --clean).
	Pull, NoCache bool
	// Auth is the registry credential for private base images (nil = none).
	Auth *Auth
}

var (
	argNameRe   = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,127}$`)
	labelKeyRe  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$`)
	buildWordRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_./:@-]{0,254}$`)
)

func cleanValue(v string) bool { return !strings.ContainsAny(v, "\x00\n\r") }

func hasDotDot(p string) bool {
	for _, seg := range strings.Split(filepath.ToSlash(p), "/") {
		if seg == ".." {
			return true
		}
	}
	return false
}

// resolveDockerfile joins the Dockerfile with Dir and proves, after following symlinks, that the
// file really lies inside the build context: the checkout is hostile, and BuildKit would read a
// symlink to /etc/passwd (or any host file) into the build log and layers.
func resolveDockerfile(dir, dockerfile string) (string, error) {
	p := dockerfile
	if !filepath.IsAbs(p) {
		p = filepath.Join(dir, p)
	}
	realDir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", fmt.Errorf("contexto do build inválido: %w", err)
	}
	realFile, err := filepath.EvalSymlinks(p)
	if err != nil {
		return "", fmt.Errorf("Dockerfile não encontrado: %s", dockerfile)
	}
	rel, err := filepath.Rel(realDir, realFile)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", errors.New("o Dockerfile está fora do contexto do build")
	}
	if fi, err := os.Stat(realFile); err != nil || !fi.Mode().IsRegular() {
		return "", errors.New("o Dockerfile não é um arquivo comum")
	}
	return realFile, nil
}

func (s BuildSpec) validate() error {
	switch {
	case !filepath.IsAbs(s.Dir):
		return errors.New("o contexto do build deve ser um caminho absoluto")
	case s.Dockerfile == "" || !cleanValue(s.Dockerfile) || strings.HasPrefix(s.Dockerfile, "-") || hasDotDot(s.Dockerfile):
		return errors.New("Dockerfile inválido")
	case !buildWordRe.MatchString(s.Tag):
		return fmt.Errorf("tag de imagem inválida: %q", s.Tag)
	case s.Target != "" && !buildWordRe.MatchString(s.Target):
		return fmt.Errorf("target de build inválido: %q", s.Target)
	case s.Platform != "" && !buildWordRe.MatchString(s.Platform):
		return fmt.Errorf("plataforma inválida: %q", s.Platform)
	}
	for _, a := range s.Args {
		if !argNameRe.MatchString(a[0]) || !cleanValue(a[1]) {
			return fmt.Errorf("build arg inválido: %q", a[0])
		}
	}
	for _, a := range s.SecretEnv {
		if !argNameRe.MatchString(a[0]) || reservedEnv(a[0]) || !cleanValue(a[1]) {
			return fmt.Errorf("segredo de build inválido: %q", a[0])
		}
	}
	for k, v := range s.Labels {
		if !labelKeyRe.MatchString(k) || !cleanValue(v) {
			return fmt.Errorf("label inválido: %q", k)
		}
	}
	return nil
}

// ErrNoBuildx is returned by Build when the buildx plugin is missing and the CLI is 23.0 or newer:
// from that release on `DOCKER_BUILDKIT=1 docker build` stops at once without the plugin ("BuildKit
// is enabled but the buildx component is missing"), and the legacy builder cannot run the
// panel's Dockerfiles (secret and cache mounts).
var ErrNoBuildx = errors.New("o plugin buildx do Docker não está instalado e, a partir do Docker 23, os builds de imagem precisam dele: instale o pacote docker-buildx-plugin (ou docker-buildx, no Docker da distribuição) e faça o deploy de novo")

// builtinBuildKit reports whether `docker build` can still run BuildKit without the buildx plugin,
// as the CLI did up to 20.10 and 22.06. An unknown version gets the benefit of the doubt: the
// build itself then says what is wrong.
func (c *Client) builtinBuildKit(ctx context.Context) bool {
	v, err := c.cliOutput(ctx, "version", "--format", "{{.Client.Version}}")
	if err != nil || len(versionParts(v)) == 0 {
		return true
	}
	return !VersionAtLeast(v, "23")
}

// hasBuildx reports whether `docker buildx` works. A positive answer is remembered; a negative one
// is asked again next time (the installer may add the plugin while the panel runs).
func (c *Client) hasBuildx(ctx context.Context) bool {
	c.buildxMu.Lock()
	defer c.buildxMu.Unlock()
	if c.buildxOK {
		return true
	}
	if _, err := c.cliOutput(ctx, "buildx", "version"); err == nil {
		c.buildxOK = true
	}
	return c.buildxOK
}

// buildArgs returns the argv after "docker" for spec (buildx or the plain fallback).
func buildArgs(spec BuildSpec, buildx bool) []string {
	var a []string
	if buildx {
		a = []string{"buildx", "build", "--progress=plain", "--load", "--provenance=false", "--sbom=false"}
	} else {
		a = []string{"build", "--progress=plain"}
	}
	if spec.Pull {
		a = append(a, "--pull")
	}
	if spec.NoCache {
		a = append(a, "--no-cache")
	}
	a = append(a, "-t", spec.Tag, "-f", spec.Dockerfile)
	if spec.Target != "" {
		a = append(a, "--target", spec.Target)
	}
	if spec.Platform != "" {
		a = append(a, "--platform", spec.Platform)
	}
	keys := make([]string, 0, len(spec.Labels))
	for k := range spec.Labels {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		a = append(a, "--label", k+"="+spec.Labels[k])
	}
	for _, p := range spec.Args {
		a = append(a, "--build-arg", p[0]+"="+p[1])
	}
	for _, p := range spec.SecretEnv {
		a = append(a, "--secret", "id="+p[0]+",env="+p[0])
	}
	return append(a, "--", ".")
}

// Build builds an image with `docker buildx build` (falling back to `docker build` with BuildKit
// when buildx is missing and the CLI still has BuildKit built in, before 23.0; ErrNoBuildx
// otherwise) and loads it into the daemon. Output goes to log. The build runs under the default
// `docker` driver, so concurrent builds are the caller's to serialise.
func (c *Client) Build(ctx context.Context, log io.Writer, spec BuildSpec) error {
	if err := spec.validate(); err != nil {
		return err
	}
	if _, err := c.ensureAPI(ctx); err != nil {
		return err
	}
	if c.Remote() {
		r := c.remoteCLI()
		if r == nil {
			return ErrRemoteCLI
		}
		return r.Build(ctx, log, spec) // the agent resolves and checks the Dockerfile where it lies
	}
	dfile, err := resolveDockerfile(spec.Dir, spec.Dockerfile)
	if err != nil {
		return err
	}
	spec.Dockerfile = dfile
	buildx := c.hasBuildx(ctx)
	if !buildx && !c.builtinBuildKit(ctx) {
		return ErrNoBuildx
	}
	cfgDir, cleanup, err := c.tempConfig(spec.Auth)
	if err != nil {
		return err
	}
	defer cleanup()
	extra := make([]string, 0, len(spec.SecretEnv)+1)
	if !buildx {
		extra = append(extra, "DOCKER_BUILDKIT=1")
	}
	for _, p := range spec.SecretEnv {
		extra = append(extra, p[0]+"="+p[1])
	}
	return execx.RunOpts(ctx, log, execx.Opts{Dir: spec.Dir, Env: c.cliEnv(cfgDir, extra...)},
		c.binary(), buildArgs(spec, buildx)...)
}
