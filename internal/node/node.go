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

	// Listening waits up to timeout for 127.0.0.1:port on that server to accept a connection.
	Listening(ctx context.Context, port int, timeout time.Duration) bool
	// Host reads the server's memory, load, disk (of dataDir) and uptime.
	Host(dataDir string) sysinfo.HostStats
}
