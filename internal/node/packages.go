package node

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"

	"github.com/viniciusdev772/br_panel/internal/execx"
)

// MaxStdin bounds Cmd.Stdin: it travels inside the JSON body of one request. Bigger files go in
// chunks (see dbengine's remote copy).
const MaxStdin = 8 << 20

// dbPackages are the only packages InstallPackages installs, each with the units the distribution
// starts by itself (the panel runs dedicated instances instead, so those are disabled).
var dbPackages = map[string][]string{
	"postgresql":     {"postgresql"},
	"mariadb-server": {"mariadb", "mysql"},
	"redis-server":   {"redis-server", "redis"},
	"pgbouncer":      {"pgbouncer"},
	"pgbackrest":     {},
	// mongodb-org is not in the distribution archives: InstallPackages first adds the vendor's apt
	// repository (fixed hosts, see mongorepo.go).
	"mongodb-org": {"mongod"},
}

// PackagesOK checks the list InstallPackages and the agent accept: database engines only, never a
// name that could be read as an apt option.
func PackagesOK(names []string) error {
	if len(names) == 0 || len(names) > 4 {
		return errors.New("lista de pacotes inválida")
	}
	for _, n := range names {
		if _, ok := dbPackages[n]; !ok {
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
	if err := execx.Run(ctx, log, "apt-get", "update"); err != nil {
		return err
	}
	args := append([]string{"DEBIAN_FRONTEND=noninteractive", "apt-get", "install", "-y"}, names...)
	if err := execx.Run(ctx, log, "env", args...); err != nil {
		return err
	}
	for _, n := range names {
		for _, u := range dbPackages[n] { // best effort: the unit may not exist
			_ = execx.Run(ctx, io.Discard, "systemctl", "disable", "--now", u)
		}
	}
	return nil
}
