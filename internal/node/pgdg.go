package node

import (
	"bufio"
	"context"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"

	"github.com/viniciusdev772/br_panel/internal/execx"
)

// PostgreSQL versions that run side by side come from the PostgreSQL project's own apt repository
// (PGDG). Nothing about it is fetched at install time: the signing key travels inside the binary
// (pgdg.asc, fingerprint B97B 0AFC AA1A 47F0 44F2 44A0 7FCC 7D46 ACCC 4CF8, "PostgreSQL Debian
// Repository") and the source line points at a fixed URL, so neither the panel nor an agent can be
// told to trust another repository.

//go:embed pgdg.asc
var pgdgKey []byte

// PGMajors lists the PostgreSQL major versions InstallPackages accepts, newest first.
var PGMajors = []string{"18", "17", "16", "15", "14"}

const pgdgURL = "https://apt.postgresql.org/pub/repos/apt"

// Test hooks (explicit variables, like the paths of dbengine's Mongo installer).
var (
	osReleaseFile = "/etc/os-release"
	pgdgKeyPath   = "/usr/share/keyrings/brpanel-pgdg.asc"
	pgdgListPath  = "/etc/apt/sources.list.d/brpanel-pgdg.list"
	runCmd        = execx.Run
	// aptHas reports whether the configured sources already offer the package.
	aptHas = func(ctx context.Context, name string) bool {
		return execx.Run(ctx, io.Discard, "apt-cache", "show", "--no-all-versions", name) == nil
	}
)

var pgPkgRe = regexp.MustCompile(`^postgresql-([0-9]{2})(?:-(pgvector|postgis-3))?$`)

// pgPackage reports whether name is postgresql-<major> or one of its extension packages.
func pgPackage(name string) bool {
	m := pgPkgRe.FindStringSubmatch(name)
	if m == nil {
		return false
	}
	for _, v := range PGMajors {
		if v == m[1] {
			return true
		}
	}
	return false
}

var codenameRe = regexp.MustCompile(`^[a-z]{3,20}$`)

func releaseCodename() (id, codename string, err error) {
	f, err := os.Open(osReleaseFile)
	if err != nil {
		return "", "", err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		k, v, ok := strings.Cut(sc.Text(), "=")
		v = strings.Trim(v, `"'`)
		switch {
		case ok && k == "ID":
			id = v
		case ok && k == "VERSION_CODENAME":
			codename = v
		}
	}
	return id, codename, sc.Err()
}

// ensurePGDG adds the PGDG repository when the distribution's own archive lacks one of the
// requested PostgreSQL packages (Debian 13 has 17, Ubuntu 24.04 has 16: the rest comes from PGDG).
func ensurePGDG(ctx context.Context, log io.Writer, names []string) error {
	missing := false
	for _, n := range names {
		if pgPackage(n) && !aptHas(ctx, n) {
			missing = true
		}
	}
	if !missing {
		return nil
	}
	id, codename, err := releaseCodename()
	if err != nil || !codenameRe.MatchString(codename) || (id != "debian" && id != "ubuntu") {
		return errors.New("as versões do PostgreSQL só têm repositório oficial para Debian e Ubuntu; instale manualmente nesta distribuição")
	}
	fmt.Fprintf(log, "adicionando o repositório oficial do PostgreSQL (%s-pgdg)\n", codename)
	if err := os.WriteFile(pgdgKeyPath, pgdgKey, 0o644); err != nil {
		return err
	}
	line := fmt.Sprintf("deb [signed-by=%s] %s %s-pgdg main\n", pgdgKeyPath, pgdgURL, codename)
	if err := os.WriteFile(pgdgListPath, []byte(line), 0o644); err != nil {
		return err
	}
	return runCmd(ctx, log, "apt-get", append(append([]string{}, aptOpts...), "update")...)
}
