package deploy

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestReadRegularFileRefusals(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "ok"), []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "big"), []byte(strings.Repeat("x", 100)), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("ok", filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(dir, "pipe"), 0o600); err != nil {
		t.Fatal(err)
	}
	if b, err := readRegularFile(filepath.Join(dir, "ok"), 10); err != nil || string(b) != "hello" {
		t.Fatalf("regular: %q %v", b, err)
	}
	for _, c := range []struct{ name string }{{"link"}, {"pipe"}, {"big"}, {"missing"}, {"."}} {
		if _, err := readRegularFile(filepath.Join(dir, c.name), 10); err == nil {
			t.Errorf("readRegularFile(%s) must fail", c.name)
		}
	}
}

func TestWriteStateFileReplacesSymlinkWithoutTouchingTarget(t *testing.T) {
	dir := t.TempDir()
	victim := filepath.Join(t.TempDir(), "victim")
	if err := os.WriteFile(victim, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "deps.sha256")
	if err := os.Symlink(victim, p); err != nil {
		t.Fatal(err)
	}
	if err := writeStateFile(p, []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(victim); string(b) != "keep" {
		t.Fatalf("symlink target overwritten: %q", b)
	}
	fi, err := os.Lstat(p)
	if err != nil || !fi.Mode().IsRegular() {
		t.Fatalf("not a regular file now: %v %v", fi, err)
	}
	if b, _ := os.ReadFile(p); string(b) != "new" {
		t.Fatalf("content = %q", b)
	}
	// A hard link planted under the name is broken too.
	hl := filepath.Join(t.TempDir(), "hard")
	if err := os.WriteFile(hl, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	p2 := filepath.Join(dir, "state2")
	if err := os.Link(hl, p2); err != nil {
		t.Fatal(err)
	}
	if err := writeStateFile(p2, []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(hl); string(b) != "keep" {
		t.Fatalf("hard link target overwritten: %q", b)
	}
}

func TestMakeMountTargetInRefusesEscape(t *testing.T) {
	base := filepath.Join(t.TempDir(), "app")
	outside := t.TempDir()
	if err := os.MkdirAll(base, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := makeMountTargetIn(base, filepath.Join(base, "..", "evil"), false); err == nil {
		t.Error("a target above the base must be refused")
	}
	if err := os.Symlink(outside, filepath.Join(base, "src")); err != nil {
		t.Fatal(err)
	}
	if err := makeMountTargetIn(base, filepath.Join(base, "src", "data"), false); err == nil {
		t.Error("a target below a symlink that leaves the base must be refused")
	}
	if err := makeMountTargetIn(base, filepath.Join(base, "src", "f.txt"), true); err == nil {
		t.Error("a file target below an escaping symlink must be refused")
	}
	if entries, _ := os.ReadDir(outside); len(entries) != 0 {
		t.Fatalf("something was created outside the base: %v", entries)
	}
	if err := makeMountTargetIn(base, filepath.Join(base, "a", "b"), false); err != nil {
		t.Fatalf("legit target: %v", err)
	}
	if err := makeMountTargetIn(base, filepath.Join(base, "c", "f.txt"), true); err != nil {
		t.Fatalf("legit file target: %v", err)
	}
}
