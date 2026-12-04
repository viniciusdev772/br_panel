//go:build unix

package volume

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/rand"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A backup can come from outside the panel (an S3 bucket, another server): a link "a" that leaves
// the folder followed by an entry below it must not make root create anything out there.
func TestExtractNeverCreatesThroughALinkOfTheArchive(t *testing.T) {
	for _, numeric := range []bool{false, true} {
		base := t.TempDir()
		outside := filepath.Join(base, "fora")
		dst := filepath.Join(base, "dst")
		for _, d := range []string{outside, dst} {
			if err := os.Mkdir(d, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		arc := archiveOf(t,
			tar.Header{Name: "a", Typeflag: tar.TypeSymlink, Linkname: outside, Uid: os.Getuid(), Gid: os.Getgid()},
			tar.Header{Name: "a/b", Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd", Uid: os.Getuid(), Gid: os.Getgid()},
			tar.Header{Name: "a/unit.d/override.conf", Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd", Uid: os.Getuid(), Gid: os.Getgid()},
		)
		ex := Extract
		if numeric {
			ex = ExtractNumeric
		}
		if err := ex(arc, dst); err == nil {
			t.Errorf("numeric=%v: deveria recusar uma entrada abaixo de um atalho do próprio backup", numeric)
		}
		left, err := os.ReadDir(outside)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range left {
			t.Errorf("numeric=%v: criou %q fora da pasta restaurada", numeric, e.Name())
		}
	}
}

// swapWriter runs swap once, after limit bytes of the archive were written: by then the walk is in
// the middle of the folder.
type swapWriter struct {
	buf   bytes.Buffer
	limit int
	swap  func()
}

func (s *swapWriter) Write(p []byte) (int, error) {
	n, err := s.buf.Write(p)
	if s.swap != nil && s.buf.Len() >= s.limit {
		s.swap()
		s.swap = nil
	}
	return n, err
}

// The app owns the folder and may be running during a backup made by root: a directory swapped for
// a link to another place, after the walk listed it, must not put files of that place in the
// archive (a restore would hand them to the app).
func TestArchiveDoesNotFollowADirectorySwappedForALink(t *testing.T) {
	base := t.TempDir()
	src := filepath.Join(base, "src")
	outside := filepath.Join(base, "fora")
	for _, d := range []string{filepath.Join(src, "a"), outside} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	const secret = "segredo-do-servidor-que-nao-pode-vazar"
	if err := os.WriteFile(filepath.Join(outside, "zsecret"), []byte(secret), 0o600); err != nil {
		t.Fatal(err)
	}
	// Random bytes do not compress, so the archive grows while this file is being copied.
	big := make([]byte, 1<<20)
	if _, err := rand.Read(big); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "a", "0big"), big, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "a", "zsecret"), []byte("inofensivo"), 0o644); err != nil {
		t.Fatal(err)
	}
	w := &swapWriter{limit: 256 << 10}
	w.swap = func() {
		if err := os.Rename(filepath.Join(src, "a"), filepath.Join(base, "a-real")); err != nil {
			t.Error(err)
		}
		if err := os.Symlink(outside, filepath.Join(src, "a")); err != nil {
			t.Error(err)
		}
	}
	err := Archive(src, w)
	if w.swap != nil {
		t.Fatal("a troca não aconteceu: o teste não provou nada")
	}
	if err == nil {
		t.Error("o backup deveria falhar quando uma pasta vira atalho no meio do caminho")
	}
	gz, gerr := gzip.NewReader(bytes.NewReader(w.buf.Bytes()))
	if gerr != nil {
		return // nothing readable was written
	}
	plain, _ := io.ReadAll(gz)
	if strings.Contains(string(plain), secret) {
		t.Error("o backup levou um arquivo de fora da pasta")
	}
}
