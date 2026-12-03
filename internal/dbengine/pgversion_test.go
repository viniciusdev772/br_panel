package dbengine

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// pgProgramNames are the programs a native PostgreSQL major provides.
var pgProgramNames = []string{"postgres", "initdb", "psql", "pg_dump", "pg_restore"}

// installPGMajor points pgLibDir at a throw-away <major>/bin folder whose programs are links to
// the fake ones a test already wrote in src (the folder the fake server has on its PATH). The
// real PostgreSQL of the machine running the tests is never seen.
func installPGMajor(t *testing.T, src, major string) {
	t.Helper()
	dir := t.TempDir()
	bin := filepath.Join(dir, major, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, n := range pgProgramNames {
		if _, err := os.Stat(filepath.Join(src, n)); err != nil {
			continue
		}
		if err := os.Symlink(filepath.Join(src, n), filepath.Join(bin, n)); err != nil {
			t.Fatal(err)
		}
	}
	old := pgLibDir
	pgLibDir = dir
	t.Cleanup(func() { pgLibDir = old })
}

// TestMain fixes the answers that would otherwise depend on the machine: no Valkey package is
// offered (a test that wants it sets valkeyOnLocal itself) and no real PostgreSQL is installed.
func TestMain(m *testing.M) {
	valkeyOnLocal = func(context.Context) bool { return false }
	pgLibDir = "/nonexistent-brpanel-test"
	os.Exit(m.Run())
}

// isRedisCLI matches the client of both Redis variants (Valkey is the default of new databases).
func isRedisCLI(s string) bool { return s == "redis-cli" || s == "valkey-cli" }
