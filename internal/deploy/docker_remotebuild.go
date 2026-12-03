package deploy

import (
	"context"
	"fmt"
	"io"

	"github.com/viniciusdev772/br_panel/internal/docker"
	"github.com/viniciusdev772/br_panel/internal/node"
)

// remoteCLI is docker.RemoteCLI over the agent of another server: it turns the client's specs
// into the typed requests of node/dockercli.go. Secrets (build secrets, registry credentials)
// travel in the body of the request through the encrypted tunnel, and nowhere else.
type remoteCLI struct{ n node.DockerCLI }

func authReq(a *docker.Auth) *node.RegistryAuth {
	if a == nil {
		return nil
	}
	return &node.RegistryAuth{Server: a.Server, Username: a.Username, Password: a.Password, IdentityToken: a.IdentityToken}
}

func (r remoteCLI) Build(ctx context.Context, log io.Writer, s docker.BuildSpec) error {
	return r.n.DockerBuild(ctx, node.DockerBuildReq{
		Dir: s.Dir, Dockerfile: s.Dockerfile, Tag: s.Tag, Target: s.Target, Platform: s.Platform,
		Args: s.Args, SecretEnv: s.SecretEnv, Labels: s.Labels, Pull: s.Pull, NoCache: s.NoCache, Auth: authReq(s.Auth),
	}, log)
}

func composeReq(s docker.ComposeSpec, op string) node.DockerComposeReq {
	return node.DockerComposeReq{Project: s.Project, Dir: s.Dir, EnvFile: s.EnvFile, Files: s.Files, Args: s.Args, Auth: authReq(s.Auth), Op: op}
}

func (r remoteCLI) Compose(ctx context.Context, log io.Writer, s docker.ComposeSpec) error {
	return r.n.DockerCompose(ctx, composeReq(s, ""), log)
}

func (r remoteCLI) ComposeOut(ctx context.Context, log io.Writer, s docker.ComposeSpec, op string) ([]byte, error) {
	return r.n.DockerComposeOut(ctx, composeReq(s, op), log)
}

func (r remoteCLI) Version(ctx context.Context, what string) (string, error) {
	return r.n.DockerVersion(ctx, what)
}

// buildIn is where the build of an app runs: the context folder, the Dockerfile (paths on the
// app's server) and the base images the Dockerfile names.
type buildIn struct {
	dir, dockerfile string
	froms           []string
}

// inputs readies the build context of an app of the dockerfile or auto source, on its own server.
func (b dockerBackend) inputs(ctx context.Context, rc *runCtx) (buildIn, error) {
	if rc.app.Remote() {
		return b.remoteInputs(ctx, rc)
	}
	dir, file, err := b.buildInputs(rc)
	if err != nil {
		return buildIn{}, err
	}
	return buildIn{dir: dir, dockerfile: file, froms: fromImages(file)}, nil
}

// remoteInputs asks the agent to check the hostile checkout and prepare the context: the same
// rules as buildInputs/autoInputs, run where the files are. What the generator detected is saved
// back to the app, like autoConfigureDocker does for a local one.
func (b dockerBackend) remoteInputs(ctx context.Context, rc *runCtx) (buildIn, error) {
	d, a, log := b.d, rc.app, rc.log
	sp := a.Docker
	cli, ok := d.serverFor(a).(node.DockerCLI)
	if !ok {
		return buildIn{}, fmt.Errorf("o agente do servidor %s não sabe construir imagens: atualize-o", a.Node)
	}
	req := node.DockerPrepareReq{
		Source: sp.Source, AppDir: d.Paths.AppDir(a.Name), Src: d.Paths.SrcDir(a.Name), Proj: d.ProjectDir(a), Root: a.RootDir,
		Context: sp.Context, Dockerfile: sp.Dockerfile, Inline: sp.DockerfileInline,
	}
	if sp.Source == "auto" {
		o := d.dockerOptions(a)
		req.BaseImagePrefix, req.Port, req.Build, req.Start = o.BaseImagePrefix, o.Port, o.Build, o.Start
	}
	rep, err := cli.DockerPrepare(ctx, req)
	if err != nil {
		return buildIn{}, fmt.Errorf("build no servidor %s: %w", a.Node, err)
	}
	if sp.Source == "auto" && sp.DockerfileInline == "" {
		fmt.Fprintf(log, "Dockerfile gerado para: %s (porta %d)\n", rep.Kind, rep.Port)
		for _, n := range rep.Notes {
			fmt.Fprintf(log, "  nota: %s\n", n)
		}
		if a.Docker.ContainerPort == 0 && rep.Port > 0 {
			a.Docker.ContainerPort = rep.Port
			rc.app = a
			fmt.Fprintf(log, "  porta no contêiner: %d\n", rep.Port)
			if err := d.Store.UpdateConfig(a); err != nil {
				return buildIn{}, err
			}
		}
		d.Store.SetKind(a.Name, rep.Kind)
	}
	return buildIn{dir: rep.Dir, dockerfile: rep.Dockerfile, froms: rep.Froms}, nil
}
