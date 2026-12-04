package deploy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/viniciusdev772/br_panel/internal/docker"
	"github.com/viniciusdev772/br_panel/internal/store"
	"github.com/viniciusdev772/br_panel/internal/validate"
	"github.com/viniciusdev772/br_panel/internal/volume"
)

// Compose apps run `docker compose` on a sanitized copy of the user's file (internal/docker
// composesan.go): the model written to disk is what runs, so validation and execution see the
// same bytes. One release = one model-<seq>.json plus the project files it reads, copied to
// files-<seq> (docker_composefiles.go); a rollback runs the target's model, and folder, again.

const (
	composeMinVersion = "2.24" // oldest Compose the panel runs
	composeTestedUpTo = "5.7"  // newer minors run the sanitizer in strict mode
	composeStrictFrom = "5.8"
	composeLabelProj  = "com.docker.compose.project"
	composeLabelSvc   = "com.docker.compose.service"
	composeDefaultMB  = 512 // mem_limit of a service that sets none
)

var composeFileNames = []string{"compose.yaml", "compose.yml", "docker-compose.yaml", "docker-compose.yml"}

// composeArt is what build hands to activate for a compose app.
type composeArt struct {
	Project string
	Dir     string // <data>/apps/<app>/compose: where the models live and compose runs
	Model   string // model-<seq>.json
	EnvFile string
	Result  docker.Result
	Auth    *docker.Auth
}

func (c composeArt) spec(args ...string) docker.ComposeSpec {
	return docker.ComposeSpec{Project: c.Project, Dir: c.Dir, EnvFile: c.EnvFile, Files: []string{c.Model}, Auth: c.Auth, Args: args}
}

func composeProject(app string) string { return "brp-" + app }

func (d *Deployer) composeDir(app string) string {
	return filepath.Join(d.Paths.AppDir(app), "compose")
}

func (d *Deployer) composeModel(app string, seq int) string {
	return filepath.Join(d.composeDir(app), fmt.Sprintf("model-%d.json", seq))
}

func (d *Deployer) composeMeta(app string, seq int) string {
	return filepath.Join(d.composeDir(app), fmt.Sprintf("model-%d.meta.json", seq))
}

func (d *Deployer) composeEnvFile(app string) string {
	return filepath.Join(d.Paths.Data, "env", app+".compose.env")
}

// composeSource finds the compose file: the inline text (written to <app>/compose/inline.yaml),
// the file the app names, or the first of the usual names at the top of the project folder. It
// returns the file, the directory its relative paths resolve against and the root nothing may
// leave.
func (d *Deployer) composeSource(a store.App, proj string) (file, projDir, root string, err error) {
	sp := a.Docker
	if sp.ComposeInline != "" {
		dir := d.composeDir(a.Name)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return "", "", "", err
		}
		file = filepath.Join(dir, "inline.yaml")
		if err := os.WriteFile(file, []byte(sp.ComposeInline), 0o600); err != nil {
			return "", "", "", err
		}
		return file, dir, dir, nil
	}
	src := d.Paths.SrcDir(a.Name)
	rel := sp.ComposeFile
	if rel == "" {
		for _, n := range composeFileNames {
			if fi, err := os.Lstat(filepath.Join(proj, n)); err == nil && fi.Mode().IsRegular() {
				rel = n
				break
			}
		}
		if rel == "" {
			return "", "", "", fmt.Errorf("não encontrei um arquivo compose na raiz do repositório (procurei %s); informe o caminho ou cole o conteúdo no formulário", strings.Join(composeFileNames, ", "))
		}
	}
	if err := validate.RelPath("Arquivo compose", rel); err != nil {
		return "", "", "", err
	}
	file = filepath.Join(proj, filepath.FromSlash(rel))
	if err := noSymlinks(src, file); err != nil {
		return "", "", "", fmt.Errorf("arquivo compose: %w", err)
	}
	if fi, err := os.Stat(file); err != nil || !fi.Mode().IsRegular() {
		return "", "", "", fmt.Errorf("o arquivo compose %q não existe no repositório (branch %s)", rel, a.Branch)
	}
	return file, filepath.Dir(file), proj, nil
}

var (
	composeRemoteRe = regexp.MustCompile(`(://|git@|oci:|github\.com|\.\.)`)
	composeAbsRe    = regexp.MustCompile(`(^|[\s"'\[,])/[^\s]`)
	// composeTokenRe finds the path-like words of an include/extends line. Any word counts, not
	// only *.yaml: compose reads a .json file (another app's model) or a file without extension
	// just the same.
	composeTokenRe = regexp.MustCompile(`[A-Za-z0-9_.][A-Za-z0-9_./-]*`)
	composeKeyRe   = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
)

// composeRefWords returns the values of one include/extends line: "- path: a.json" gives
// "a.json", "include: [a, b]" gives "a" and "b". A leading YAML key is dropped so it is not taken
// for a file name.
func composeRefWords(line string) []string {
	v := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "- "))
	if k, rest, ok := strings.Cut(v, ":"); ok && composeKeyRe.MatchString(strings.TrimSpace(k)) {
		v = rest
	}
	return composeTokenRe.FindAllString(v, -1)
}

// scanComposeRefs reads the raw YAML before `compose config` (which would fetch a remote include
// or extend) and refuses `include:` and `extends:` entries that are remote or leave root. Every
// word of those entries that names something in the checkout must not pass through a symbolic
// link, and the `.env` compose reads beside an included file must not be one either. Local
// included files are scanned the same way. It is a line scan, not a YAML parser: when in doubt
// it refuses.
func scanComposeRefs(file, root string, depth int, seen map[string]bool) error {
	if depth > 5 {
		return errors.New("include aninhado demais")
	}
	if seen[file] {
		return nil
	}
	seen[file] = true
	data, err := os.ReadFile(file)
	if err != nil {
		return nil // compose reports a missing file itself
	}
	var block []string
	blockIndent := -1
	include := false
	lines := strings.Split(string(data), "\n")
	for _, ln := range lines {
		if i := strings.Index(ln, " #"); i >= 0 {
			ln = ln[:i]
		}
		trim := strings.TrimSpace(ln)
		if trim == "" || strings.HasPrefix(trim, "#") {
			continue
		}
		indent := len(ln) - len(strings.TrimLeft(ln, " \t"))
		key := strings.TrimSpace(strings.TrimPrefix(trim, "- "))
		starts := strings.HasPrefix(key, "include:") || strings.HasPrefix(key, "extends:")
		switch {
		case starts:
			blockIndent = indent
			block = append(block, key)
			include = include || strings.HasPrefix(key, "include:")
		case blockIndent >= 0 && (indent > blockIndent || strings.HasPrefix(trim, "-") && indent == blockIndent):
			block = append(block, trim)
		default:
			blockIndent = -1
		}
	}
	dir := filepath.Dir(file)
	// An included file is interpolated with the .env of its own folder, read by compose (root)
	// even though the panel replaces the main file's .env.
	envOf := func(d string) error {
		if !include {
			return nil
		}
		if err := noSymlinks(root, filepath.Join(d, ".env")); err != nil {
			return fmt.Errorf("`include`: o .env de %q: %w", d, err)
		}
		return nil
	}
	for _, b := range block {
		if composeRemoteRe.MatchString(b) || composeAbsRe.MatchString(b) {
			return fmt.Errorf("`include`/`extends` apontando para fora do repositório ou para um endereço remoto não é aceito (%q): copie o arquivo para o repositório", strings.TrimSpace(b))
		}
		// An include can name an env_file or a project_directory, which compose reads (as root)
		// for interpolation without the file ever appearing in the model the sanitizer sees. The
		// flow style ("- {path: a.yaml, env_file: x}") carries them inside the line.
		if strings.Contains(b, "env_file") || strings.Contains(b, "project_directory") {
			return fmt.Errorf("`include` com env_file ou project_directory não é aceito (%q): use as variáveis do app", strings.TrimSpace(b))
		}
		for _, ref := range composeRefWords(b) {
			sub := filepath.Join(dir, ref)
			if !under(root, sub) {
				return fmt.Errorf("`include`/`extends` de %q sai da pasta do repositório", ref)
			}
			// The check above is lexical: a link in the checkout would still point compose (root)
			// at any file of the server, another app's resolved model with its secrets included.
			if err := noSymlinks(root, sub); err != nil {
				return fmt.Errorf("`include`/`extends` de %q: %w", ref, err)
			}
			fi, err := os.Stat(sub)
			if err != nil || !fi.Mode().IsRegular() {
				continue // a service name, or a file compose will report as missing
			}
			if err := envOf(filepath.Dir(sub)); err != nil {
				return err
			}
			if err := scanComposeRefs(sub, root, depth+1, seen); err != nil {
				return err
			}
		}
	}
	return nil
}

func under(parent, child string) bool {
	rel, err := filepath.Rel(parent, child)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, "../")
}

// dotenvQuote writes a value the way Compose's dotenv reader returns it verbatim: single quotes
// (no interpolation, "$" stays) with \' for a quote. A backslash right before a quote or the end
// would be read as an escape, so such values are refused.
func dotenvQuote(v string) (string, error) {
	if strings.Contains(v, `\'`) || strings.HasSuffix(v, `\`) {
		return "", errors.New("o valor tem uma barra invertida antes de uma aspa ou no fim, que o formato .env do Compose não consegue guardar sem alterar")
	}
	return "'" + strings.ReplaceAll(v, "'", `\'`) + "'", nil
}

// writeComposeEnv writes <data>/env/<app>.compose.env (0600): BRPANEL_PORT plus the app's
// variables with ${{db.VAR}} resolved. It feeds interpolation (${VAR} in the file) and is never
// passed in argv. Variables that would steer Compose itself are dropped.
func (d *Deployer) writeComposeEnv(a store.App, dbc dbContext, log io.Writer) (string, error) {
	kv, err := validate.ParseEnv(a.Env)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	port := a.Docker.ComposePort
	if port == 0 {
		port = a.Docker.ContainerPort
	}
	fmt.Fprintf(&b, "BRPANEL_PORT=%d\n", port)
	for _, p := range kv {
		name := p[0]
		if strings.HasPrefix(name, "COMPOSE_") || strings.HasPrefix(name, "DOCKER_") || strings.HasPrefix(name, "BUILDX_") || name == "BRPANEL_PORT" {
			fmt.Fprintf(log, "AVISO: a variável %s não é passada ao Compose (nome reservado).\n", name)
			continue
		}
		v, _ := dbc.Resolve(p[1])
		q, err := dotenvQuote(v)
		if err != nil {
			return "", fmt.Errorf("variável %s: %w", name, err)
		}
		fmt.Fprintf(&b, "%s=%s\n", name, q)
	}
	path := d.composeEnvFile(a.Name)
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return "", err
	}
	if err := os.WriteFile(path, []byte(b.String()), 0o600); err != nil {
		return "", err
	}
	return path, nil
}

// buildCompose is steps 1-6 of the compose deploy: locate and pre-scan the file, resolve it with
// `compose config`, sanitize, write the model and pull/build what it needs.
func (b dockerBackend) buildCompose(ctx context.Context, dk *docker.Client, rc *runCtx) (artifact, error) {
	d, a, log := b.d, rc.app, rc.log
	sp := a.Docker
	ver, err := dk.ComposeVersion(ctx)
	if err != nil {
		return artifact{}, errors.New("o plugin Docker Compose não está instalado: instale docker-compose-plugin (menu Docker)")
	}
	if !docker.VersionAtLeast(ver, composeMinVersion) {
		return artifact{}, fmt.Errorf("o Docker Compose %s é antigo demais: o painel precisa da versão %s ou mais nova", ver, composeMinVersion)
	}
	strict := docker.VersionAtLeast(ver, composeStrictFrom)
	if strict {
		fmt.Fprintf(log, "AVISO: o Compose %s é mais novo que os testados (até %s): o arquivo passa por uma checagem ainda mais rígida.\n", ver, composeTestedUpTo)
	}
	file, projDir, root, err := d.composeSource(a, rc.proj)
	if err != nil {
		return artifact{}, err
	}
	if err := scanComposeRefs(file, root, 0, map[string]bool{}); err != nil {
		return artifact{}, err
	}
	dbc, err := d.dockerDBContext(ctx, a, log)
	if err != nil {
		return artifact{}, err
	}
	envFile, err := d.writeComposeEnv(a, dbc, log)
	if err != nil {
		return artifact{}, err
	}
	project := composeProject(a.Name)
	fmt.Fprintf(log, "lendo %s\n", strings.TrimPrefix(file, d.Paths.AppDir(a.Name)+"/"))
	model, err := dk.ComposeConfig(ctx, log, docker.ComposeSpec{Project: project, Dir: projDir, EnvFile: envFile, Files: []string{file}})
	if err != nil {
		return artifact{}, fmt.Errorf("o arquivo compose não pôde ser lido: %w", err)
	}
	caps, drop, err := capsFor(sp)
	if err != nil {
		return artifact{}, err
	}
	pol := docker.Policy{
		App: a.Name, Project: project, Release: rc.release.Seq,
		Dir: root, FilesDir: d.Paths.FilesDir(a.Name), VolumesDir: d.Paths.VolumesDir(a.Name),
		IngressService: sp.ComposeService, IngressPort: sp.ComposePort, HostPort: a.Port,
		MemoryMB: a.MemoryMB, CPUPercent: a.CPUPercent, DefaultMemMB: composeDefaultMB,
		PidsLimit: d.Settings().DockerPidsLimitN(), CapAdd: caps, CapDrop: drop, Networks: dbc.Networks, Strict: strict,
		Publish: composePublish(a),
	}
	logPublish(log, a)
	res, err := docker.SanitizeCompose(model, pol)
	if err != nil {
		return artifact{}, err
	}
	for _, w := range res.Warnings {
		fmt.Fprintf(log, "AVISO: %s\n", w)
	}
	cdir := d.composeDir(a.Name)
	if err := os.MkdirAll(cdir, 0o700); err != nil {
		return artifact{}, err
	}
	// The release must not read the checkout again (docker_composefiles.go).
	snap, err := snapshotComposeFiles(res.Model, d.Paths.SrcDir(a.Name), d.composeFiles(a.Name, rc.release.Seq),
		snapLimits{bytes: composeFilesMaxBytes, entries: composeFilesMaxEntries})
	if err != nil {
		return artifact{}, fmt.Errorf("arquivos do repositório usados pelo compose: %w", err)
	}
	if snap.entries > 0 {
		fmt.Fprintf(log, "arquivos do repositório copiados para a versão: %d itens, %d KiB\n", snap.entries, (snap.bytes+1023)>>10)
	}
	raw, err := json.Marshal(res.Model)
	if err != nil {
		return artifact{}, err
	}
	d.syncComposeMounts(a.Name, res, log)
	ca := &composeArt{Project: project, Dir: cdir, Model: d.composeModel(a.Name, rc.release.Seq), EnvFile: envFile, Result: res}
	if err := os.WriteFile(ca.Model, raw, 0o600); err != nil {
		return artifact{}, err
	}
	meta, _ := json.Marshal(res)
	if err := os.WriteFile(d.composeMeta(a.Name, rc.release.Seq), meta, 0o600); err != nil {
		return artifact{}, err
	}
	if res.IngressPort != sp.ContainerPort {
		a.Docker.ContainerPort = res.IngressPort
		rc.app = a
		if res.IngressPort > 0 {
			fmt.Fprintf(log, "serviço de entrada: %s (porta %d)\n", res.Ingress, res.IngressPort)
		}
		if err := d.Store.UpdateConfig(a); err != nil {
			return artifact{}, err
		}
	}
	if res.IngressPort == 0 {
		fmt.Fprintln(log, "nenhum serviço declara porta: o app é uma pilha de trabalhadores, sem site no Nginx")
	}
	ca.Auth = d.composeAuth(sp.Registry, res.Images)
	if err := b.composeFetch(ctx, dk, rc, ca); err != nil {
		return artifact{}, err
	}
	return artifact{Compose: ca}, nil
}

// composeAuth picks the credential of the selected registry for the first image that lives there.
func (d *Deployer) composeAuth(registry string, images []string) *docker.Auth {
	for _, img := range images {
		if au := d.authFor(registry, img); au != nil {
			return au
		}
	}
	return nil
}

// composeFetch pulls the images and builds the services of a model.
func (b dockerBackend) composeFetch(ctx context.Context, dk *docker.Client, rc *runCtx, ca *composeArt) error {
	d, log := b.d, rc.log
	tail := &tailBuffer{max: 16 << 10}
	out := io.MultiWriter(log, tail)
	if len(ca.Result.Images) > 0 {
		fmt.Fprintln(log, "baixando as imagens dos serviços")
		if err := dk.ComposeRun(ctx, out, ca.spec("pull", "--ignore-buildable")); err != nil {
			missing := false
			for _, img := range ca.Result.Images {
				if ok, _ := dk.ImageExists(ctx, img); !ok {
					missing = true
				}
			}
			if missing || ctx.Err() != nil {
				return translateBuildError(err, tail.String())
			}
			fmt.Fprintf(log, "AVISO: não consegui baixar de novo (%v); usando as imagens que já estão no servidor.\n", err)
		}
	}
	if len(ca.Result.Builds) == 0 {
		return nil
	}
	if err := d.preflightApp(ctx, dk, rc.app, log); err != nil {
		return err
	}
	release, err := d.acquireBuild(ctx, log)
	if err != nil {
		return err
	}
	defer release()
	args := []string{"build"}
	if rc.clean {
		args = append(args, "--no-cache")
	}
	fmt.Fprintf(log, "construindo %s\n", strings.Join(ca.Result.Builds, ", "))
	if err := dk.ComposeRun(ctx, out, ca.spec(args...)); err != nil {
		return translateBuildError(err, tail.String())
	}
	return nil
}

// composeVolumes creates the folders the named volumes became and hands them to the user the
// service runs as (the file's numeric `user:`, else the image's).
func (d *Deployer) composeVolumes(ctx context.Context, dk *docker.Client, a store.App, ca *composeArt, log io.Writer) error {
	if len(ca.Result.Volumes) == 0 {
		return nil
	}
	if err := os.MkdirAll(d.Paths.VolumesDir(a.Name), 0o711); err != nil {
		return err
	}
	if err := os.Chmod(d.Paths.VolumesDir(a.Name), 0o711); err != nil {
		return err
	}
	noUser := a
	noUser.Docker.User = ""
	for _, v := range ca.Result.Volumes {
		if err := os.MkdirAll(v.Source, 0o750); err != nil {
			return err
		}
		owner := v.User
		if owner != "" && !strings.Contains(owner, ":") {
			owner += ":" + owner
		}
		if owner == "" {
			img := serviceImage(ca.Result.Model, v.Services[0])
			imgUser := ""
			if info, err := dk.InspectImage(ctx, img); err == nil {
				imgUser = info.Config.User
			}
			owner = d.resolveOwner(ctx, dk, noUser, img, imgUser, log)
		}
		if uid, gid, ok := parseOwner(owner); ok && (uid != 0 || gid != 0) {
			if err := volume.ChownTreeIDs(v.Source, uid, gid); err != nil {
				return fmt.Errorf("volume %q: %w", v.Key, err)
			}
		}
	}
	return nil
}

func serviceImage(model map[string]any, name string) string {
	svcs, _ := model["services"].(map[string]any)
	s, _ := svcs[name].(map[string]any)
	img, _ := s["image"].(string)
	return img
}

// composeContainers lists every container of the project.
func (d *Deployer) composeContainers(ctx context.Context, dk *docker.Client, app string) ([]docker.ContainerSummary, error) {
	list, err := dk.ListContainers(ctx, docker.ListOpts{All: true, Filters: map[string][]string{"label": {composeLabelProj + "=" + composeProject(app)}}})
	if err != nil {
		return nil, err
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Labels[composeLabelSvc] < list[j].Labels[composeLabelSvc] })
	return list, nil
}

// activateCompose is steps 7-8: bring the project up, gate the ingress service, publish, and go
// back to the previous model when the new one does not come up.
func (b dockerBackend) activateCompose(ctx context.Context, rc *runCtx, art artifact) error {
	d, log := b.d, rc.log
	a, ca := rc.app, art.Compose
	if ca == nil {
		return errors.New("deploy compose sem modelo")
	}
	if live, ok := d.Store.Get(a.Name); ok {
		a.PortOff, a.ActiveN, a.ActiveRelease = live.PortOff, live.ActiveN, live.ActiveRelease
	}
	defer d.invalidateList()
	dk, err := d.clientFor(ctx, a)
	if err != nil {
		return err
	}
	if msg := d.PortConflict(a); msg != "" {
		return errors.New(msg)
	}
	rel := rc.release
	prev, hasPrev := d.Store.ActiveRelease(a.Name)
	if err := d.composeVolumes(ctx, dk, a, ca, log); err != nil {
		return err
	}
	wait := a.Docker.HealthTimeout
	if wait <= 0 {
		wait = d.Settings().DockerHealthTimeoutN()
	}
	// compose keeps the containers of unchanged services: their earlier restarts are not this deploy's.
	base := d.composeRestarts(ctx, dk, a.Name)
	fmt.Fprintln(log, "iniciando os serviços (docker compose up)")
	if err := dk.ComposeUp(ctx, log, ca.spec(), wait); err != nil {
		return fmt.Errorf("%w; %s", err, b.composeBack(dk, a, ca, prev, hasPrev, log))
	}
	if ca.Result.IngressPort > 0 {
		if err := b.composeGate(ctx, dk, a, ca, base, log); err != nil {
			return fmt.Errorf("%w; %s", err, b.composeBack(dk, a, ca, prev, hasPrev, log))
		}
	}
	if err := b.composeStable(ctx, dk, a.Name, base, log); err != nil {
		return fmt.Errorf("%w; %s", err, b.composeBack(dk, a, ca, prev, hasPrev, log))
	}
	if err := d.Store.FinishRelease(rel.ID, store.ReleaseRetired, "", "", ""); err != nil {
		return err
	}
	if err := d.Store.ActivateRelease(a.Name, rel.ID, 0, a.Stride(), 1); err != nil {
		return err
	}
	a.PortOff, a.ActiveN, a.ActiveRelease = 0, 1, rel.ID
	rc.app = a
	if ca.Result.IngressPort > 0 {
		if perr := rc.publish(ctx); perr != nil {
			if hasPrev {
				_ = d.Store.ActivateRelease(a.Name, prev.ID, 0, prev.Stride, 1)
			} else {
				_ = d.Store.RetractRelease(a.Name, rel.ID, perr.Error()) // composeBack takes the project down
			}
			return fmt.Errorf("%w; %s", perr, b.composeBack(dk, a, ca, prev, hasPrev, log))
		}
	} else {
		fmt.Fprintln(log, "app sem porta: não há site no Nginx")
	}
	d.retainReleases(context.WithoutCancel(ctx), dk, a, log)
	fmt.Fprintf(log, "versão v%d no ar\n", rel.Seq)
	return nil
}

// composeBack explains a failed start (the services' last output) and starts the previous model
// again; without one the broken project is taken down. It returns the sentence for the error.
func (b dockerBackend) composeBack(dk *docker.Client, a store.App, ca *composeArt, prev store.Release, hasPrev bool, log io.Writer) string {
	d := b.d
	ctx, cancel := detached(5 * time.Minute)
	defer cancel()
	fmt.Fprintln(log, "últimas linhas dos serviços:")
	_ = dk.ComposeLogs(ctx, log, ca.spec(), 80)
	if !hasPrev {
		_ = dk.ComposeDown(ctx, io.Discard, ca.spec(), false)
		return "os serviços foram removidos"
	}
	old := d.composeModel(a.Name, prev.Seq)
	if _, err := os.Stat(old); err != nil {
		return fmt.Sprintf("não consegui restaurar a versão v%d: o modelo dela não existe mais", prev.Seq)
	}
	back := *ca
	back.Model = old
	if err := dk.ComposeUp(ctx, log, back.spec(), d.Settings().DockerHealthTimeoutN()); err != nil {
		return fmt.Sprintf("não consegui restaurar a versão v%d: %v", prev.Seq, err)
	}
	return fmt.Sprintf("restaurada a versão v%d", prev.Seq)
}

// composeGate is the panel-side check of the ingress service: it must answer on its own address
// and through the published loopback port, like a single container does.
func (b dockerBackend) composeGate(ctx context.Context, dk *docker.Client, a store.App, ca *composeArt, base map[string]int, log io.Writer) error {
	d := b.d
	list, err := dk.ListContainers(ctx, docker.ListOpts{All: true, Filters: map[string][]string{"label": {
		composeLabelProj + "=" + ca.Project, composeLabelSvc + "=" + ca.Result.Ingress}}})
	if err != nil {
		return err
	}
	if len(list) == 0 {
		return fmt.Errorf("o serviço de entrada %q não está rodando", ca.Result.Ingress)
	}
	c := list[0]
	info, err := dk.InspectContainer(ctx, c.ID)
	if err != nil {
		return err
	}
	g := d.gateFor(a, false)
	g.cport = ca.Result.IngressPort
	for name, n := range info.NetworkSettings.Networks {
		if n.IPAddress != "" && (g.network == appNetwork(a.Name) || name == ca.Project+"_default") {
			g.network = name
		}
	}
	return d.waitReady(ctx, dk, []target{{id: c.ID, name: c.Name(), hostPort: a.Port, restarts: base[c.ID]}}, g, log)
}

// composeRestarts records the RestartCount of every container the project has now, by ID.
func (d *Deployer) composeRestarts(ctx context.Context, dk *docker.Client, app string) map[string]int {
	out := map[string]int{}
	list, err := d.composeContainers(ctx, dk, app)
	if err != nil {
		return out
	}
	for _, c := range list {
		if info, err := dk.InspectContainer(ctx, c.ID); err == nil {
			out[c.ID] = info.RestartCount
		}
	}
	return out
}

// ---- lifecycle ----

// composeRun runs a project-wide subcommand (start, stop, restart) with the active model.
func (b dockerBackend) composeRun(ctx context.Context, a store.App, log io.Writer, sub string) error {
	d := b.d
	dk, err := d.clientFor(ctx, a)
	if err != nil {
		return err
	}
	rel, ok := d.Store.ActiveRelease(a.Name)
	if !ok {
		return errors.New("a aplicação ainda não foi publicada")
	}
	model := d.composeModel(a.Name, rel.Seq)
	if _, err := os.Stat(model); err != nil {
		return errors.New("o modelo compose desta versão não existe mais; faça um deploy")
	}
	ca := composeArt{Project: composeProject(a.Name), Dir: d.composeDir(a.Name), Model: model, EnvFile: d.composeEnvFile(a.Name)}
	if _, err := os.Stat(ca.EnvFile); err != nil {
		ca.EnvFile = ""
	}
	return dk.ComposeRun(ctx, log, ca.spec(sub))
}

// composeLogs merges the output of every service, each line tagged with the service.
func (b dockerBackend) composeLogs(ctx context.Context, dk *docker.Client, a store.App, lines int) string {
	list, err := b.d.composeContainers(ctx, dk, a.Name)
	if err != nil || len(list) == 0 {
		return "(nenhum contêiner em execução; faça um deploy)\n"
	}
	var sets [][]docker.LogLine
	for _, c := range list {
		ls, err := dk.Logs(ctx, c.ID, docker.LogOpts{Tail: lines, Timestamps: true})
		if err != nil {
			continue
		}
		for i := range ls {
			ls[i].Text = "[" + c.Labels[composeLabelSvc] + "] " + ls[i].Text
		}
		sets = append(sets, ls)
	}
	merged := docker.MergeLogs(sets...)
	if len(merged) > lines {
		merged = merged[len(merged)-lines:]
	}
	var sb strings.Builder
	for _, l := range merged {
		sb.WriteString(l.Format() + "\n")
	}
	return sb.String()
}

// composeRemove takes the project down (containers, networks, anonymous volumes) and sweeps
// whatever compose could not reach, by label.
func (b dockerBackend) composeRemove(ctx context.Context, dk *docker.Client, a store.App) {
	d := b.d
	if rels := d.Store.ListReleases(a.Name, 1); len(rels) > 0 {
		for _, r := range rels {
			model := d.composeModel(a.Name, r.Seq)
			if _, err := os.Stat(model); err == nil {
				ca := composeArt{Project: composeProject(a.Name), Dir: d.composeDir(a.Name), Model: model}
				_ = dk.ComposeDown(ctx, io.Discard, ca.spec(), true)
			}
		}
	}
	if list, err := d.composeContainers(ctx, dk, a.Name); err == nil {
		for _, c := range list {
			_ = dk.StopContainer(ctx, c.ID, 5)
			_ = dk.RemoveContainer(ctx, c.ID, true, true)
		}
	}
	if nets, err := dk.ListNetworks(ctx, map[string][]string{"label": {composeLabelProj + "=" + composeProject(a.Name)}}); err == nil {
		for _, n := range nets {
			_ = dk.RemoveNetwork(ctx, n.Name)
		}
	}
	_ = os.Remove(d.composeEnvFile(a.Name))
}

// retainCompose applies the retention window to compose releases: the pruned ones lose their model
// and the images no remaining model uses.
func (d *Deployer) retainCompose(ctx context.Context, dk *docker.Client, a store.App, log io.Writer) {
	d.sweepCompose(ctx, dk, a, d.Store.PruneReleases(a.Name, d.keepReleases(a)), log)
}

// sweepCompose deletes the model files and the project-file folders of finished-with releases,
// and the images no remaining model uses. A folder stays while a remaining model reads it (a
// rollback release runs its target's model).
func (d *Deployer) sweepCompose(ctx context.Context, dk *docker.Client, a store.App, pruned []store.Release, log io.Writer) {
	if len(pruned) == 0 {
		return
	}
	inUse, filesInUse := map[string]bool{}, map[string]bool{}
	for _, r := range d.Store.ListReleases(a.Name, 500) {
		if r.Status == store.ReleasePruned {
			continue
		}
		for _, img := range d.composeModelImages(a.Name, r.Seq) {
			inUse[img] = true
		}
		for _, f := range d.composeFilesUsed(a.Name, r.Seq) {
			filesInUse[f] = true
		}
	}
	for _, r := range pruned {
		for _, img := range d.composeModelImages(a.Name, r.Seq) {
			if !inUse[img] && strings.HasPrefix(img, "brpanel/"+a.Name+"/") {
				if _, err := dk.RemoveImage(ctx, img, false); err != nil && !docker.IsNotFound(err) && !docker.IsConflict(err) {
					fmt.Fprintf(log, "AVISO: não consegui remover a imagem %s: %v\n", img, err)
				}
			}
		}
		for _, f := range append(d.composeFilesUsed(a.Name, r.Seq), d.composeFiles(a.Name, r.Seq)) {
			if !filesInUse[f] {
				_ = os.RemoveAll(f)
			}
		}
		_ = os.Remove(d.composeModel(a.Name, r.Seq))
		_ = os.Remove(d.composeMeta(a.Name, r.Seq))
	}
}

// composeModelImages reads the image references of a release's model ("" when it is gone).
func (d *Deployer) composeModelImages(app string, seq int) []string {
	raw, err := os.ReadFile(d.composeModel(app, seq))
	if err != nil {
		return nil
	}
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil {
		return nil
	}
	return docker.ModelImages(m)
}

// composeRollbackArt rebuilds the artifact of an earlier release from its model and metadata,
// copying both to the new release. The copy still reads the target's files-<seq>, which
// sweepCompose keeps while any remaining model does.
func (d *Deployer) composeRollbackArt(a store.App, target, rel store.Release) (artifact, error) {
	raw, err := os.ReadFile(d.composeModel(a.Name, target.Seq))
	if err != nil {
		return artifact{}, fmt.Errorf("o modelo da versão v%d não existe mais", target.Seq)
	}
	var res docker.Result
	if meta, err := os.ReadFile(d.composeMeta(a.Name, target.Seq)); err == nil {
		_ = json.Unmarshal(meta, &res)
	}
	if err := json.Unmarshal(raw, &res.Model); err != nil {
		return artifact{}, fmt.Errorf("o modelo da versão v%d está danificado", target.Seq)
	}
	ca := &composeArt{Project: composeProject(a.Name), Dir: d.composeDir(a.Name), Model: d.composeModel(a.Name, rel.Seq),
		EnvFile: d.composeEnvFile(a.Name), Result: res}
	if err := os.WriteFile(ca.Model, raw, 0o600); err != nil {
		return artifact{}, err
	}
	meta, _ := json.Marshal(res)
	if err := os.WriteFile(d.composeMeta(a.Name, rel.Seq), meta, 0o600); err != nil {
		return artifact{}, err
	}
	return artifact{Compose: ca}, nil
}

// checkComposeRollback says whether the target's model and images are still there.
func (d *Deployer) checkComposeRollback(ctx context.Context, dk *docker.Client, a store.App, target store.Release) error {
	imgs := d.composeModelImages(a.Name, target.Seq)
	if len(imgs) == 0 {
		return fmt.Errorf("o modelo da versão v%d não existe mais", target.Seq)
	}
	for _, img := range imgs {
		if _, err := dk.InspectImage(ctx, img); err != nil {
			if docker.IsNotFound(err) {
				return fmt.Errorf("a imagem %s da versão v%d não está mais no servidor", img, target.Seq)
			}
			return err
		}
	}
	return nil
}

// execTarget picks the container a console command runs in: the named service, else the ingress
// service, else the only one.
func (d *Deployer) composeExecTarget(ctx context.Context, dk *docker.Client, a store.App, service string) (string, error) {
	list, err := d.composeContainers(ctx, dk, a.Name)
	if err != nil {
		return "", err
	}
	want := service
	if want == "" {
		want = a.Docker.ComposeService
	}
	var names []string
	var found string
	for _, c := range list {
		svc := c.Labels[composeLabelSvc]
		names = append(names, svc)
		if c.State == "running" && (want == "" && len(list) == 1 || svc == want) {
			found = c.ID
		}
	}
	if found == "" {
		if want == "" && len(list) > 1 {
			return "", fmt.Errorf("informe o serviço (--service): %s", strings.Join(names, ", "))
		}
		return "", fmt.Errorf("o serviço %q não está rodando (serviços: %s)", want, strings.Join(names, ", "))
	}
	return found, nil
}

// reconcileCompose starts a compose project again after its containers vanished (the daemon's own
// state was lost or someone removed them): the active release's model is the source of truth.
func (d *Deployer) reconcileCompose(ctx context.Context, dk *docker.Client, a store.App, rel store.Release) {
	model := d.composeModel(a.Name, rel.Seq)
	if _, err := os.Stat(model); err != nil {
		d.Store.AddEventT(store.TopicCrash, "error", "docker", a.Name, fmt.Sprintf("o modelo compose da versão v%d não existe mais; faça um deploy", rel.Seq))
		return
	}
	ca := composeArt{Project: composeProject(a.Name), Dir: d.composeDir(a.Name), Model: model, EnvFile: d.composeEnvFile(a.Name)}
	if _, err := os.Stat(ca.EnvFile); err != nil {
		ca.EnvFile = ""
	}
	if err := dk.ComposeUp(ctx, io.Discard, ca.spec(), d.Settings().DockerHealthTimeoutN()); err != nil {
		d.Store.AddEventT(store.TopicCrash, "error", "docker", a.Name, "não consegui recriar os serviços compose: "+err.Error())
		return
	}
	d.Store.AddEventT("", "info", "docker", a.Name, fmt.Sprintf("serviços compose da versão v%d recriados", rel.Seq))
}

// composeStable watches every container of the project for the stable window: `up --wait` only
// sees "running" and a service that exits at once under restart: unless-stopped looks running
// between restarts. A service may finish by itself (exit 0, a migration), but not crash or restart.
func (b dockerBackend) composeStable(ctx context.Context, dk *docker.Client, app string, base map[string]int, log io.Writer) error {
	d := b.d
	deadline := time.Now().Add(d.stableFor())
	for {
		list, err := d.composeContainers(ctx, dk, app)
		if err != nil {
			return err
		}
		for _, c := range list {
			info, err := dk.InspectContainer(ctx, c.ID)
			if err != nil {
				continue
			}
			svc := c.Labels[composeLabelSvc]
			switch {
			case info.State.Restarting || info.RestartCount > base[c.ID]:
				return fmt.Errorf("o serviço %s ficou reiniciando em loop (%d reinícios): veja os logs abaixo", svc, info.RestartCount-base[c.ID])
			case !info.State.Running && info.State.ExitCode != 0:
				return fmt.Errorf("o serviço %s parou (código de saída %d%s)", svc, info.State.ExitCode, oomNote(info))
			}
		}
		if !time.Now().Before(deadline) {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(d.gateEvery()):
		}
	}
}

// syncComposeMounts lists the named volumes of the file as the app's storage (kind volume), so the
// Armazenamento tab shows them and the panel backups and restores cover them like any other
// volume. It only adds what is missing: a volume the user removed from the list keeps its folder.
func (d *Deployer) syncComposeMounts(app string, res docker.Result, log io.Writer) {
	have := map[string]bool{}
	for _, m := range d.Store.ListMounts(app) {
		have[m.Name] = true
	}
	for _, v := range res.Volumes {
		if have[v.Name] || validate.MountName(v.Name) != nil || validate.ContainerMount(v.Target) != nil {
			continue
		}
		if _, err := d.Store.AddMount(store.Mount{App: app, Name: v.Name, Kind: store.MountVolume, Target: v.Target}); err != nil {
			fmt.Fprintf(log, "AVISO: não consegui listar o volume %s em Armazenamento: %v\n", v.Key, err)
		}
	}
}
