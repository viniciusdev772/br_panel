package web

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// uiSources are the inputs of `make ui`, relative to frontend/. Keep in sync with the Makefile.
var uiSources = []string{"src", "public", "scripts", "package.json", "package-lock.json", "next.config.ts", "postcss.config.mjs", "tsconfig.json"}

// sourceHash reproduces the Makefile's `sha256sum` of every source file, sorted by path, hashed again.
func sourceHash(root string) (string, error) {
	var files []string
	for _, s := range uiSources {
		err := filepath.WalkDir(filepath.Join(root, s), func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			rel, err := filepath.Rel(root, p)
			files = append(files, filepath.ToSlash(rel))
			return err
		})
		if err != nil {
			return "", err
		}
	}
	sort.Strings(files)
	var list strings.Builder
	for _, f := range files {
		b, err := os.ReadFile(filepath.Join(root, f))
		if err != nil {
			return "", err
		}
		fmt.Fprintf(&list, "%x  %s\n", sha256.Sum256(b), f)
	}
	sum := sha256.Sum256([]byte(list.String()))
	return hex.EncodeToString(sum[:]), nil
}

// TestUIBuildIsCurrent fails when frontend/ changed and `make ui` was not run: web/app would ship an
// old interface.
func TestUIBuildIsCurrent(t *testing.T) {
	want, err := sourceHash("../frontend")
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile("app/.source-hash")
	if err != nil {
		t.Fatalf("web/app/.source-hash ausente: rode make ui (%v)", err)
	}
	if strings.TrimSpace(string(got)) != want {
		t.Fatalf("web/app está desatualizado em relação a frontend/: rode make ui e commite web/app")
	}
}

func TestUIBuildEmbedded(t *testing.T) {
	for _, f := range []string{"app/index.html", "app/login/index.html", "app/setup/index.html", "app/theme.js"} {
		if _, err := fs.Stat(App, f); err != nil {
			t.Errorf("%s não está embutido: %v", f, err)
		}
	}
}
