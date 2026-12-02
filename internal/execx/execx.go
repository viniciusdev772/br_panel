// Package execx runs host commands (systemctl, nginx, certbot) and logs their output.
package execx

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
)

// Run executes name with args as the current user, echoing the command line and
// its combined output to log. Arguments are never interpreted by a shell.
func Run(ctx context.Context, log io.Writer, name string, args ...string) error {
	fmt.Fprintf(log, "$ %s %s\n", name, strings.Join(args, " "))
	c := exec.CommandContext(ctx, name, args...)
	c.Env, c.Stdout, c.Stderr = os.Environ(), log, log
	return c.Run()
}

// Opts tunes RunOpts. The zero value behaves like Run.
type Opts struct {
	// Dir is the working directory ("" = the panel's own).
	Dir string
	// Env is the complete environment of the child. nil inherits the panel's; a non-nil slice
	// (even empty) is used as is, so callers that must not leak variables (docker builds) pass a
	// whitelist instead of filtering os.Environ().
	Env []string
	// Stdin is fed to the child; nil means no input. Secrets go here, never in argv.
	Stdin io.Reader
	// Capture, when set, receives the child's standard output instead of the log (JSON read by
	// the caller, a value that must not be echoed). Standard error still goes to the log.
	Capture *bytes.Buffer
}

// RunOpts is Run with a working directory, an explicit environment, standard input and
// captured output. The command line is echoed to log like Run does; argv must hold no secrets.
func RunOpts(ctx context.Context, log io.Writer, o Opts, name string, args ...string) error {
	fmt.Fprintf(log, "$ %s %s\n", name, strings.Join(args, " "))
	c := exec.CommandContext(ctx, name, args...)
	c.Dir, c.Stdin, c.Stdout, c.Stderr = o.Dir, o.Stdin, log, log
	if o.Env != nil {
		c.Env = o.Env
	} else {
		c.Env = os.Environ()
	}
	if o.Capture != nil {
		c.Stdout = o.Capture
	}
	return c.Run()
}
