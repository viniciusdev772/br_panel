package node

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"slices"
)

// MaxStdin bounds Cmd.Stdin: it travels inside the JSON body of one request. Bigger files go in
// chunks (see dbengine's remote copy).
const MaxStdin = 8 << 20

// allowedPackages are the fixed packages InstallPackages installs, each with the units the
// distribution starts by itself that should be disabled (databases run dedicated instances; edge
// packages keep their services enabled). The versioned PostgreSQL packages (postgresql-<major> and
// its pgvector/postgis extensions) are checked by pgPackage against PGMajors.
var allowedPackages = map[string][]string{
	"postgresql":     {"postgresql"},
	"mariadb-server": {"mariadb", "mysql"},
	"redis-server":   {"redis-server", "redis"},
	"valkey-server":  {"valkey-server", "valkey"},
	"pgbouncer":      {"pgbouncer"},
	"pgbackrest":     {},
	// mongodb-org is not in the distribution archives: InstallPackages first adds the vendor's apt
	// repository (fixed hosts, see mongorepo.go).
	"mongodb-org": {"mongod"},
	// Edge proxy and ACME client (docs/adr/0011): their units stay enabled.
	"nginx":   {},
	"certbot": {},
}

// packageUnits is allowedPackages plus the versioned PostgreSQL names.
func packageUnits(name string) ([]string, bool) {
	if u, ok := allowedPackages[name]; ok {
		return u, true
	}
	if pgPackage(name) {
		return []string{"postgresql"}, true
	}
	return nil, false
}

// PackagesOK checks the list InstallPackages and the agent accept: allowed database and edge
// packages only, never a name that could be read as an apt option.
func PackagesOK(names []string) error {
	if len(names) == 0 || len(names) > 4 {
		return errors.New("lista de pacotes inválida")
	}
	for _, n := range names {
		if _, ok := packageUnits(n); !ok {
			return fmt.Errorf("pacote não permitido: %q", n)
		}
	}
	return nil
}

// InstallPackages implements Node: apt-get on this machine, then the packages' own services off.
func (Local) InstallPackages(ctx context.Context, log io.Writer, names []string) error {
	if err := PackagesOK(names); err != nil {
		return err
	}
	if slices.Contains(names, "mongodb-org") {
		if err := PrepareMongoRepo(ctx, log); err != nil {
			return err
		}
	}
	if _, err := exec.LookPath("apt-get"); err != nil {
		if slices.Contains(names, "nginx") || slices.Contains(names, "certbot") {
			return fmt.Errorf("a instalação automática de nginx e certbot funciona só em Debian/Ubuntu (%s); instale-os manualmente neste servidor", ReadOSRelease().name())
		}
		return fmt.Errorf("os bancos de dados em serviço são instalados só em Debian/Ubuntu (%s); escolha \"Contêiner\" para rodar o banco no Docker deste servidor", ReadOSRelease().name())
	}
	// The dpkg lock is held for minutes on a fresh server (cloud-init, unattended-upgrades): wait.
	if err := runCmd(ctx, log, "apt-get", append(append([]string{}, aptOpts...), "update")...); err != nil {
		return err
	}
	if err := ensurePGDG(ctx, log, names); err != nil {
		return err
	}
	args := append(append([]string{"DEBIAN_FRONTEND=noninteractive", "apt-get"}, aptOpts...), "install", "-y")
	if err := runCmd(ctx, log, "env", append(args, names...)...); err != nil {
		return err
	}
	for _, n := range names {
		units, _ := packageUnits(n)
		for _, u := range units { // best effort: the unit may not exist
			_ = runCmd(ctx, io.Discard, "systemctl", "disable", "--now", u)
		}
	}
	if slices.Contains(names, "nginx") {
		_ = runCmd(ctx, io.Discard, "systemctl", "enable", "--now", "nginx")
	}
	return nil
}
