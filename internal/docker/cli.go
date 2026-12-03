package docker

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// The CLI is used only where the Engine API has no equivalent (buildx, compose). Every child runs
// with a whitelisted environment: whatever DOCKER_*, COMPOSE_* or BUILDX_* variable the panel
// inherited (a DOCKER_HOST pointing elsewhere, a COMPOSE_FILE, a DOCKER_CONFIG with other
// registries) must not steer it, and secrets reach it only through that environment, never argv.

func (c *Client) binary() string {
	if c.bin != "" {
		return c.bin
	}
	return "docker"
}

// tmpParent is where throw-away config dirs live: <data>/tmp (0700) or the system temp dir.
func (c *Client) tmpParent() (string, error) {
	if c.dataDir == "" {
		return os.TempDir(), nil
	}
	p := filepath.Join(c.dataDir, "tmp")
	if err := os.MkdirAll(p, 0o700); err != nil {
		return "", err
	}
	return p, nil
}

// tempConfig creates a DOCKER_CONFIG directory holding only the selected registry's credential
// (nothing at all when auth is nil) and returns its path with a cleanup function. The credential
// exists on disk only for the duration of the command.
func (c *Client) tempConfig(auth *Auth) (dir string, cleanup func(), err error) {
	if err := c.needLocalCLI(); err != nil {
		return "", nil, err
	}
	parent, err := c.tmpParent()
	if err != nil {
		return "", nil, err
	}
	dir, err = os.MkdirTemp(parent, "dockercfg-")
	if err != nil {
		return "", nil, err
	}
	cleanup = func() { _ = os.RemoveAll(dir) } // best effort: SweepConfigDirs catches leftovers
	cfg := map[string]any{}
	if auth != nil && auth.Header() != "" {
		cfg["auths"] = map[string]any{auth.ServerAddress(): auth.configAuth()}
	}
	b, _ := json.Marshal(cfg)
	if err := os.WriteFile(filepath.Join(dir, "config.json"), b, 0o600); err != nil {
		cleanup()
		return "", nil, err
	}
	// CLI plugins installed per user live under the config dir; keep them reachable.
	if home, err := os.UserHomeDir(); err == nil {
		plugins := filepath.Join(home, ".docker", "cli-plugins")
		if fi, err := os.Stat(plugins); err == nil && fi.IsDir() {
			_ = os.Symlink(plugins, filepath.Join(dir, "cli-plugins")) // missing plugins show up as a clear CLI error
		}
	}
	return dir, cleanup, nil
}

// SweepConfigDirs removes leftover throw-away config dirs (a crash between create and cleanup);
// call it at panel start.
func SweepConfigDirs(dataDir string) {
	ms, _ := filepath.Glob(filepath.Join(dataDir, "tmp", "dockercfg-*"))
	for _, m := range ms {
		_ = os.RemoveAll(m)
	}
}

// reservedEnv are names a secret or build variable must not take: they steer the CLI itself.
// The comparison ignores case because Go and the build tools read lowercase proxy variables
// (http_proxy, no_proxy, ...) just as they read the uppercase ones.
func reservedEnv(name string) bool {
	name = strings.ToUpper(name)
	switch name {
	case "PATH", "HOME", "USER", "LOGNAME", "SHELL", "IFS", "ENV", "BASH_ENV", "TMPDIR", "TMP", "TEMP",
		"LANG", "TZ", "GODEBUG", "GOFLAGS", "GOMAXPROCS", "GOGC", "GOMEMLIMIT", "GOROOT", "GOPATH", "GOEXPERIMENT",
		"ALL_PROXY", "NO_PROXY", "REQUESTS_CA_BUNDLE", "CURL_CA_BUNDLE", "KUBECONFIG":
		return true
	}
	for _, p := range []string{"DOCKER_", "COMPOSE_", "BUILDX_", "BUILDKIT_", "SSL_", "HTTP_", "HTTPS_",
		"XDG_", "LD_", "LC_", "GIT_"} {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}

// cliEnv builds the whitelisted environment of a CLI child. extra are the secret values.
func (c *Client) cliEnv(configDir string, extra ...string) []string {
	home := c.dataDir
	if home == "" {
		home = configDir
	}
	env := []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + home,
		"DOCKER_HOST=unix://" + c.sock,
		"DOCKER_CONFIG=" + configDir,
		"DOCKER_CLI_HINTS=false",
		"BUILDX_NO_DEFAULT_ATTESTATIONS=1",
	}
	return append(env, extra...)
}

// cliOutput runs the CLI and returns its trimmed stdout (for short answers such as versions).
func (c *Client) cliOutput(ctx context.Context, args ...string) (string, error) {
	dir, cleanup, err := c.tempConfig(nil)
	if err != nil {
		return "", err
	}
	defer cleanup()
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, c.binary(), args...)
	cmd.Env = c.cliEnv(dir)
	out, err := cmd.Output()
	if err != nil {
		var ee *exec.ExitError
		if asExit(err, &ee) && len(ee.Stderr) > 0 {
			return "", fmt.Errorf("docker %s: %s", strings.Join(args, " "), strings.TrimSpace(string(ee.Stderr)))
		}
		return "", fmt.Errorf("docker %s: %w", strings.Join(args, " "), err)
	}
	return strings.TrimSpace(string(out)), nil
}

func asExit(err error, target **exec.ExitError) bool {
	ee, ok := err.(*exec.ExitError)
	if ok {
		*target = ee
	}
	return ok
}
