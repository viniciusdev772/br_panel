package docker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/viniciusdev772/br_panel/internal/execx"
)

// ComposeSpec is one `docker compose` invocation for a panel app.
type ComposeSpec struct {
	// Project is the compose project name (brp-<app>); it prefixes container names and labels.
	Project string
	// Dir is the project directory (relative paths in the files resolve against it) and the cwd.
	Dir string
	// EnvFile replaces the repository's own .env (interpolation source). Absolute path.
	EnvFile string
	// Files are the compose files (absolute paths), in merge order.
	Files []string
	// Args is the subcommand and its flags: {"up","-d","--remove-orphans","--wait"}.
	Args []string
	// Auth is the credential for pulls and builds (nil = none).
	Auth *Auth
}

var composeProjectRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,62}$`)

func (s ComposeSpec) validate() error {
	if !composeProjectRe.MatchString(s.Project) {
		return fmt.Errorf("nome de projeto do Compose inválido: %q", s.Project)
	}
	if !filepath.IsAbs(s.Dir) {
		return errors.New("o diretório do projeto do Compose deve ser absoluto")
	}
	if s.EnvFile != "" && !filepath.IsAbs(s.EnvFile) {
		return errors.New("o arquivo de ambiente do compose deve ser absoluto")
	}
	for _, f := range s.Files {
		if !filepath.IsAbs(f) || strings.HasPrefix(f, "-") {
			return fmt.Errorf("arquivo compose inválido: %q", f)
		}
	}
	return s.validateArgs()
}

// Validate reports whether the spec is acceptable (project name, absolute paths, a known
// subcommand with allowlisted flags): the agent of another server asks it before it answers.
func (s ComposeSpec) Validate() error { return s.validate() }

// composeSubcommands are the subcommands the panel runs; anything else is refused.
var composeSubcommands = map[string]bool{
	"up": true, "down": true, "stop": true, "start": true, "restart": true, "ps": true, "logs": true,
	"pull": true, "build": true, "config": true, "rm": true, "kill": true,
}

// composeFlags are the subcommand flags callers may pass. Flags that point compose at other
// files or hosts (-f/--file, --env-file, --project-directory, -p/--project-name, --context,
// -H/--host, --profile, ...) are absent on purpose: the spec fields set those. "-f" is
// accepted separately because it means --follow for logs only.
var composeFlags = map[string]bool{
	"-d": true, "--detach": true, "--remove-orphans": true, "--wait": true, "--wait-timeout": true,
	"--build": true, "--no-build": true, "--pull": true, "--force-recreate": true, "--no-recreate": true,
	"--no-deps": true, "--tail": true, "--since": true, "--until": true, "-t": true, "--timeout": true,
	"--timestamps": true, "--no-log-prefix": true, "--volumes": true, "-v": true, "--rmi": true,
	"--format": true, "--no-env-resolution": true, "--quiet": true, "-q": true, "--all": true,
	"-a": true, "--no-cache": true, "--status": true, "--services": true, "--ignore-pull-failures": true,
	"--quiet-pull": true, "--include-deps": true, "--force": true, "-s": true, "--signal": true,
	"--ignore-buildable": true, "--no-color": true,
}

// composeWordRe fits service names and the values of the flags above ("100", "json", "5m").
var composeWordRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:-]{0,127}$`)

// validateArgs checks the subcommand and its arguments: a known subcommand first, then only
// allowlisted flags and plain words (service names, flag values), so a service name from user
// input can never become a flag such as --file.
func (s ComposeSpec) validateArgs() error {
	if len(s.Args) == 0 {
		return errors.New("compose sem subcomando")
	}
	sub := s.Args[0]
	if !composeSubcommands[sub] {
		return fmt.Errorf("subcomando compose não permitido: %q", sub)
	}
	rest := false // after "--" everything is a plain word
	for _, a := range s.Args[1:] {
		if a == "" || strings.ContainsRune(a, 0) {
			return errors.New("argumento compose vazio ou inválido")
		}
		switch {
		case rest || !strings.HasPrefix(a, "-"):
			if !composeWordRe.MatchString(a) {
				return fmt.Errorf("argumento compose inválido: %q", a)
			}
		case a == "--":
			rest = true
		default:
			name, _, _ := strings.Cut(a, "=")
			if composeFlags[name] || (sub == "logs" && (name == "-f" || name == "--follow")) {
				continue
			}
			return fmt.Errorf("opção compose não permitida: %q", name)
		}
	}
	return nil
}

func (s ComposeSpec) argv(progress bool) []string {
	a := []string{"compose"}
	if progress {
		a = append(a, "--progress", "plain")
	}
	a = append(a, "-p", s.Project, "--project-directory", s.Dir)
	if s.EnvFile != "" {
		a = append(a, "--env-file", s.EnvFile)
	}
	for _, f := range s.Files {
		a = append(a, "-f", f)
	}
	return append(a, s.Args...)
}

// ComposeRun runs one compose command with output going to log. The child's environment is a
// whitelist (no COMPOSE_* of the panel's own environment) and the project's .env is replaced by
// spec.EnvFile.
func (c *Client) ComposeRun(ctx context.Context, log io.Writer, spec ComposeSpec) error {
	if err := spec.validate(); err != nil {
		return err
	}
	if c.Remote() {
		r := c.remoteCLI()
		if r == nil {
			return ErrRemoteCLI
		}
		return r.Compose(ctx, log, spec)
	}
	cfgDir, cleanup, err := c.tempConfig(spec.Auth)
	if err != nil {
		return err
	}
	defer cleanup()
	return execx.RunOpts(ctx, log, execx.Opts{Dir: spec.Dir, Env: c.cliEnv(cfgDir)}, c.binary(), spec.argv(true)...)
}

// ComposeConfig returns the resolved model (`config --format json`: interpolated, merged, with
// extends applied) of the spec's files as generic JSON, for the sanitizer. Numbers decode as
// float64. stderr (warnings, errors) goes to log. `--no-env-resolution` keeps values of
// `environment:` entries that come from the process out of the model.
func (c *Client) ComposeConfig(ctx context.Context, log io.Writer, spec ComposeSpec) (map[string]any, error) {
	spec.Args = []string{"config", "--format", "json", "--no-env-resolution"}
	if err := spec.validate(); err != nil {
		return nil, err
	}
	var out bytes.Buffer
	if c.Remote() {
		r := c.remoteCLI()
		if r == nil {
			return nil, ErrRemoteCLI
		}
		b, err := r.ComposeOut(ctx, log, spec, "config")
		if err != nil {
			return nil, err
		}
		out.Write(b)
	} else {
		cfgDir, cleanup, err := c.tempConfig(nil)
		if err != nil {
			return nil, err
		}
		defer cleanup()
		if err := execx.RunOpts(ctx, log, execx.Opts{Dir: spec.Dir, Env: c.cliEnv(cfgDir), Capture: &out}, c.binary(), spec.argv(false)...); err != nil {
			return nil, err
		}
	}
	var model map[string]any
	if err := json.Unmarshal(out.Bytes(), &model); err != nil {
		return nil, fmt.Errorf("saída inválida de `docker compose config`: %w", err)
	}
	return model, nil
}

// ComposeVersion returns `docker compose version --short` ("5.7.1", "2.24.6").
func (c *Client) ComposeVersion(ctx context.Context) (string, error) {
	if c.Remote() {
		r := c.remoteCLI()
		if r == nil {
			return "", ErrRemoteCLI
		}
		v, err := r.Version(ctx, "compose")
		return strings.TrimPrefix(v, "v"), err
	}
	v, err := c.cliOutput(ctx, "compose", "version", "--short")
	if err != nil {
		return "", err
	}
	return strings.TrimPrefix(v, "v"), nil
}

// BuildxVersion returns the first line of `docker buildx version` ("" and an error when absent).
func (c *Client) BuildxVersion(ctx context.Context) (string, error) {
	if c.Remote() {
		r := c.remoteCLI()
		if r == nil {
			return "", ErrRemoteCLI
		}
		return r.Version(ctx, "buildx")
	}
	v, err := c.cliOutput(ctx, "buildx", "version")
	if err != nil {
		return "", err
	}
	line, _, _ := strings.Cut(v, "\n")
	return line, nil
}

// VersionAtLeast compares dotted numeric versions ("2.24.6" >= "2.24"); a non-numeric tail such
// as "-rc1" or "+dev" is ignored.
func VersionAtLeast(v, min string) bool {
	a, b := versionParts(v), versionParts(min)
	for i := 0; i < len(a) || i < len(b); i++ {
		var x, y int
		if i < len(a) {
			x = a[i]
		}
		if i < len(b) {
			y = b[i]
		}
		if x != y {
			return x > y
		}
	}
	return true
}

func versionParts(v string) []int {
	v = strings.TrimPrefix(strings.TrimSpace(v), "v")
	if i := strings.IndexAny(v, "-+ "); i >= 0 {
		v = v[:i]
	}
	var out []int
	for _, p := range strings.Split(v, ".") {
		n, err := strconv.Atoi(p)
		if err != nil {
			break
		}
		out = append(out, n)
	}
	return out
}

// ComposeUp starts (or updates) the project from the spec's files and waits until every service
// is running (and healthy when it has a healthcheck) for at most waitSeconds. Services whose
// definition did not change are left alone, so a redeploy only recreates what changed.
func (c *Client) ComposeUp(ctx context.Context, log io.Writer, spec ComposeSpec, waitSeconds int) error {
	spec.Args = []string{"up", "-d", "--remove-orphans", "--no-build", "--pull", "never", "--wait", "--wait-timeout", strconv.Itoa(max(waitSeconds, 1))}
	return c.ComposeRun(ctx, log, spec)
}

// ComposeDown removes the project's containers and networks; volumes (anonymous ones, the named
// ones are folders of the panel) go too when volumes is true.
func (c *Client) ComposeDown(ctx context.Context, log io.Writer, spec ComposeSpec, volumes bool) error {
	spec.Args = []string{"down", "--remove-orphans", "--timeout", "20"}
	if volumes {
		spec.Args = append(spec.Args, "--volumes")
	}
	return c.ComposeRun(ctx, log, spec)
}

// ComposePSEntry is one row of `docker compose ps`.
type ComposePSEntry struct {
	Name     string `json:"Name"`
	Service  string `json:"Service"`
	State    string `json:"State"`
	Health   string `json:"Health"`
	ExitCode int    `json:"ExitCode"`
}

// ComposePS lists the project's containers, stopped ones included.
func (c *Client) ComposePS(ctx context.Context, log io.Writer, spec ComposeSpec) ([]ComposePSEntry, error) {
	spec.Args = []string{"ps", "--all", "--format", "json"}
	if err := spec.validate(); err != nil {
		return nil, err
	}
	if c.Remote() {
		r := c.remoteCLI()
		if r == nil {
			return nil, ErrRemoteCLI
		}
		b, err := r.ComposeOut(ctx, log, spec, "ps")
		if err != nil {
			return nil, err
		}
		return parseComposePS(b)
	}
	cfgDir, cleanup, err := c.tempConfig(nil)
	if err != nil {
		return nil, err
	}
	defer cleanup()
	var out bytes.Buffer
	if err := execx.RunOpts(ctx, log, execx.Opts{Dir: spec.Dir, Env: c.cliEnv(cfgDir), Capture: &out}, c.binary(), spec.argv(false)...); err != nil {
		return nil, err
	}
	return parseComposePS(out.Bytes())
}

// ComposeLogs writes the last lines of every service to log (used to explain a failed start).
func (c *Client) ComposeLogs(ctx context.Context, log io.Writer, spec ComposeSpec, tail int) error {
	spec.Args = []string{"logs", "--no-color", "--tail", strconv.Itoa(max(tail, 1))}
	return c.ComposeRun(ctx, log, spec)
}
