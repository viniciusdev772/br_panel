package node

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"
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
	if _, err := lookPath("apt-get"); err != nil {
		if slices.Contains(names, "nginx") || slices.Contains(names, "certbot") {
			return fmt.Errorf("a instalação automática de nginx e certbot funciona só em Debian/Ubuntu (%s); instale-os manualmente neste servidor", ReadOSRelease().name())
		}
		return fmt.Errorf("os bancos de dados em serviço são instalados só em Debian/Ubuntu (%s); escolha \"Contêiner\" para rodar o banco no Docker deste servidor", ReadOSRelease().name())
	}
	if slices.Contains(names, "nginx") {
		release, err := holdNginx(ctx, log)
		if err != nil {
			return err
		}
		defer release()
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
	if slices.Contains(names, "certbot") {
		// Its renewal timer was not started either while service starts were held.
		_ = runCmd(ctx, io.Discard, "systemctl", "enable", "--now", "certbot.timer")
	}
	if slices.Contains(names, "nginx") {
		return startNginx(ctx, log)
	}
	return nil
}

// Test hooks for the nginx install (explicit variables, like runCmd).
var (
	lookPath         = exec.LookPath
	policyRCPath     = "/usr/sbin/policy-rc.d"
	nginxDefaultSite = "/etc/nginx/sites-enabled/default"
	// dpkgStatus is the Status line of a package ("install ok installed"), "" when unknown.
	dpkgStatus = func(ctx context.Context, pkg string) string {
		out, _ := exec.CommandContext(ctx, "dpkg-query", "-W", "-f=${Status}", pkg).Output()
		return string(out)
	}
)

// nginxCmdTimeout bounds nginx -t, systemctl and dpkg --configure around the install.
const nginxCmdTimeout = 5 * time.Minute

// nginxBroken reports whether a failed install left the nginx package unpacked but not
// configured (dpkg "iF"/"iU"): its binary exists, yet apt refuses everything until it is fixed.
func nginxBroken(ctx context.Context) bool {
	s := dpkgStatus(ctx, "nginx")
	return strings.Contains(s, "half-configured") || strings.Contains(s, "unpacked") || strings.Contains(s, "half-installed")
}

// holdNginx prepares the nginx install. The package's postinst starts nginx with the
// distribution's default site, whose "listen [::]:80" fails where the kernel has no IPv6 and
// leaves dpkg half-configured: a policy-rc.d that answers 101 makes invoke-rc.d skip every
// service start until release runs (an existing policy-rc.d is someone else's and is left alone).
// A package left half-configured by an earlier attempt is finished here, under the same hold.
func holdNginx(ctx context.Context, log io.Writer) (release func(), err error) {
	release = func() {}
	f, err := os.OpenFile(policyRCPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o755)
	switch {
	case errors.Is(err, fs.ErrExist):
	case err != nil:
		return nil, fmt.Errorf("preparar a instalação do nginx (%s): %w", policyRCPath, err)
	default:
		_, werr := io.WriteString(f, "#!/bin/sh\n# BR Panel: instalando o nginx; removido ao terminar.\nexit 101\n")
		if cerr := f.Close(); werr == nil {
			werr = cerr
		}
		release = func() { _ = os.Remove(policyRCPath) }
		if werr != nil {
			release()
			return nil, fmt.Errorf("preparar a instalação do nginx (%s): %w", policyRCPath, werr)
		}
	}
	if nginxBroken(ctx) {
		fmt.Fprintln(log, "o nginx ficou meio instalado numa tentativa anterior: concluindo a configuração do dpkg")
		if err := dropDefaultSite(); err != nil {
			release()
			return nil, err
		}
		cctx, cancel := context.WithTimeout(ctx, nginxCmdTimeout)
		defer cancel()
		if err := runCmd(cctx, log, "env", "DEBIAN_FRONTEND=noninteractive", "dpkg", "--configure", "-a"); err != nil {
			release()
			return nil, fmt.Errorf("concluir a instalação interrompida do nginx (dpkg --configure -a): %w", err)
		}
	}
	return release, nil
}

// dropDefaultSite removes the distribution's default site (only its link in sites-enabled; the
// file in sites-available stays): the panel's vhosts are the only sites of this nginx.
func dropDefaultSite() error {
	if err := os.Remove(nginxDefaultSite); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("remover o site padrão do nginx: %w", err)
	}
	return nil
}

// startNginx checks the configuration of the fresh nginx and only then enables and (re)starts it.
func startNginx(ctx context.Context, log io.Writer) error {
	if err := dropDefaultSite(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, nginxCmdTimeout)
	defer cancel()
	if err := runCmd(ctx, log, "nginx", "-t"); err != nil {
		return fmt.Errorf("o nginx foi instalado, mas a configuração dele é inválida (veja o nginx -t acima); o serviço não foi ligado: %w", err)
	}
	if err := runCmd(ctx, log, "systemctl", "enable", "nginx"); err != nil {
		return fmt.Errorf("ligar o nginx: %w", err)
	}
	if err := runCmd(ctx, log, "systemctl", "reload-or-restart", "nginx"); err != nil {
		return fmt.Errorf("iniciar o nginx: %w", err)
	}
	return nil
}
