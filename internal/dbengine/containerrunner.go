package dbengine

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"

	"github.com/viniciusdev772/br_panel/internal/docker"
)

// containerRunner runs the client programs of an engine inside its container with docker exec.
// Secrets go through Env or Stdin, never through the command line (exec specs are visible to
// `docker inspect` and to /proc in the container).
type containerRunner struct {
	// remote: the daemon is on another server, so no folder is shared with the panel.
	remote bool
	dk     *docker.Client
	id     string // container name
}

// exec runs one command and returns its exit code. A command that cannot start is an error.
func (c containerRunner) exec(ctx context.Context, env []string, stdin io.Reader, stdout, stderr io.Writer, name string, args ...string) (int, error) {
	res, err := c.dk.Exec(ctx, c.id, docker.ExecSpec{Cmd: append([]string{name}, args...), Env: env, Stdin: stdin}, stdout, stderr)
	if err != nil {
		return 0, err
	}
	return res.ExitCode, nil
}

// out returns the trimmed stdout; stderr is part of the error, like runner.out on the host.
func (c containerRunner) out(ctx context.Context, env []string, stdin io.Reader, name string, args ...string) (string, error) {
	var stdout, stderr bytes.Buffer
	code, err := c.exec(ctx, env, stdin, &stdout, &stderr, name, args...)
	if err != nil {
		return "", err
	}
	if code != 0 {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = fmt.Sprintf("%s terminou com código %d", filepath.Base(name), code)
		}
		return "", errors.New(msg)
	}
	return strings.TrimSpace(stdout.String()), nil
}

// run streams the output of the command to log.
func (c containerRunner) run(ctx context.Context, log io.Writer, env []string, name string, args ...string) error {
	code, err := c.exec(ctx, env, nil, log, log, name, args...)
	if err != nil {
		return fmt.Errorf("%s: %w", filepath.Base(name), err)
	}
	if code != 0 {
		return fmt.Errorf("%s: terminou com código %d", filepath.Base(name), code)
	}
	return nil
}

// put writes data (0600) at path inside the container: the content goes on stdin of the exec,
// never in argv. A container of another server shares no folder with the panel, so this is how it
// gets the files its clients read.
func (c containerRunner) put(ctx context.Context, path string, data []byte) error {
	_, err := c.out(ctx, nil, bytes.NewReader(data), "sh", "-c", `umask 077; cat > "$1"`, "sh", path)
	return err
}
