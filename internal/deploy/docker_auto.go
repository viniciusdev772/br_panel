package deploy

import (
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/viniciusdev772/br_panel/internal/detect"
	"github.com/viniciusdev772/br_panel/internal/store"
)

// generatedDockerfile is the name the auto source writes its Dockerfile to, inside the build
// context (the docker client only accepts Dockerfiles that lie inside it).
const generatedDockerfile = "Dockerfile.brpanel"

// autoReadFiles are the checkout files the generator reads. The repository is hostile and the
// panel reads as root, so none of them may be a symbolic link.
var autoReadFiles = []string{
	"package.json", "pnpm-lock.yaml", "yarn.lock", "bun.lockb", "bun.lock", "package-lock.json", "npm-shrinkwrap.json",
	".yarnrc.yml", ".nvmrc", ".node-version", "go.mod", "go.work", "Cargo.toml", "Cargo.lock", "requirements.txt",
	"pyproject.toml", "Pipfile", ".python-version", "runtime.txt", "Gemfile", "Gemfile.lock", ".ruby-version",
	"composer.json", "composer.lock", "Procfile", "brpanel.json", ".dockerignore",
}

// dockerOptions are the generator options of an app.
func (d *Deployer) dockerOptions(a store.App) detect.DockerfileOptions {
	return detect.DockerfileOptions{BaseImagePrefix: d.Settings().DockerImagePrefix, Port: a.Docker.ContainerPort,
		Build: a.BuildCmd, Start: a.StartCmd}
}

// autoInputs generates the Dockerfile of an app of the auto source and returns the build context
// and the file. With a RootDir the context is the whole repository (workspaces build from their
// lockfile) and the generated WORKDIR is the app's folder.
func (b dockerBackend) autoInputs(rc *runCtx) (ctxDir, dockerfile string, err error) {
	d, a, log := b.d, rc.app, rc.log
	ctxDir = rc.proj
	if a.RootDir != "" {
		ctxDir = rc.src
	}
	if err := checkAutoFiles(rc.src, rc.proj); err != nil {
		return "", "", err
	}
	plan, err := detect.PlanDockerfile(rc.proj, a.RootDir, d.dockerOptions(a))
	if err != nil {
		return "", "", err
	}
	fmt.Fprintf(log, "Dockerfile gerado para: %s (porta %d)\n", plan.Kind, plan.Port)
	for _, n := range plan.Notes {
		fmt.Fprintf(log, "  nota: %s\n", n)
	}
	dockerfile = filepath.Join(ctxDir, generatedDockerfile)
	files := map[string]string{dockerfile: plan.Dockerfile}
	if !detect.HasDockerignore(ctxDir) {
		files[dockerfile+".dockerignore"] = plan.Ignore
	}
	for p, body := range files {
		_ = os.Remove(p) // a link planted by the repository is removed, never followed
		f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if err != nil {
			return "", "", fmt.Errorf("gravar o Dockerfile gerado: %w", err)
		}
		_, werr := io.WriteString(f, body)
		if cerr := f.Close(); werr == nil {
			werr = cerr
		}
		if werr != nil {
			return "", "", fmt.Errorf("gravar o Dockerfile gerado: %w", werr)
		}
	}
	return ctxDir, dockerfile, nil
}

// autoConfigureDocker is autoConfigure for the auto source. The commands of the generated
// Dockerfile are derived at every build (a changed lockfile or framework is followed), so only the
// kind and the container port are saved back: a saved command would turn into an override.
func (d *Deployer) autoConfigureDocker(a store.App, src string, log io.Writer) (store.App, error) {
	if err := checkAutoFiles(src, d.ProjectDir(a)); err != nil {
		return a, err
	}
	plan, err := detect.PlanDockerfile(d.ProjectDir(a), a.RootDir, d.dockerOptions(a))
	if err != nil {
		return a, err
	}
	fmt.Fprintf(log, "detectado: %s\n", plan.Kind)
	for _, n := range plan.Notes {
		fmt.Fprintf(log, "  nota: %s\n", n)
	}
	changed := false
	if a.Docker.ContainerPort == 0 && plan.Port > 0 {
		a.Docker.ContainerPort = plan.Port
		changed = true
		fmt.Fprintf(log, "  porta no contêiner: %d\n", plan.Port)
	}
	if changed {
		if err := d.Store.UpdateConfig(a); err != nil {
			return a, err
		}
	}
	d.Store.SetKind(a.Name, plan.Kind)
	a.Kind = plan.Kind
	return a, nil
}

// checkAutoFiles refuses a checkout whose files the generator reads are symbolic links.
func checkAutoFiles(src, proj string) error {
	for _, f := range autoReadFiles {
		for _, base := range []string{proj, src} {
			if err := noSymlinks(src, filepath.Join(base, f)); err != nil {
				return fmt.Errorf("build: %w", err)
			}
		}
	}
	return nil
}
