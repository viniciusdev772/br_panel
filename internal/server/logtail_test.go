package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A new deploy truncates the log and may write past the old offset before the next read: the tail
// must still start over from the top instead of showing the middle of the new log.
func TestLogTailResetsWhenNewDeployOutgrowsOldLog(t *testing.T) {
	p := filepath.Join(t.TempDir(), "app.log")
	write := func(s string) {
		if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("== deploy de app iniciado em 2026-01-01T10:00:00Z (push) ==\nfalhou\n")
	tail := &logTail{path: p}
	if text, reset := tail.read(); reset || !strings.Contains(text, "10:00:00") {
		t.Fatalf("primeira leitura: %q %v", text, reset)
	}
	write("== deploy de app iniciado em 2026-01-01T11:00:00Z (push) ==\n" + strings.Repeat("clonando...\n", 50))
	text, reset := tail.read()
	if !reset || !strings.HasPrefix(text, "== deploy de app iniciado em 2026-01-01T11:00:00Z") {
		t.Fatalf("o log novo deveria recomeçar do topo: reset=%v %q", reset, text[:min(len(text), 80)])
	}
	write("== deploy de app iniciado em 2026-01-01T11:00:00Z (push) ==\n" + strings.Repeat("clonando...\n", 50) + "pronto\n")
	if text, reset := tail.read(); reset || text != "pronto\n" {
		t.Fatalf("o mesmo log só cresceu: reset=%v %q", reset, text)
	}
}
