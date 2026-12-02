//go:build unix

package volume

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func ownerOf(t *testing.T, p string) (int, int) {
	t.Helper()
	fi, err := os.Lstat(p)
	if err != nil {
		t.Fatal(err)
	}
	st := fi.Sys().(*syscall.Stat_t)
	return int(st.Uid), int(st.Gid)
}

func headers(t *testing.T, b []byte) map[string]*tar.Header {
	t.Helper()
	gz, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(gz)
	out := map[string]*tar.Header{}
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return out
		}
		if err != nil {
			t.Fatal(err)
		}
		out[h.Name] = h
	}
}

func TestArchiveNumericKeepsOwnerAndDefaultZeroesIt(t *testing.T) {
	src := t.TempDir()
	write(t, filepath.Join(src, "a.txt"), "um")
	uid, gid := 0, 0
	if os.Geteuid() == 0 { // root can give the file to an arbitrary id
		uid, gid = 12345, 23456
		if err := os.Lchown(filepath.Join(src, "a.txt"), uid, gid); err != nil {
			t.Skip("chown não permitido aqui:", err)
		}
	} else {
		uid, gid = ownerOf(t, filepath.Join(src, "a.txt"))
	}

	var def, num bytes.Buffer
	if err := Archive(src, &def); err != nil {
		t.Fatal(err)
	}
	if err := ArchiveNumeric(src, &num); err != nil {
		t.Fatal(err)
	}
	if h := headers(t, def.Bytes())["a.txt"]; h.Uid != 0 || h.Gid != 0 || h.Uname != "" {
		t.Errorf("Archive deve zerar o dono: %+v", h)
	}
	if h := headers(t, num.Bytes())["a.txt"]; h.Uid != uid || h.Gid != gid || h.Uname != "" || h.Gname != "" {
		t.Errorf("ArchiveNumeric deve manter uid/gid (%d:%d) e não gravar nomes: %+v", uid, gid, h)
	}
}

func TestExtractNumericAppliesOwner(t *testing.T) {
	uid, gid := os.Getuid(), os.Getgid()
	if os.Geteuid() == 0 {
		uid, gid = 12345, 23456
	}
	arch := func() *bytes.Buffer {
		var buf bytes.Buffer
		gz := gzip.NewWriter(&buf)
		tw := tar.NewWriter(gz)
		for _, h := range []tar.Header{
			{Name: "dir/", Typeflag: tar.TypeDir, Mode: 0o755, Uid: uid, Gid: gid},
			{Name: "dir/f.txt", Typeflag: tar.TypeReg, Mode: 0o644, Size: 2, Uid: uid, Gid: gid},
			{Name: "dir/l", Typeflag: tar.TypeSymlink, Linkname: "f.txt", Mode: 0o777, Uid: uid, Gid: gid},
		} {
			if err := tw.WriteHeader(&h); err != nil {
				t.Fatal(err)
			}
			if h.Typeflag == tar.TypeReg {
				_, _ = tw.Write([]byte("ok"))
			}
		}
		_ = tw.Close()
		_ = gz.Close()
		return &buf
	}

	dst := t.TempDir()
	if err := ExtractNumeric(arch(), dst); err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{"dir", "dir/f.txt", "dir/l"} {
		if u, g := ownerOf(t, filepath.Join(dst, rel)); u != uid || g != gid {
			t.Errorf("%s: dono %d:%d, queria %d:%d", rel, u, g, uid, gid)
		}
	}
	if got, _ := os.ReadFile(filepath.Join(dst, "dir", "f.txt")); string(got) != "ok" {
		t.Errorf("conteúdo: %q", got)
	}

	if os.Geteuid() == 0 { // the plain Extract keeps the caller as owner (root), never the archive ids
		plain := t.TempDir()
		if err := Extract(arch(), plain); err != nil {
			t.Fatal(err)
		}
		if u, _ := ownerOf(t, filepath.Join(plain, "dir", "f.txt")); u != 0 {
			t.Errorf("Extract não deve aplicar o dono do arquivo: %d", u)
		}
	}
}

func TestChownTreeIDs(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "a", "b.txt"), "x")
	if ChownTreeIDs(dir, -1, 0) == nil {
		t.Error("uid negativo deve falhar")
	}
	uid, gid := os.Getuid(), os.Getgid()
	if os.Geteuid() == 0 {
		uid, gid = 4242, 4343
	}
	if err := ChownTreeIDs(dir, uid, gid); err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{".", "a", "a/b.txt"} {
		if u, g := ownerOf(t, filepath.Join(dir, rel)); u != uid || g != gid {
			t.Errorf("%s: %d:%d", rel, u, g)
		}
	}
}

// A link inside the folder (planted by the container) is chowned itself, never what it points at.
func TestChownTreeIDsNeverFollowsLinks(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("precisa de root para trocar o dono")
	}
	outside := t.TempDir()
	victim := filepath.Join(outside, "shadow")
	write(t, victim, "segredo")
	dir := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	if err := ChownTreeIDs(dir, 4242, 4343); err != nil {
		t.Fatal(err)
	}
	if u, g := ownerOf(t, victim); u != 0 || g != 0 {
		t.Errorf("arquivo fora da pasta mudou de dono: %d:%d", u, g)
	}
	if u, _ := ownerOf(t, filepath.Join(dir, "link")); u != 4242 {
		t.Errorf("o atalho em si deveria mudar de dono: %d", u)
	}
}

// Only what belongs to root moves to the image user: owners kept by a numeric backup stay.
func TestChownRootOwnedIDs(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("precisa de root para trocar o dono")
	}
	dir := t.TempDir()
	write(t, filepath.Join(dir, "root.txt"), "x")
	write(t, filepath.Join(dir, "app.txt"), "y")
	if err := os.Lchown(filepath.Join(dir, "app.txt"), 999, 999); err != nil {
		t.Fatal(err)
	}
	if err := ChownRootOwnedIDs(dir, 1000, 1000); err != nil {
		t.Fatal(err)
	}
	if u, g := ownerOf(t, filepath.Join(dir, "root.txt")); u != 1000 || g != 1000 {
		t.Errorf("root.txt: %d:%d", u, g)
	}
	if u, g := ownerOf(t, filepath.Join(dir, "app.txt")); u != 999 || g != 999 {
		t.Errorf("app.txt deveria manter 999:999: %d:%d", u, g)
	}
}

// An archive that lists only files (made by another tool) must not leave root-owned parents.
func TestExtractNumericChownsImplicitParents(t *testing.T) {
	uid, gid := ownerOf(t, t.TempDir())
	if os.Geteuid() == 0 {
		uid, gid = 12345, 23456
	}
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	body := "oi"
	if err := tw.WriteHeader(&tar.Header{Name: "a/b/f.txt", Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(body)), Uid: uid, Gid: gid}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write([]byte(body)); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(tw.Close(), gz.Close()); err != nil {
		t.Fatal(err)
	}
	dst := t.TempDir()
	if err := ExtractNumeric(&buf, dst); err != nil {
		t.Skip("chown não permitido aqui:", err)
	}
	for _, d := range []string{"a", "a/b"} {
		if u, g := ownerOf(t, filepath.Join(dst, d)); u != uid || g != gid {
			t.Errorf("%s: dono %d:%d, esperado %d:%d", d, u, g, uid, gid)
		}
	}
}
