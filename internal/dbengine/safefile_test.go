package dbengine

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestReplaceInDoesNotWriteThroughSymlink(t *testing.T) {
	dir := t.TempDir()
	victim := filepath.Join(t.TempDir(), "victim")
	if err := os.WriteFile(victim, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(victim, filepath.Join(dir, "pg_hba.conf")); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := replaceIn(root, "pg_hba.conf", strings.NewReader("new"), 0o640, nil); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(victim); string(b) != "keep" {
		t.Fatalf("target of the planted symlink was overwritten: %q", b)
	}
	fi, err := os.Lstat(filepath.Join(dir, "pg_hba.conf"))
	if err != nil || !fi.Mode().IsRegular() {
		t.Fatalf("the name must now be a regular file: %v %v", fi, err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "pg_hba.conf")); string(b) != "new" {
		t.Fatalf("content = %q", b)
	}
	if fi.Mode().Perm() != 0o640 {
		t.Fatalf("mode = %v", fi.Mode().Perm())
	}
}

func TestReadInRefusesSymlinkAndFIFO(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "real"), []byte("ok"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("real", filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(dir, "pipe"), 0o600); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if b, err := readIn(root, "real"); err != nil || string(b) != "ok" {
		t.Fatalf("regular file: %q %v", b, err)
	}
	for _, name := range []string{"link", "pipe"} {
		if _, err := readIn(root, name); err == nil {
			t.Errorf("readIn(%s) must be refused", name)
		}
	}
}

func TestMkdirOwnedRefusesSymlinkedDir(t *testing.T) {
	base := t.TempDir()
	outside := t.TempDir()
	if err := os.Chmod(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(base, "data")); err != nil {
		t.Fatal(err)
	}
	r := runner{root: base}
	if err := r.mkdirOwned(filepath.Join(base, "data"), 0o700, ""); err == nil {
		t.Fatal("a symlinked directory must be refused")
	}
	if fi, _ := os.Stat(outside); fi.Mode().Perm() != 0o755 {
		t.Fatalf("mode of the link target changed: %v", fi.Mode().Perm())
	}
	// Paths that leave the root are not handled by the rooted branch at all.
	if _, _, ok, _ := r.rooted(filepath.Join(base, "..", "x")); ok {
		t.Fatal("a path outside the root must not be rooted")
	}
}

// A password change must reach psql and the mysql client through stdin: the argv of a root
// process is readable by every local account.
func TestSetPasswordKeepsSecretOutOfArgv(t *testing.T) {
	dir := t.TempDir()
	argvFile := filepath.Join(dir, "argv")
	stdinFile := filepath.Join(dir, "stdin")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > " + argvFile + "\ncat > " + stdinFile + "\n"
	for _, n := range []string{"psql", "mysql"} {
		if err := os.WriteFile(filepath.Join(dir, n), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	const secret = "S3cretPw0rd"
	inst := Instance{}
	inst.Username, inst.Port = "app", 5432
	cases := []struct {
		name string
		run  func() error
	}{
		{"postgres", func() error {
			return pgEngine{}.setPassword(context.Background(), runner{}, inst, pgBins{dir: dir}, secret)
		}},
		{"mysql", func() error {
			return mysqlEngine{}.setPassword(context.Background(), runner{}, inst, mysqlBins{client: filepath.Join(dir, "mysql")}, secret)
		}},
	}
	for _, c := range cases {
		os.Remove(argvFile)
		os.Remove(stdinFile)
		if err := c.run(); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		argv, _ := os.ReadFile(argvFile)
		if strings.Contains(string(argv), secret) {
			t.Errorf("%s: password in argv: %s", c.name, argv)
		}
		if in, _ := os.ReadFile(stdinFile); !strings.Contains(string(in), secret) {
			t.Errorf("%s: password missing from stdin: %q", c.name, in)
		}
	}
}
