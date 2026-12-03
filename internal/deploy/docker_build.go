package deploy

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/viniciusdev772/br_panel/internal/docker"
	"github.com/viniciusdev772/br_panel/internal/node"
	"github.com/viniciusdev772/br_panel/internal/store"
	"github.com/viniciusdev772/br_panel/internal/sysinfo"
	"github.com/viniciusdev772/br_panel/internal/validate"
)

var (
	errRateLimited = errors.New("limite de downloads do Docker Hub: cadastre um registro (menu Docker) ou configure um mirror no daemon.json")
	errBuildOOM    = errors.New("o build ficou sem memória: adicione swap ao servidor ou reduza os builds simultâneos (Configurações > Docker)")
)

// Pre-flight limits: a build or pull that starts on a nearly full disk fills it and takes the
// daemon (and every container) down with it.
const (
	minFreeBytes   = 2 << 30 // refuse below ~2 GB free...
	minFreePercent = 10      // ...or below 10% of the filesystem
	lowRAMBytes    = 1 << 30
)

// inlineDockerfile is the name the inline Dockerfile of an app is written to.
const inlineDockerfile = "Dockerfile.brpanel"

// acquireBuild takes one build slot (docker_max_builds, default 1): builds run under dockerd's
// own cgroup, so several at once can take the whole host down. It waits for its turn or ctx.
func (d *Deployer) acquireBuild(ctx context.Context, log io.Writer) (func(), error) {
	d.dk.buildMu.Lock()
	if d.dk.buildSem == nil {
		d.dk.buildSem = make(chan struct{}, max(d.Settings().DockerMaxBuildsN(), 1))
	}
	sem := d.dk.buildSem
	d.dk.buildMu.Unlock()
	select {
	case sem <- struct{}{}:
	default:
		fmt.Fprintln(log, "aguardando outro build terminar (um por vez; ajuste em Configurações > Docker)…")
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return func() { <-sem }, nil
}

// diskFree is the free and total bytes of the filesystem holding dir; zero when unknown.
func (d *Deployer) diskFree(dir string) (free, total int64) {
	if d.dk.diskFree != nil {
		return d.dk.diskFree(dir)
	}
	f, t := docker.DiskFree(dir)
	return int64(f), int64(t)
}

// preflight refuses a build that would fill the disk of the Docker root and warns about low RAM.
func (d *Deployer) preflight(ctx context.Context, dk *docker.Client, app string, log io.Writer) error {
	return d.preflightApp(ctx, dk, store.App{Name: app}, log)
}

// preflightApp is preflight for the app's own server: for one on another server the disk and the
// memory are read there, through its agent.
func (d *Deployer) preflightApp(ctx context.Context, dk *docker.Client, a store.App, log io.Writer) error {
	app := a.Name
	var remote node.Node
	if a.Remote() {
		remote = d.serverFor(a)
	}
	if info, err := dk.Info(ctx); err == nil && info.DockerRootDir != "" {
		free, total := d.diskFree(info.DockerRootDir)
		if remote != nil && d.dk.diskFree == nil {
			h := remote.Host(info.DockerRootDir)
			free, total = h.DiskTotal-h.DiskUsed, h.DiskTotal
		}
		if lowDisk(free, total) {
			d.Store.AddEventT(store.TopicDiskLow, "error", "docker", app,
				fmt.Sprintf("pouco espaço em disco para o Docker: %d MB livres", free>>20))
			return fmt.Errorf("pouco espaço em disco para o build (%d MB livres em %s%s). Libere espaço: Docker > Limpeza remove imagens e cache sem uso", free>>20, info.DockerRootDir, onServer(a))
		}
	}
	host := sysinfo.ReadHost(d.DataDir, 1)
	if remote != nil {
		host = remote.Host(d.DataDir)
	}
	if h := host; h.MemTotal > 0 {
		if avail := h.MemTotal - h.MemUsed; avail < lowRAMBytes {
			fmt.Fprintf(log, "AVISO: só %d MB de memória livre: o build pode ser morto por falta de memória. Considere adicionar swap.\n", avail>>20)
		}
	}
	return nil
}

// buildDockerfile builds the release image from the app's Dockerfile (in the repository, or the
// inline one) with BuildKit and tags it.
func (b dockerBackend) buildDockerfile(ctx context.Context, dk *docker.Client, rc *runCtx, tag string) error {
	d, a, log := b.d, rc.app, rc.log
	sp := a.Docker
	in, err := b.inputs(ctx, rc)
	if err != nil {
		return err
	}
	ctxDir, dockerfile := in.dir, in.dockerfile
	args, err := validate.BuildArgs(sp.BuildArgs)
	if err != nil {
		return err
	}
	secrets, err := d.buildSecrets(a)
	if err != nil {
		return err
	}
	var plain []string
	for _, s := range secrets {
		plain = append(plain, s[1])
	}
	// Everything the build prints passes through the redactor: a Dockerfile that echoes a secret
	// must not copy it into the deploy log. The tail feeds the error translation below.
	tail := &tailBuffer{max: 16 << 10}
	clean, flush := redact(log, plain)
	defer flush()
	out := io.MultiWriter(clean, tail)

	if err := d.preflightApp(ctx, dk, a, log); err != nil {
		return err
	}
	release, err := d.acquireBuild(ctx, log)
	if err != nil {
		return err
	}
	defer release()

	pull := sp.Pull || imagesNeedPull(in.froms)
	spec := docker.BuildSpec{
		Dir: ctxDir, Dockerfile: dockerfile, Tag: tag, Target: sp.Target, Platform: sp.Platform,
		Args: args, SecretEnv: secrets, Pull: pull, NoCache: rc.clean,
		Labels: map[string]string{"brpanel.app": a.Name, "brpanel.release": fmt.Sprint(rc.release.Seq)},
		Auth:   d.buildAuthImgs(sp.Registry, in.froms),
	}
	fmt.Fprintf(log, "construindo a imagem a partir de %s (contexto %s)\n", filepath.Base(dockerfile), filepath.Base(ctxDir))
	if len(secrets) > 0 {
		fmt.Fprintf(log, "segredos de build: %d (entram só pelo BuildKit, fora do histórico da imagem)\n", len(secrets))
	}
	if err := dk.Build(ctx, out, spec); err != nil {
		return translateBuildError(err, tail.String())
	}
	return nil
}

// buildInputs resolves the context folder and the Dockerfile path of a build and proves they are
// inside the checkout: the repository is hostile and the panel (root) reads what they point at.
func (b dockerBackend) buildInputs(rc *runCtx) (ctxDir, dockerfile string, err error) {
	d, a := b.d, rc.app
	sp := a.Docker
	if sp.DockerfileInline != "" {
		ctxDir = filepath.Join(d.Paths.AppDir(a.Name), "inline")
		if err := os.RemoveAll(ctxDir); err != nil {
			return "", "", err
		}
		if err := os.MkdirAll(ctxDir, 0o755); err != nil {
			return "", "", err
		}
		dockerfile = filepath.Join(ctxDir, inlineDockerfile)
		if err := os.WriteFile(dockerfile, []byte(sp.DockerfileInline), 0o644); err != nil {
			return "", "", err
		}
		return ctxDir, dockerfile, nil
	}
	if sp.Source == "auto" {
		return b.autoInputs(rc)
	}
	file, rel := orDefault(sp.Dockerfile, "Dockerfile"), orDefault(sp.Context, ".")
	if err := validate.RelPath("Dockerfile", file); err != nil {
		return "", "", err
	}
	if err := validate.RelPath("Contexto do build", rel); err != nil {
		return "", "", err
	}
	proj := rc.proj
	ctxDir = filepath.Join(proj, filepath.FromSlash(rel))
	dockerfile = filepath.Join(proj, filepath.FromSlash(file))
	for _, p := range []string{ctxDir, dockerfile, filepath.Join(ctxDir, ".dockerignore"), dockerfile + ".dockerignore"} {
		if err := noSymlinks(rc.src, p); err != nil {
			return "", "", fmt.Errorf("build: %w", err)
		}
	}
	if fi, err := os.Stat(ctxDir); err != nil || !fi.IsDir() {
		return "", "", fmt.Errorf("o contexto do build %q não existe no repositório", rel)
	}
	if _, err := os.Stat(dockerfile); err != nil {
		return "", "", fmt.Errorf("o Dockerfile %q não existe no repositório (branch %s); confira o caminho", file, a.Branch)
	}
	return ctxDir, dockerfile, nil
}

func orDefault(v, def string) string {
	if strings.TrimSpace(v) == "" {
		return def
	}
	return v
}

// buildSecrets maps the names the app exposes as build secrets to their values in its variables.
func (d *Deployer) buildSecrets(a store.App) ([][2]string, error) {
	if len(a.Docker.BuildSecrets) == 0 {
		return nil, nil
	}
	kv, err := d.envPairs(a)
	if err != nil {
		return nil, err
	}
	vals := map[string]string{}
	for _, p := range kv {
		vals[p[0]] = p[1]
	}
	var out [][2]string
	for _, name := range a.Docker.BuildSecrets {
		v, ok := vals[name]
		if !ok {
			return nil, fmt.Errorf("o segredo de build %q não existe nas variáveis de ambiente do app", name)
		}
		out = append(out, [2]string{name, v})
	}
	return out, nil
}

// fromNeedsPull reports whether any base image of the Dockerfile is untagged or `latest`: those
// move under the same name, so the build asks the registry. Pinned tags are not re-checked on
// every deploy (Docker Hub rate-limits pulls).
func fromNeedsPull(dockerfile string) bool { return imagesNeedPull(fromImages(dockerfile)) }

// imagesNeedPull is fromNeedsPull for the list of base images (the agent reads the Dockerfile of
// an app built on another server and sends the list back).
func imagesNeedPull(imgs []string) bool {
	for _, img := range imgs {
		if strings.ContainsAny(img, "$@") {
			continue // a build argument or a digest: nothing to infer
		}
		last := img[strings.LastIndex(img, "/")+1:]
		_, tag, hasTag := strings.Cut(last, ":")
		if !hasTag || tag == "latest" {
			return true
		}
	}
	return false
}

// buildAuth is the credential of the app's registry for the build: the first base image of the
// Dockerfile that lives on that registry decides, so a private image in a later stage (after a
// public builder stage) still gets it. Images of other hosts never receive it (authFor).
func (d *Deployer) buildAuth(registry, dockerfile string) *docker.Auth {
	return d.buildAuthImgs(registry, fromImages(dockerfile))
}

// buildAuthImgs is buildAuth for the list of base images.
func (d *Deployer) buildAuthImgs(registry string, imgs []string) *docker.Auth {
	if registry == "" {
		return nil
	}
	for _, img := range imgs {
		if strings.Contains(img, "$") {
			continue
		}
		if au := d.authFor(registry, img); au != nil {
			return au
		}
	}
	return nil
}

// fromImages lists the images named by FROM instructions, without stage aliases and `scratch`.
func fromImages(dockerfile string) []string { return docker.FromImages(dockerfile) }

// translateBuildError turns what the build printed into a sentence the user can act on.
func translateBuildError(err error, tail string) error {
	low := strings.ToLower(tail + " " + err.Error())
	switch {
	case strings.Contains(low, "toomanyrequests") || strings.Contains(low, "pull rate limit"):
		return errRateLimited
	case strings.Contains(low, "exit code: 137") || strings.Contains(low, "signal: killed") || strings.Contains(low, "out of memory") || strings.Contains(low, "oomkilled"):
		return errBuildOOM
	}
	return err
}

// tailBuffer keeps the last max bytes written to it.
type tailBuffer struct {
	mu  sync.Mutex
	max int
	buf []byte
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, p...)
	if len(t.buf) > t.max {
		t.buf = t.buf[len(t.buf)-t.max:]
	}
	return len(p), nil
}

func (t *tailBuffer) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(t.buf)
}

// redactHold is how much of an unfinished line the redactor holds back waiting for its end.
const redactHold = 64 << 10

// redact wraps w so that every occurrence of a secret value becomes ***. Values shorter than
// 4 bytes are left alone (they would blank out ordinary words). Output is held back until the end
// of its line: the build's output arrives in chunks that may cut a secret in two, and each half
// alone would go through. flush writes what is still held (call it when the build ends).
func redact(w io.Writer, secrets []string) (out io.Writer, flush func()) {
	var olds []string
	for _, s := range secrets {
		if len(s) >= 4 {
			olds = append(olds, s)
		}
	}
	if len(olds) == 0 {
		return w, func() {}
	}
	r := &redactor{w: w, secrets: olds}
	return r, func() { _ = r.flush() }
}

type redactor struct {
	mu      sync.Mutex
	w       io.Writer
	secrets []string
	pending []byte
}

func (r *redactor) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.pending = append(r.pending, p...)
	cut := bytes.LastIndexByte(r.pending, '\n') + 1
	if cut == 0 {
		if len(r.pending) < redactHold {
			return len(p), nil
		}
		cut = len(r.pending) // a huge line without an end: give up waiting
	}
	if err := r.emit(r.pending[:cut]); err != nil {
		return 0, err
	}
	r.pending = append(r.pending[:0], r.pending[cut:]...)
	return len(p), nil
}

func (r *redactor) flush() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	err := r.emit(r.pending)
	r.pending = r.pending[:0]
	return err
}

func (r *redactor) emit(q []byte) error {
	if len(q) == 0 {
		return nil
	}
	for _, s := range r.secrets {
		q = bytes.ReplaceAll(q, []byte(s), []byte("***"))
	}
	_, err := r.w.Write(q)
	return err
}

// lowDisk reports whether a filesystem is too full for a build or an image pull: under ~2 GB or
// under 10% free. The janitor of the Docker screen uses the same limit to start cleaning.
func lowDisk(free, total int64) bool {
	return total > 0 && (free < minFreeBytes || free*100 < total*minFreePercent)
}
