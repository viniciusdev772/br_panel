package node

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// The docker CLI on another server (docs/adr/0010, 0008). Building an image (`docker buildx
// build`) and running compose need the CLI and, above all, the checkout, which lives on the
// server the app runs on: the agent runs them there. Each request is typed: the agent builds the
// argv itself, from fields it validates, so the panel never sends a command line.
const (
	// PathDockerPrepare readies the build context of an app (inline or generated Dockerfile, the
	// checks on a hostile checkout) and answers where it is.
	PathDockerPrepare = "/v1/docker/prepare"
	// PathDockerBuild runs `docker buildx build` and streams its output (like PathExec).
	PathDockerBuild = "/v1/docker/build"
	// PathDockerCompose runs one `docker compose` subcommand and streams its output.
	PathDockerCompose = "/v1/docker/compose"
	// PathDockerComposeOut runs `compose config` or `compose ps` and answers what they print.
	PathDockerComposeOut = "/v1/docker/compose/out"
	// PathDockerVersion answers the version of the compose or buildx plugin.
	PathDockerVersion = "/v1/docker/version"
	// PathDockerInstall installs Docker Engine (apt, Docker's own repository) and streams the log.
	PathDockerInstall = "/v1/docker/install"
	// PathDockerImageExport streams a brpanel/<app>:rN image tarball from the agent's Docker daemon.
	PathDockerImageExport = "/v1/docker/image/export"
	// PathDockerImageImport streams a brpanel/<app>:rN image tarball into the agent's Docker daemon.
	PathDockerImageImport = "/v1/docker/image/import"
)

// MaxImageBytes caps a single image transfer (export or import) at 32 GiB.
const MaxImageBytes int64 = 32 << 30

// DockerImageExportReq is the body of PathDockerImageExport.
type DockerImageExportReq struct {
	Ref string `json:"ref"`
}

// DockerPrepareReq is the body of PathDockerPrepare. Every path is on the agent's server.
type DockerPrepareReq struct {
	// Source is "dockerfile" or "auto".
	Source string `json:"source"`
	AppDir string `json:"app_dir"` // <data>/apps/<app>
	Src    string `json:"src"`     // the checkout
	Proj   string `json:"proj"`    // the app's folder in the checkout (Src, or below it in a monorepo)
	Root   string `json:"root,omitempty"`
	// Context and Dockerfile are relative to Proj (source dockerfile); Inline replaces both.
	Context    string `json:"context,omitempty"`
	Dockerfile string `json:"dockerfile,omitempty"`
	Inline     string `json:"inline,omitempty"`
	// The generator options (source auto).
	BaseImagePrefix string `json:"base_image_prefix,omitempty"`
	Port            int    `json:"port,omitempty"`
	Build           string `json:"build,omitempty"`
	Start           string `json:"start,omitempty"`
}

// DockerPrepareReply is the answer of PathDockerPrepare.
type DockerPrepareReply struct {
	Err        string   `json:"err,omitempty"`
	Dir        string   `json:"dir,omitempty"`        // the build context
	Dockerfile string   `json:"dockerfile,omitempty"` // absolute path
	Froms      []string `json:"froms,omitempty"`      // the base images the Dockerfile names
	// What the generator detected (source auto).
	Kind  string   `json:"kind,omitempty"`
	Port  int      `json:"port,omitempty"`
	Notes []string `json:"notes,omitempty"`
}

// RegistryAuth is a registry credential for one build or pull. It lives on the agent's disk only
// inside a throw-away DOCKER_CONFIG, for the length of the command.
type RegistryAuth struct {
	Server        string `json:"server"`
	Username      string `json:"username,omitempty"`
	Password      string `json:"password,omitempty"`
	IdentityToken string `json:"identity_token,omitempty"`
}

// DockerBuildReq is the body of PathDockerBuild: docker.BuildSpec on the wire. SecretEnv values
// become environment variables of the CLI (`--secret id=N,env=N`); they are never in argv.
type DockerBuildReq struct {
	Dir        string            `json:"dir"`
	Dockerfile string            `json:"dockerfile"`
	Tag        string            `json:"tag"`
	Target     string            `json:"target,omitempty"`
	Platform   string            `json:"platform,omitempty"`
	Args       [][2]string       `json:"args,omitempty"`
	SecretEnv  [][2]string       `json:"secret_env,omitempty"`
	Labels     map[string]string `json:"labels,omitempty"`
	Pull       bool              `json:"pull,omitempty"`
	NoCache    bool              `json:"no_cache,omitempty"`
	Auth       *RegistryAuth     `json:"auth,omitempty"`
}

// DockerComposeReq is the body of the compose routes: docker.ComposeSpec on the wire. Op is only
// read by PathDockerComposeOut ("config" or "ps").
type DockerComposeReq struct {
	Project string        `json:"project"`
	Dir     string        `json:"dir"`
	EnvFile string        `json:"env_file,omitempty"`
	Files   []string      `json:"files"`
	Args    []string      `json:"args,omitempty"`
	Auth    *RegistryAuth `json:"auth,omitempty"`
	Op      string        `json:"op,omitempty"`
}

// DockerComposeReply is the answer of PathDockerComposeOut: the standard output, and the rest.
type DockerComposeReply struct {
	Out string `json:"out,omitempty"`
	Log string `json:"log,omitempty"`
	Err string `json:"err,omitempty"`
}

// DockerVersionReq asks for the version of "compose" or "buildx".
type DockerVersionReq struct {
	What string `json:"what"`
}

// DockerCLI is implemented by a Node whose agent runs the docker CLI (Remote). It is separate
// from Node so that fakes keep compiling.
type DockerCLI interface {
	DockerPrepare(ctx context.Context, req DockerPrepareReq) (DockerPrepareReply, error)
	DockerBuild(ctx context.Context, req DockerBuildReq, out io.Writer) error
	DockerCompose(ctx context.Context, req DockerComposeReq, out io.Writer) error
	DockerComposeOut(ctx context.Context, req DockerComposeReq, log io.Writer) ([]byte, error)
	DockerVersion(ctx context.Context, what string) (string, error)
	DockerInstall(ctx context.Context, out io.Writer) error
}

// stream posts in to path and copies the answer to out until the agent says the command ended
// (the ExecErrTrailer trailer carries its error). Cancelling ctx closes the stream and the agent
// kills the command.
func (r *Remote) stream(ctx context.Context, path string, in any, out io.Writer) error {
	body, err := json.Marshal(in)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://agent"+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := r.hc.Do(req)
	if err != nil {
		return fmt.Errorf("%w (%s): %v", ErrUnreachable, r.name, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
		return fmt.Errorf("servidor %s recusou: %s", r.name, strings.TrimSpace(string(msg)))
	}
	if _, err := io.Copy(out, resp.Body); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("%w (%s): a conexão caiu durante o comando: %v", ErrUnreachable, r.name, err)
	}
	switch msg := resp.Trailer.Get(ExecErrTrailer); msg {
	case ExecOK:
		return nil
	case "":
		return fmt.Errorf("%w (%s): o comando terminou sem resposta do agente", ErrUnreachable, r.name)
	default:
		return errors.New(msg)
	}
}

// DockerPrepare implements DockerCLI.
func (r *Remote) DockerPrepare(ctx context.Context, req DockerPrepareReq) (DockerPrepareReply, error) {
	var rep DockerPrepareReply
	if err := r.call(ctx, PathDockerPrepare, req, &rep); err != nil {
		return rep, err
	}
	if rep.Err != "" {
		return rep, errors.New(rep.Err)
	}
	return rep, nil
}

// DockerBuild implements DockerCLI.
func (r *Remote) DockerBuild(ctx context.Context, req DockerBuildReq, out io.Writer) error {
	return r.stream(ctx, PathDockerBuild, req, out)
}

// DockerCompose implements DockerCLI.
func (r *Remote) DockerCompose(ctx context.Context, req DockerComposeReq, out io.Writer) error {
	return r.stream(ctx, PathDockerCompose, req, out)
}

// DockerComposeOut implements DockerCLI: the standard output is returned, the rest goes to log.
func (r *Remote) DockerComposeOut(ctx context.Context, req DockerComposeReq, log io.Writer) ([]byte, error) {
	var rep DockerComposeReply
	if err := r.call(ctx, PathDockerComposeOut, req, &rep); err != nil {
		return nil, err
	}
	if log != nil && rep.Log != "" {
		_, _ = io.WriteString(log, rep.Log)
	}
	if rep.Err != "" {
		return nil, errors.New(rep.Err)
	}
	return []byte(rep.Out), nil
}

// DockerVersion implements DockerCLI.
func (r *Remote) DockerVersion(ctx context.Context, what string) (string, error) {
	var rep Reply
	if err := r.call(ctx, PathDockerVersion, DockerVersionReq{What: what}, &rep); err != nil {
		return "", err
	}
	return rep.Out, replyErr(rep)
}

// DockerInstall implements DockerCLI: it installs Docker Engine on that server, streaming the log.
func (r *Remote) DockerInstall(ctx context.Context, out io.Writer) error {
	return r.stream(ctx, PathDockerInstall, struct{}{}, out)
}
