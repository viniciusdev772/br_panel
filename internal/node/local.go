package node

import (
	"context"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"runtime"
	"time"

	"github.com/viniciusdev772/br_panel/internal/execx"
	"github.com/viniciusdev772/br_panel/internal/sysinfo"
	"github.com/viniciusdev772/br_panel/internal/systemd"
)

// Local is the server the panel runs on. It only forwards to the packages that did this work before
// the Node interface existed, so behaviour is unchanged; the agent serves a Local to the panel.
type Local struct{}

// Name implements Node.
func (Local) Name() string { return LocalName }

// Systemctl implements Node.
func (Local) Systemctl(ctx context.Context, log io.Writer, args ...string) error {
	return execx.Run(ctx, log, "systemctl", args...)
}

// Ctl implements Node.
func (Local) Ctl(args ...string) (string, error) { return systemd.Ctl(args...) }

// UnitsState implements Node.
func (Local) UnitsState(units []string) string { return systemd.StateUnits(units) }

// UnitsInfo implements Node.
func (Local) UnitsInfo(units []string) systemd.ServiceInfo { return systemd.InfoAll(units) }

// Journal implements Node.
func (Local) Journal(units []string, lines int) string { return systemd.JournalUnits(units, lines) }

// WriteFile implements Node.
func (Local) WriteFile(path string, data []byte, perm fs.FileMode) error {
	// Some of these files sit in folders of the apps' account (deps.sha256, a template's files):
	// a link planted there must not send root's write somewhere else.
	return writeFileSafe(path, data, perm)
}

// Remove implements Node.
func (Local) Remove(path string) error { return os.Remove(path) }

// Exists implements Node.
func (Local) Exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// Listening implements Node: it polls host:port until it accepts a connection.
func (Local) Listening(ctx context.Context, host string, port int, timeout time.Duration) bool {
	if host == "" {
		host = "127.0.0.1"
	}
	addr := net.JoinHostPort(host, fmt.Sprint(port))
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if c, err := net.DialTimeout("tcp", addr, time.Second); err == nil {
			c.Close()
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(500 * time.Millisecond):
		}
	}
	return false
}

// Host implements Node.
func (Local) Host(dataDir string) sysinfo.HostStats {
	return sysinfo.ReadHost(dataDir, runtime.NumCPU())
}
