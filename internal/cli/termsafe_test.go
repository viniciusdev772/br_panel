package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestTermSafeDropsControlSequences(t *testing.T) {
	for _, c := range []struct{ name, in, want string }{
		{"plain text and accents", "OK: aplicação ligada\n\tção ț\n", "OK: aplicação ligada\n\tção ț\n"},
		{"colours stay", "\x1b[1;31merro\x1b[0m\n", "\x1b[1;31merro\x1b[0m\n"},
		{"cursor up and erase line", "linha\n\x1b[1A\x1b[2KOK: tudo certo\n", "linha\n[1A[2KOK: tudo certo\n"},
		{"window title (OSC)", "\x1b]0;rm -rf /\x07fim", "]0;rm -rf /fim"},
		{"terminal answerback", "\x1b[c\x1b[21t\x05", "[c[21t"},
		{"8-bit CSI as UTF-8", "a\u009b2Jb", "a2Jb"},
		{"carriage return alone", "ERRO: falhou\rOK: feito\r\n", "ERRO: falhouOK: feito\r\n"},
		{"backspace, bell, DEL, NUL", "a\b\a\x7f\x00b", "ab"},
		{"private mode", "\x1b[?1049h", "[?1049h"},
	} {
		var out bytes.Buffer
		w := &termSafe{w: &out}
		if n, err := w.Write([]byte(c.in)); err != nil || n != len(c.in) {
			t.Fatalf("%s: n=%d err=%v", c.name, n, err)
		}
		if out.String() != c.want {
			t.Errorf("%s: got %q, want %q", c.name, out.String(), c.want)
		}
		// The same bytes one at a time: a sequence split between two writes is still caught.
		out.Reset()
		w = &termSafe{w: &out}
		for i := range len(c.in) {
			_, _ = w.Write([]byte{c.in[i]})
		}
		if out.String() != c.want {
			t.Errorf("%s (byte by byte): got %q, want %q", c.name, out.String(), c.want)
		}
	}
}

// Piped output (agents, scripts, files) is never touched.
func TestForTerminalLeavesPipesAlone(t *testing.T) {
	var b bytes.Buffer
	if forTerminal(&b) != &b {
		t.Error("a buffer was wrapped")
	}
	f, err := os.Create(filepath.Join(t.TempDir(), "out"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if forTerminal(f) != f {
		t.Error("a regular file was wrapped")
	}
}

func TestSaveConfigTightensExistingFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no Unix permissions")
	}
	dir, old := t.TempDir(), configDir
	configDir = func() (string, error) { return dir, nil }
	t.Cleanup(func() { configDir = old })
	p := filepath.Join(dir, "brpanel", "config.json")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := saveConfig(config{Server: "https://painel.example.com", Token: "brp_exemplo"}); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(p)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v, err = %v", fi.Mode().Perm(), err)
	}
}
