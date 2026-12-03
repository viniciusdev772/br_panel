package agent

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"time"
)

// Update with rollback. After the swap the panel cannot act on a broken agent (no tunnel), so
// the safety net lives on the agent's own machine and does not depend on the new program:
//
//  1. UpdateFunc keeps the old program as <target>.prev (a hard link, so the swap stays atomic).
//  2. A transient systemd timer (brpanel-agent-rollback) is armed for RollbackAfter. If it fires
//     while <target>.prev still exists, it moves the old program back and restarts the service.
//  3. The new program, once its tunnel has been up long enough, calls ConfirmUpdate: it deletes
//     <target>.prev and stops the timer. A program that crashes or never reaches the panel
//     never confirms, so the timer restores the old one.
//
// The timer is not in the new program's hands: it is a systemd unit that outlives the restart.

// RollbackUnit is the name of the transient timer and service.
const RollbackUnit = "brpanel-agent-rollback"

// RollbackAfter is how long the new agent has to reach the panel before the old one comes back.
const RollbackAfter = 90 * time.Second

// ConfirmAfter is how long the tunnel must stay up for the new agent to count as healthy.
const ConfirmAfter = 15 * time.Second

// confirmAfter is ConfirmAfter, a variable so tests do not wait.
var confirmAfter = ConfirmAfter

// Cmd runs an external command (systemctl, systemd-run); a variable of the callers so tests
// never touch systemd.
type Cmd func(name string, args ...string) error

var safePath = regexp.MustCompile(`^/[A-Za-z0-9_./-]+$`)

// RollbackScript is what the timer runs: restore <target>.prev when it is still there.
func RollbackScript(target, systemctl string) string {
	return "if [ -e '" + target + ".prev' ]; then mv -f '" + target + ".prev' '" + target + "' && " + systemctl + " restart brpanel-agent.service; fi"
}

// ArmRollback schedules the rollback timer.
func ArmRollback(target string, after time.Duration, run Cmd) error {
	if !safePath.MatchString(target) {
		return errors.New("caminho do agente inválido")
	}
	_ = run("systemctl", "stop", RollbackUnit+".timer") // an earlier update's timer, if any
	_ = run("systemctl", "reset-failed", RollbackUnit+".service", RollbackUnit+".timer")
	err := run("systemd-run", "--unit="+RollbackUnit, "--on-active="+strconv.Itoa(int(after.Seconds()))+"s",
		"--timer-property=AccuracySec=1s", "--description=BR Panel: volta o agente anterior se o novo nao conectar",
		"/bin/sh", "-c", RollbackScript(target, "systemctl"))
	if err != nil {
		return fmt.Errorf("não foi possível armar o rollback do agente: %w", err)
	}
	return nil
}

// ConfirmUpdate marks the running program as good: the old copy is deleted and the timer
// stopped. It does nothing when no update is pending.
func ConfirmUpdate(target string, run Cmd) {
	if _, err := os.Stat(target + ".prev"); err != nil {
		return
	}
	_ = os.Remove(target + ".prev")
	_ = run("systemctl", "stop", RollbackUnit+".timer")
}

// keepPrev saves the current program as <target>.prev, atomically replacing an older one.
func keepPrev(target string) error {
	prev := target + ".prev"
	_ = os.Remove(prev)
	if err := os.Link(target, prev); err == nil {
		return nil
	}
	src, err := os.Open(target) // no hard links on this filesystem: copy
	if err != nil {
		return err
	}
	defer src.Close()
	tmp, err := os.CreateTemp(filepath.Dir(target), ".brpanel-prev-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = io.Copy(tmp, src)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	if err := os.Chmod(tmp.Name(), 0o755); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), prev)
}
