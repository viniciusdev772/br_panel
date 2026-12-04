//go:build unix

package detect

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// A hostile checkout must not make the panel (root) read a file outside it through a link.
func TestReadSmallRefusesLinksOutOfTheCheckout(t *testing.T) {
	outside := t.TempDir()
	secret := filepath.Join(outside, "secret.json")
	if err := os.WriteFile(secret, []byte(`{"name":"vazou","engines":{"node":"SEGREDO-DO-HOST"},"scripts":{"start":"x"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	repo := t.TempDir()
	for _, name := range []string{"package.json", "Procfile", "brpanel.json", ".nvmrc"} {
		if err := os.Symlink(secret, filepath.Join(repo, name)); err != nil {
			t.Fatal(err)
		}
		if got := readSmall(repo, name); got != "" {
			t.Errorf("readSmall(%s) followed a link out of the checkout: %q", name, got)
		}
	}
	if d := Detect(repo); d != nil {
		for _, n := range d.Notes {
			if strings.Contains(n, "SEGREDO") {
				t.Errorf("note leaks the content of a file outside the checkout: %q", n)
			}
		}
		if strings.Contains(d.Start, "npm start") {
			t.Errorf("start command derived from a file outside the checkout: %q", d.Start)
		}
	}
	// A link that stays inside the checkout is refused too (same rule as AutoReadFiles).
	if err := os.WriteFile(filepath.Join(repo, "real.txt"), []byte("web: ./run"), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(filepath.Join(repo, "Procfile"))
	if err := os.Symlink("real.txt", filepath.Join(repo, "Procfile")); err != nil {
		t.Fatal(err)
	}
	if got := procfileWeb(repo); got != "" {
		t.Errorf("Procfile read through a link: %q", got)
	}
	// And a link in the middle of the path cannot leave the folder either.
	if err := os.Symlink(outside, filepath.Join(repo, "sub")); err != nil {
		t.Fatal(err)
	}
	if got := readSmall(repo, "sub/secret.json"); got != "" {
		t.Errorf("readSmall followed a folder link out of the checkout: %q", got)
	}
}

// A FIFO (or a device) named like a project file must not block the reader forever.
func TestReadsDoNotBlockOnFIFO(t *testing.T) {
	repo := t.TempDir()
	for _, name := range []string{"package.json", "Procfile", "readme.md", "index.js"} {
		if err := syscall.Mkfifo(filepath.Join(repo, name), 0o644); err != nil {
			t.Skipf("mkfifo: %v", err)
		}
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = Detect(repo)
		_ = Snapshot(repo)
		_ = EnvVars(repo, repo)
		_ = Classify(repo)
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("reading a checkout with a FIFO blocked")
	}
}

func TestOverridePortOutOfRangeIsIgnored(t *testing.T) {
	for _, port := range []string{"-5", "0", "65536", "99999999"} {
		repo := t.TempDir()
		if err := os.WriteFile(filepath.Join(repo, "brpanel.json"), []byte(`{"start":"./run","port":`+port+`}`), 0o644); err != nil {
			t.Fatal(err)
		}
		d := Detect(repo)
		if d == nil || d.Start != "./run" {
			t.Fatalf("port %s: override not read: %+v", port, d)
		}
		if d.Port != 3000 {
			t.Errorf("port %s: got %d, want the default 3000", port, d.Port)
		}
	}
}

func TestRepositoryTextIsClipped(t *testing.T) {
	repo := t.TempDir()
	long := strings.Repeat("A", 5000)
	pkg := `{"name":"` + long + `","engines":{"node":"20\n` + long + `"},"scripts":{"start":"node x"}}`
	if err := os.WriteFile(filepath.Join(repo, "package.json"), []byte(pkg), 0o644); err != nil {
		t.Fatal(err)
	}
	d := Detect(repo)
	if d == nil {
		t.Fatal("no detection")
	}
	for _, n := range d.Notes {
		if len(n) > 200 || strings.ContainsAny(n, "\r\n") {
			t.Errorf("note not clipped to one short line: %d bytes", len(n))
		}
	}
	if c := describe(filepath.Dir(repo), filepath.Base(repo)); len(c.Name) > 110 {
		t.Errorf("candidate name not clipped: %d bytes", len(c.Name))
	}
}
