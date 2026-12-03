// Package node is the machine an app or a database runs on (docs/adr/0010). Deploy, databases and
// monitoring go through a Node instead of calling systemctl, the file system or 127.0.0.1 directly,
// so the same code drives this server (Local) and, through the agent, any other one.
//
// The interface is typed (systemctl, journal, files, "is the port open") rather than a generic shell:
// it is what the agent exposes, and a narrow surface is easier to secure and to fake in tests.
package node

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"time"

	"github.com/viniciusdev772/br_panel/internal/detect"
	"github.com/viniciusdev772/br_panel/internal/sysinfo"
	"github.com/viniciusdev772/br_panel/internal/systemd"
)

// LocalName is the name of the server the panel itself runs on ("Este servidor" on screen).
const LocalName = "local"

// ErrUnreachable means the node did not answer: its state is unknown, never "stopped".
var ErrUnreachable = errors.New("servidor sem contato")

// Node is one server. Paths are absolute paths on that server.
type Node interface {
	// Name identifies the server: LocalName or the name given when it joined.
	Name() string

	// Systemctl runs systemctl with args, echoing the command and its output to log.
	Systemctl(ctx context.Context, log io.Writer, args ...string) error
	// Ctl runs systemctl with args and returns its combined output (the error text on failure).
	Ctl(args ...string) (string, error)
	// UnitsState is the combined ActiveState of units (see systemd.StateUnits).
	UnitsState(units []string) string
	// UnitsInfo reads the details shown on the app page (memory, uptime, restarts).
	UnitsInfo(units []string) systemd.ServiceInfo
	// Journal returns the last lines of the units' journal.
	Journal(units []string, lines int) string

	// WriteFile writes data at path, creating the parent folders (0755).
	WriteFile(path string, data []byte, perm fs.FileMode) error
	// Remove deletes path; a missing file reports an error satisfying errors.Is(err, fs.ErrNotExist).
	Remove(path string) error
	// Exists reports whether path exists.
	Exists(path string) bool

	// MkdirAll creates path and its parents (0755) and, when owner is given, hands path itself to
	// that account (its primary group too).
	MkdirAll(path, owner string) error
	// RemoveAll deletes path and everything under it; a missing path is not an error.
	RemoveAll(path string) error

	// Listening waits up to timeout for host:port on that server to accept a connection; host ""
	// is 127.0.0.1.
	Listening(ctx context.Context, host string, port int, timeout time.Duration) bool
	// Host reads the server's memory, load, disk (of dataDir) and uptime.
	Host(dataDir string) sysinfo.HostStats

	// Exec runs c on that server and streams what it prints (stdout and stderr) to out. It is how
	// git and the build commands of an app run on the app's own server; the agent only accepts it
	// as the apps' unprivileged user, in the panel's folders.
	Exec(ctx context.Context, c Cmd, out io.Writer) error
	// EnsureUser creates the unprivileged system account name when it does not exist.
	EnsureUser(name string) error
	// Project checks that the app's folder root inside the checkout src is a real folder (no
	// symbolic link on the way: the repository is not trusted) and detects the kind of project.
	Project(src, root string) (ProjectInfo, error)
	// WireGuard sets up the private network between the servers (docs/adr/0010) and returns the
	// server's WireGuard public key. With a zero cfg it only makes sure the key exists. The private
	// key is created on the server and never leaves it.
	WireGuard(ctx context.Context, cfg WGConfig) (string, error)
}

// Packager is a Node that can install database engine packages with apt (only the names
// PackagesOK accepts) and turn off the services the distribution starts for them. It is a
// separate interface so servers that never host databases (and test doubles) need not have it.
type Packager interface {
	InstallPackages(ctx context.Context, log io.Writer, names []string) error
}

// Cmd is a program to run with Exec. Args are separate words: nothing goes through a shell unless
// Name is one ("/bin/sh", "-c", the admin's build command).
type Cmd struct {
	Name string   `json:"name"`
	Args []string `json:"args,omitempty"`
	Dir  string   `json:"dir"`
	// Env is the whole environment ("K=V"): nothing of the agent's own leaks into it. It may hold
	// the GitHub token for git (GIT_CONFIG_*), so it is never logged.
	Env []string `json:"env,omitempty"`
	// User runs the program as this account (runuser -u User -m); "" runs it as root, which only
	// the panel's own server allows.
	User string `json:"user,omitempty"`
	// Stdin is what the program reads (at most MaxStdin bytes). Secrets and file contents travel
	// here instead of argv, which any process on the server can read.
	Stdin []byte `json:"stdin,omitempty"`
}

// ProjectInfo is what Project finds: the detected project (nil when unknown) and the programs its
// commands need that the server lacks.
type ProjectInfo struct {
	Det     *detect.Detection `json:"det,omitempty"`
	Missing []string          `json:"missing,omitempty"`
}
