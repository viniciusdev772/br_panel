//go:build linux

package deploy

import (
	"os/exec"
	"syscall"

	"github.com/viniciusdev772/br_panel/internal/node"
)

// ownGroup puts the command in its own process group and makes cancelling it kill the whole tree.
func ownGroup(c *exec.Cmd) {
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	c.Cancel = func() error {
		node.KillTree(c.Process.Pid) // runuser starts the build in a session of its own: the group kill alone misses it
		return syscall.Kill(-c.Process.Pid, syscall.SIGKILL)
	}
}
