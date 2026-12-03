package server

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
)

func otherArch() string {
	if runtime.GOARCH == "arm64" {
		return "amd64"
	}
	return "arm64"
}

func readAll(t *testing.T, f io.ReadCloser, err error) string {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	b, _ := io.ReadAll(f)
	return string(b)
}

func TestAgentDownloadOtherArch(t *testing.T) {
	arch := otherArch()
	program := "programa-de-outro-processador"
	sum := sha256.Sum256([]byte(program))
	good := hex.EncodeToString(sum[:])
	published := good + "  brpanel-linux-" + arch + "\n"
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		switch r.URL.Path {
		case "/v1.2.3/brpanel-linux-" + arch:
			_, _ = io.WriteString(w, program)
		case "/v1.2.3/brpanel-linux-" + arch + ".sha256":
			_, _ = io.WriteString(w, published)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	dir := t.TempDir()
	f := &agentFetcher{dir: dir, version: "v1.2.3", base: srv.URL, client: srv.Client(),
		self: func() (io.ReadCloser, error) { return io.NopCloser(strings.NewReader("este-executavel")), nil }}

	// Same architecture: this executable, no network.
	rc, err := f.Binary(runtime.GOARCH)
	if got := readAll(t, rc, err); got != "este-executavel" || hits.Load() != 0 {
		t.Fatalf("mesma arquitetura: %q hits=%d", got, hits.Load())
	}

	// Other architecture: downloaded, checked and cached.
	rc, err = f.Binary(arch)
	if got := readAll(t, rc, err); got != program {
		t.Fatalf("baixado: %q", got)
	}
	cached := filepath.Join(dir, "v1.2.3", "brpanel-linux-"+arch)
	if st, err := os.Stat(cached); err != nil || st.Mode().Perm() != 0o755 {
		t.Fatalf("cache: %v %v", st, err)
	}
	before := hits.Load()
	rc, err = f.Binary(arch)
	if got := readAll(t, rc, err); got != program || hits.Load() != before {
		t.Fatalf("segunda chamada deveria usar o cache: %q hits %d -> %d", got, before, hits.Load())
	}

	// A tampered cache file is not trusted: it is fetched again.
	if err := os.WriteFile(cached, []byte("adulterado"), 0o755); err != nil {
		t.Fatal(err)
	}
	rc, err = f.Binary(arch)
	if got := readAll(t, rc, err); got != program || hits.Load() == before {
		t.Fatalf("cache adulterado: %q", got)
	}
	if left, _ := filepath.Glob(filepath.Join(dir, "v1.2.3", ".agente-*")); len(left) != 0 {
		t.Errorf("sobrou temporário: %v", left)
	}
}

func TestAgentDownloadRejects(t *testing.T) {
	arch := otherArch()
	program := "programa"
	sum := sha256.Sum256([]byte(program))
	good := hex.EncodeToString(sum[:])
	wrong := hex.EncodeToString(make([]byte, 32))
	published := wrong
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, ".sha256") {
			_, _ = io.WriteString(w, published)
			return
		}
		_, _ = io.WriteString(w, program)
	}))
	defer srv.Close()
	self := func() (io.ReadCloser, error) { return io.NopCloser(strings.NewReader("x")), nil }
	dir := t.TempDir()
	mk := func(version string) *agentFetcher {
		return &agentFetcher{dir: dir, version: version, base: srv.URL, client: srv.Client(), self: self}
	}

	// Wrong SHA-256: nothing is kept.
	if _, err := mk("v1.2.3").Binary(arch); err == nil || !strings.Contains(err.Error(), "não confere") {
		t.Fatalf("SHA errado: %v", err)
	}
	if m, _ := filepath.Glob(filepath.Join(dir, "v1.2.3", "*")); len(m) != 0 {
		t.Fatalf("sobrou arquivo de um download recusado: %v", m)
	}
	// A malformed published sum.
	published = "xyz"
	if _, err := mk("v1.2.3").Binary(arch); err == nil {
		t.Fatal("soma malformada deveria falhar")
	}
	// Right sum works.
	published = good
	if _, err := mk("v1.2.3").Binary(arch); err != nil {
		t.Fatal(err)
	}
	// "dev" has no release: a clear message, no request. Hostile versions and architectures too.
	for _, v := range []string{"dev", "", "../../etc", "v1.2.3/../../x", "v1.2"} {
		_, err := mk(v).Binary(arch)
		if err == nil || (v == "dev" && !strings.Contains(err.Error(), "desenvolvimento")) {
			t.Errorf("versão %q: %v", v, err)
		}
	}
	for _, a := range []string{"386", "../x", "amd64/../../x", ""} {
		if _, err := mk("v1.2.3").Binary(a); err == nil {
			t.Errorf("arquitetura %q deveria ser recusada", a)
		}
	}
}

func TestAgentDownloadHTTPError(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()
	f := &agentFetcher{dir: t.TempDir(), version: "v9.9.9", base: srv.URL, client: srv.Client()}
	if _, err := f.Binary(otherArch()); err == nil || !strings.Contains(err.Error(), "v9.9.9") {
		t.Fatalf("404: %v", err)
	}
}
