//go:build unix

package detect

import (
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// flip keeps swapping repo/sub between a real folder and a link to outside, the way an app user
// who owns the source folder can while the panel (root) walks it.
func flip(t *testing.T, repo, outside string) (stop func()) {
	t.Helper()
	sub := filepath.Join(repo, "sub")
	var done atomic.Bool
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		for !done.Load() {
			_ = os.RemoveAll(sub)
			_ = os.Mkdir(sub, 0o755)
			time.Sleep(20 * time.Microsecond)
			_ = os.Remove(sub)
			_ = os.Symlink(outside, sub)
			time.Sleep(20 * time.Microsecond)
		}
	}()
	return func() {
		done.Store(true)
		<-finished
	}
}

// A sub-folder swapped for a link between the listing of its parent and its own listing must not
// make Tree list a folder outside the checkout.
func TestTreeNeverListsThroughASwappedFolder(t *testing.T) {
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "SEGREDO-FORA.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	repo := t.TempDir()
	stop := flip(t, repo, outside)
	defer stop()
	for end := time.Now().Add(400 * time.Millisecond); time.Now().Before(end); {
		lines, _, _ := Tree(repo, 50, 3)
		for _, l := range lines {
			if strings.Contains(l, "SEGREDO-FORA") {
				t.Fatalf("Tree listed a folder outside the checkout: %q", l)
			}
		}
	}
}

// The same for the files EnvVars reads: a source file outside the checkout must never be scanned.
func TestEnvVarsNeverReadsThroughASwappedFolder(t *testing.T) {
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "x.js"), []byte("process.env.SEGREDO_FORA"), 0o600); err != nil {
		t.Fatal(err)
	}
	repo := t.TempDir()
	stop := flip(t, repo, outside)
	defer stop()
	for end := time.Now().Add(400 * time.Millisecond); time.Now().Before(end); {
		for _, v := range EnvVars(repo, repo) {
			if v.Name == "SEGREDO_FORA" {
				t.Fatalf("EnvVars read a file outside the checkout (%s)", v.Source)
			}
		}
	}
}
