//go:build linux

package node

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// appOwned makes a folder like the ones the apps' account owns: someone other than root can
// change its entries (here: world-writable, so the test needs no second account).
func appOwned(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "app")
	if err := os.Mkdir(dir, 0o777); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o777); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestWriteFileRefusesPlantedLinks(t *testing.T) {
	app := appOwned(t)
	outside := t.TempDir()
	victim := filepath.Join(outside, "shadow")
	if err := os.WriteFile(victim, []byte("original"), 0o600); err != nil {
		t.Fatal(err)
	}
	fifo := filepath.Join(app, "fifo")
	if err := syscall.Mkfifo(fifo, 0o666); err != nil {
		t.Fatal(err)
	}
	for name, target := range map[string]string{"deps.sha256": victim, "dangling": filepath.Join(outside, "new"), "bin": outside} {
		if err := os.Symlink(target, filepath.Join(app, name)); err != nil {
			t.Fatal(err)
		}
	}
	for _, p := range []string{
		filepath.Join(app, "deps.sha256"), // a link to an existing file of root
		filepath.Join(app, "dangling"),    // a link that would create a file elsewhere
		filepath.Join(app, "bin", "run"),  // a folder that is a link
		filepath.Join(app, "bin", "sub", "run"),
		fifo,
	} {
		if err := (Local{}).WriteFile(p, []byte("x"), 0o644); err == nil {
			t.Errorf("WriteFile(%s) went through", p)
		}
	}
	if b, _ := os.ReadFile(victim); string(b) != "original" {
		t.Errorf("the file outside was overwritten: %q", b)
	}
	if ents, _ := os.ReadDir(outside); len(ents) != 1 {
		t.Errorf("something was created outside: %v", ents)
	}
	// The ordinary case still works, parents included.
	p := filepath.Join(app, "a", "b", "file")
	if err := (Local{}).WriteFile(p, []byte("ok"), 0o600); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(p); string(b) != "ok" {
		t.Errorf("got %q", b)
	}
	if err := (Local{}).WriteFile(p, []byte("2"), 0o600); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(p); string(b) != "2" {
		t.Errorf("rewrite: got %q", b)
	}
}

// A link in a folder only root (here: the test's own account) can change is followed: the data
// folder of an adopted server is one.
func TestWriteFileFollowsTrustedLink(t *testing.T) {
	root := t.TempDir()
	if err := os.Chmod(root, 0o755); err != nil {
		t.Fatal(err)
	}
	real := filepath.Join(root, "real")
	if err := os.Mkdir(real, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	if err := (Local{}).WriteFile(filepath.Join(root, "link", "env", "x.env"), []byte("A=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(filepath.Join(real, "env", "x.env"))
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("stat: %v %v", fi, err)
	}
}

func TestMkdirAllRefusesPlantedLink(t *testing.T) {
	app := appOwned(t)
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(app, "src")); err != nil {
		t.Fatal(err)
	}
	err := (Local{}).MkdirAll(filepath.Join(app, "src", "sub"), "")
	if err == nil || !strings.Contains(err.Error(), "atalho") {
		t.Fatalf("err = %v", err)
	}
	if ents, _ := os.ReadDir(outside); len(ents) != 0 {
		t.Errorf("created outside: %v", ents)
	}
	if err := (Local{}).MkdirAll(filepath.Join(app, "ok", "sub"), ""); err != nil {
		t.Fatal(err)
	}
}

func TestMakeMountPointRefusesPlantedLink(t *testing.T) {
	app := appOwned(t)
	outside := t.TempDir()
	if err := os.Symlink(filepath.Join(outside, "nologin"), filepath.Join(app, "file")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(app, "dir")); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		p    string
		file bool
	}{{filepath.Join(app, "file"), true}, {filepath.Join(app, "dir", "x"), true}, {filepath.Join(app, "dir", "d"), false}, {filepath.Join(app, "dir"), false}} {
		if err := MakeMountPoint(c.p, c.file); err == nil {
			t.Errorf("MakeMountPoint(%s) went through", c.p)
		}
	}
	if ents, _ := os.ReadDir(outside); len(ents) != 0 {
		t.Errorf("created outside: %v", ents)
	}
	// Unchanged behaviour: created when missing, accepted when already there, kinds checked.
	f, d := filepath.Join(app, "data", "conf.json"), filepath.Join(app, "uploads")
	for range 2 {
		if err := MakeMountPoint(f, true); err != nil {
			t.Fatal(err)
		}
		if err := MakeMountPoint(d, false); err != nil {
			t.Fatal(err)
		}
	}
	if MakeMountPoint(d, true) == nil || MakeMountPoint(f, false) == nil {
		t.Error("a folder was accepted as a file or a file as a folder")
	}
}
