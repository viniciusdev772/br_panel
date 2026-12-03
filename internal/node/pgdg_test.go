package node

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPackagesOKVersioned(t *testing.T) {
	good := [][]string{{"postgresql-17"}, {"postgresql-18", "postgresql-18-pgvector"}, {"postgresql-16-postgis-3"}, {"valkey-server"}, {"postgresql"}}
	for _, g := range good {
		if err := PackagesOK(g); err != nil {
			t.Errorf("%v: %v", g, err)
		}
	}
	bad := []string{
		"postgresql-12", "postgresql-99", "postgresql-17; rm -rf /", "postgresql-17 --allow-unauthenticated", "-oAPT::Update::Pre-Invoke::=id",
		"postgresql-../17", "postgresql-17-evil", "postgresql-17-pgvector\n", "postgresql-1", "valkey-server=1.0", "postgresql-17-postgis",
	}
	for _, b := range bad {
		if err := PackagesOK([]string{b}); err == nil {
			t.Errorf("%q deveria ser recusado", b)
		}
	}
	if PackagesOK([]string{"postgresql-17", "postgresql-16", "postgresql-15", "postgresql-14", "postgresql-18"}) == nil {
		t.Error("lista longa demais")
	}
}

type aptRun struct{ calls []string }

func hookApt(t *testing.T, id, codename string, have bool) (*aptRun, string) {
	t.Helper()
	dir := t.TempDir()
	rel := filepath.Join(dir, "os-release")
	if err := os.WriteFile(rel, []byte("ID="+id+"\nVERSION_CODENAME="+codename+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	oldR, oldK, oldL, oldC, oldA, oldS := osReleaseFile, pgdgKeyPath, pgdgListPath, runCmd, aptHas, pgdgScript
	t.Cleanup(func() {
		osReleaseFile, pgdgKeyPath, pgdgListPath, runCmd, aptHas, pgdgScript = oldR, oldK, oldL, oldC, oldA, oldS
	})
	// No official script by default: the embedded key path (an old postgresql-common).
	osReleaseFile, pgdgKeyPath, pgdgListPath, pgdgScript = rel, filepath.Join(dir, "key.asc"), filepath.Join(dir, "pgdg.list"), filepath.Join(dir, "sem-script.sh")
	rec := &aptRun{}
	runCmd = func(_ context.Context, _ io.Writer, name string, args ...string) error {
		rec.calls = append(rec.calls, name+" "+strings.Join(args, " "))
		return nil
	}
	aptHas = func(context.Context, string) bool { return have }
	return rec, dir
}

func TestInstallPackagesAddsPGDG(t *testing.T) {
	rec, dir := hookApt(t, "debian", "trixie", false)
	var log bytes.Buffer
	if err := (Local{}).InstallPackages(context.Background(), &log, []string{"postgresql-18", "postgresql-18-pgvector"}); err != nil {
		t.Fatal(err)
	}
	list, _ := os.ReadFile(filepath.Join(dir, "pgdg.list"))
	want := "deb [signed-by=" + filepath.Join(dir, "key.asc") + "] https://apt.postgresql.org/pub/repos/apt trixie-pgdg main\n"
	if string(list) != want {
		t.Errorf("fonte: %q", list)
	}
	key, _ := os.ReadFile(filepath.Join(dir, "key.asc"))
	if !strings.Contains(string(key), "BEGIN PGP PUBLIC KEY BLOCK") || len(key) < 3000 {
		t.Error("chave embutida não foi gravada")
	}
	joined := strings.Join(rec.calls, "\n")
	for _, w := range []string{"DPkg::Lock::Timeout=600", "env DEBIAN_FRONTEND=noninteractive apt-get", "install -y postgresql-18 postgresql-18-pgvector", "systemctl disable --now postgresql"} {
		if !strings.Contains(joined, w) {
			t.Errorf("faltou %q em:\n%s", w, joined)
		}
	}
	if strings.Count(joined, " update") != 2 {
		t.Errorf("update antes e depois da fonte nova:\n%s", joined)
	}
}

// With postgresql-common's script present, PGDG is set up the way postgresql.org documents it:
// the script, non-interactive, replacing a source an older panel wrote; no embedded key written.
func TestInstallPackagesUsesTheOfficialPGDGScript(t *testing.T) {
	rec, dir := hookApt(t, "ubuntu", "noble", false)
	pgdgScript = filepath.Join(dir, "apt.postgresql.org.sh")
	if err := os.WriteFile(pgdgScript, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pgdgListPath, []byte("deb antigo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := (Local{}).InstallPackages(context.Background(), io.Discard, []string{"postgresql-18"}); err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(rec.calls, "\n")
	common := strings.Index(joined, "install -y postgresql-common")
	script := strings.Index(joined, "env DEBIAN_FRONTEND=noninteractive sh "+pgdgScript+" -y")
	install := strings.Index(joined, "install -y postgresql-18")
	if common < 0 || script < common || install < script {
		t.Fatalf("ordem: postgresql-common, script oficial, pacote:\n%s", joined)
	}
	if _, err := os.Stat(pgdgListPath); err == nil {
		t.Error("a fonte antiga do painel deveria sair (conflito de Signed-By)")
	}
	if _, err := os.Stat(pgdgKeyPath); err == nil {
		t.Error("com o script oficial a chave embutida não é gravada")
	}
}

func TestInstallPackagesSkipsPGDGWhenDistroHasIt(t *testing.T) {
	rec, dir := hookApt(t, "debian", "trixie", true)
	if err := (Local{}).InstallPackages(context.Background(), io.Discard, []string{"postgresql-17"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "pgdg.list")); err == nil {
		t.Error("não devia adicionar a fonte")
	}
	if len(rec.calls) < 2 {
		t.Errorf("chamadas: %v", rec.calls)
	}
}

func TestInstallPackagesPGDGRefusals(t *testing.T) {
	for name, c := range map[string][2]string{"distro": {"fedora", "forty"}, "codinome com injeção": {"debian", "trixie] https://evil.example/ x"}, "codinome vazio": {"ubuntu", ""}} {
		rec, dir := hookApt(t, c[0], c[1], false)
		if err := (Local{}).InstallPackages(context.Background(), io.Discard, []string{"postgresql-17"}); err == nil {
			t.Errorf("%s: deveria falhar", name)
		}
		if _, err := os.Stat(filepath.Join(dir, "pgdg.list")); err == nil {
			t.Errorf("%s: gravou a fonte", name)
		}
		for _, c := range rec.calls {
			if strings.Contains(c, "install") {
				t.Errorf("%s: instalou: %s", name, c)
			}
		}
	}
	// a name outside the list never reaches apt
	rec, _ := hookApt(t, "debian", "trixie", false)
	if err := (Local{}).InstallPackages(context.Background(), io.Discard, []string{"postgresql-17; id"}); err == nil || len(rec.calls) != 0 {
		t.Errorf("err=%v calls=%v", err, rec.calls)
	}
}
