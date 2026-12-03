package node

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// goArchive is a tar.gz holding go/bin/go and go/bin/gofmt.
func goArchive(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, n := range []string{"go/", "go/bin/", "go/bin/go", "go/bin/gofmt"} {
		h := &tar.Header{Name: n, Mode: 0o755, Typeflag: tar.TypeDir}
		body := ""
		if !strings.HasSuffix(n, "/") {
			h.Typeflag, body = tar.TypeReg, "#!/bin/sh\n"
			h.Size = int64(len(body))
		}
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		_, _ = io.WriteString(tw, body)
	}
	tw.Close()
	gz.Close()
	return buf.Bytes()
}

func fakeGoDev(t *testing.T, archive []byte, sum string) {
	t.Helper()
	file := "go1.99.1.linux-" + runtime.GOARCH + ".tar.gz"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/list":
			fmt.Fprintf(w, `[{"version":"go1.100rc1","stable":false,"files":[]},{"version":"go1.99.1","stable":true,"files":[
				{"filename":"go1.99.1.darwin-arm64.tar.gz","os":"darwin","arch":"arm64","sha256":"%s","kind":"archive"},
				{"filename":"%s","os":"linux","arch":"%s","sha256":"%s","kind":"archive"}]}]`, strings.Repeat("0", 64), file, runtime.GOARCH, sum)
		case "/dl/" + file:
			w.Write(archive)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	dir := t.TempDir()
	oldL, oldB, oldR, oldD := goListURL, goDLBase, goRoot, goBinDir
	t.Cleanup(func() { goListURL, goDLBase, goRoot, goBinDir = oldL, oldB, oldR, oldD })
	goListURL, goDLBase, goRoot, goBinDir = srv.URL+"/list", srv.URL+"/dl/", filepath.Join(dir, "go"), filepath.Join(dir, "bin")
	if err := os.MkdirAll(goBinDir, 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestInstallGoOfficial(t *testing.T) {
	a := goArchive(t)
	h := sha256.Sum256(a)
	fakeGoDev(t, a, hex.EncodeToString(h[:]))
	var log bytes.Buffer
	if err := installGoOfficial(context.Background(), &log); err != nil {
		t.Fatalf("%v\n%s", err, log.String())
	}
	if target, err := os.Readlink(filepath.Join(goBinDir, "go")); err != nil || target != filepath.Join(goRoot, "bin", "go") {
		t.Fatalf("link: %q %v", target, err)
	}
	if !strings.Contains(log.String(), "SHA-256 conferido") {
		t.Errorf("log: %s", log.String())
	}
	// A second run keeps the installed Go and only links it.
	log.Reset()
	if err := installGoOfficial(context.Background(), &log); err != nil || !strings.Contains(log.String(), "só ligando") {
		t.Errorf("segunda vez: %v %s", err, log.String())
	}
}

func TestInstallGoOfficialRefusesAWrongSum(t *testing.T) {
	fakeGoDev(t, goArchive(t), strings.Repeat("a", 64))
	err := installGoOfficial(context.Background(), io.Discard)
	if err == nil || !strings.Contains(err.Error(), "diferente do publicado") {
		t.Fatalf("err = %v", err)
	}
	if _, err := os.Stat(goRoot); err == nil {
		t.Error("nada pode ser instalado com a soma errada")
	}
}
