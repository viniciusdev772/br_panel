package node

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Installing distribution packages on a server the panel has never seen. A fresh VPS is hostile in
// ordinary ways: the package lists were never downloaded (apt answers "Unable to locate package"),
// cloud-init or unattended-upgrades hold the dpkg lock for the first minutes, the package sits in a
// repository that is off by default (Ubuntu universe, EPEL), or the server is not Debian at all.
// SysPkgs handles those with the distribution's own package manager and its own signed
// repositories; nothing is downloaded around it. Package names come from fixed lists in the code.

// OSRelease is the part of /etc/os-release the installers need.
type OSRelease struct {
	ID       string // debian, ubuntu, fedora, rocky, amzn…
	Like     string // ID_LIKE: "debian", "rhel centos fedora"…
	Version  string // VERSION_ID: "24.04", "9.4", "2023"
	Codename string // VERSION_CODENAME: "noble", "bookworm"
	Pretty   string // PRETTY_NAME, for messages
}

// ReadOSRelease parses /etc/os-release; a missing file gives the zero value.
func ReadOSRelease() OSRelease {
	b, err := os.ReadFile(osReleasePath)
	if err != nil {
		return OSRelease{}
	}
	return ParseOSRelease(string(b))
}

// ParseOSRelease reads the KEY=value lines of an os-release file.
func ParseOSRelease(s string) OSRelease {
	var o OSRelease
	sc := bufio.NewScanner(strings.NewReader(s))
	for sc.Scan() {
		k, v, ok := strings.Cut(strings.TrimSpace(sc.Text()), "=")
		if !ok {
			continue
		}
		v = strings.Trim(v, `"'`)
		switch k {
		case "ID":
			o.ID = strings.ToLower(v)
		case "ID_LIKE":
			o.Like = strings.ToLower(v)
		case "VERSION_ID":
			o.Version = v
		case "VERSION_CODENAME":
			o.Codename = v
		case "PRETTY_NAME":
			o.Pretty = v
		}
	}
	return o
}

// Is tells whether the distribution is one of ids, by its own ID or by ID_LIKE.
func (o OSRelease) Is(ids ...string) bool {
	like := strings.Fields(o.Like)
	for _, id := range ids {
		if o.ID == id {
			return true
		}
		for _, l := range like {
			if l == id {
				return true
			}
		}
	}
	return false
}

// Major is the first number of VERSION_ID ("9.4" → "9"), "" when it is not a plain number.
func (o OSRelease) Major() string {
	m, _, _ := strings.Cut(o.Version, ".")
	if !majorRe.MatchString(m) {
		return ""
	}
	return m
}

var majorRe = regexp.MustCompile(`^[0-9]{1,4}$`)

func (o OSRelease) name() string {
	if o.Pretty != "" {
		return o.Pretty
	}
	if o.ID != "" {
		return o.ID + " " + o.Version
	}
	return "este sistema"
}

// PkgNames is one set of packages under the name each package manager knows it by. An empty list
// means the manager has no such package.
type PkgNames struct {
	Apt, Dnf, Zypper, Apk, Pacman []string
}

// SysPkgs installs distribution packages on one machine.
type SysPkgs struct {
	// Log receives the commands and their output.
	Log io.Writer
	// Run runs a command and returns its combined output; the error says how it ended.
	Run func(ctx context.Context, name string, args ...string) (string, error)
	// LookPath finds a program (exec.LookPath).
	LookPath func(string) (string, error)
	// OS describes the system (ReadOSRelease).
	OS func() OSRelease
	// Wait sleeps between retries; nil sleeps for real.
	Wait func(time.Duration)
}

// LocalSysPkgs is SysPkgs for this machine, echoing to log.
func LocalSysPkgs(log io.Writer) SysPkgs {
	if log == nil {
		log = io.Discard
	}
	return SysPkgs{
		Log: log,
		Run: func(ctx context.Context, name string, args ...string) (string, error) {
			fmt.Fprintf(log, "$ %s %s\n", name, strings.Join(args, " "))
			var out bytes.Buffer
			c := exec.CommandContext(ctx, name, args...)
			w := io.MultiWriter(&out, log)
			c.Stdout, c.Stderr = w, w
			c.Env = sysEnv
			err := c.Run()
			return out.String(), err
		},
		LookPath: exec.LookPath,
		OS:       ReadOSRelease,
	}
}

// sysEnv is the environment of package managers: no prompts, untranslated messages (the installer
// reads them), a PATH that holds the system tools even when the panel's own is short.
var sysEnv = []string{
	"PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin",
	"DEBIAN_FRONTEND=noninteractive", "LANG=C", "LC_ALL=C", "HOME=/root",
}

// aptOpts makes apt wait for the dpkg lock instead of failing (cloud-init and unattended-upgrades
// hold it on a fresh server) and retry downloads. Older apt ignores options it does not know.
var aptOpts = []string{"-o", "DPkg::Lock::Timeout=600", "-o", "Acquire::Retries=3", "-o", "Dpkg::Options::=--force-confdef", "-o", "Dpkg::Options::=--force-confold"}

// Manager names the package manager of this machine ("" when none is known).
func (s SysPkgs) Manager() string {
	for _, m := range []string{"apt-get", "dnf", "yum", "zypper", "apk", "pacman"} {
		if _, err := s.LookPath(m); err == nil {
			return m
		}
	}
	return ""
}

// ErrNoPackageManager is the answer on a system without any known package manager.
var ErrNoPackageManager = errors.New("este servidor não tem apt, dnf, yum, zypper, apk nem pacman")

// Install installs the packages p names for this machine's package manager, refreshing the package
// lists first and turning on the repository the package usually lives in when it is not found.
func (s SysPkgs) Install(ctx context.Context, p PkgNames) error {
	osr := s.OS()
	switch mgr := s.Manager(); mgr {
	case "apt-get":
		return s.aptInstall(ctx, osr, p.Apt)
	case "dnf", "yum":
		return s.rpmInstall(ctx, mgr, osr, p.Dnf)
	case "zypper":
		if len(p.Zypper) == 0 {
			return s.missing(osr)
		}
		if _, err := s.Run(ctx, "zypper", "--non-interactive", "--gpg-auto-import-keys", "refresh"); err != nil {
			return s.failed(osr, err)
		}
		_, err := s.Run(ctx, "zypper", append([]string{"--non-interactive", "install", "--no-recommends"}, p.Zypper...)...)
		return s.failed(osr, err)
	case "apk":
		if len(p.Apk) == 0 {
			return s.missing(osr)
		}
		_, err := s.Run(ctx, "apk", append([]string{"add", "--no-cache"}, p.Apk...)...)
		return s.failed(osr, err)
	case "pacman":
		if len(p.Pacman) == 0 {
			return s.missing(osr)
		}
		_, err := s.Run(ctx, "pacman", append([]string{"-Sy", "--noconfirm", "--needed"}, p.Pacman...)...)
		return s.failed(osr, err)
	default:
		return fmt.Errorf("%s: %w", osr.name(), ErrNoPackageManager)
	}
}

// AptUpdate refreshes the apt package lists, retrying once (a mirror being synced fails briefly).
func (s SysPkgs) AptUpdate(ctx context.Context) error {
	var err error
	for i := 0; i < 2; i++ {
		if _, err = s.Run(ctx, "apt-get", append(append([]string{}, aptOpts...), "update")...); err == nil {
			return nil
		}
		s.wait(10 * time.Second)
	}
	return fmt.Errorf("apt-get update: %w", err)
}

// AptInstall installs packages with apt, without updating the lists first (see Install).
func (s SysPkgs) AptInstall(ctx context.Context, pkgs ...string) (string, error) {
	args := append(append([]string{}, aptOpts...), "install", "-y", "-q", "--no-install-recommends")
	return s.Run(ctx, "apt-get", append(args, pkgs...)...)
}

func (s SysPkgs) aptInstall(ctx context.Context, osr OSRelease, pkgs []string) error {
	if len(pkgs) == 0 {
		return s.missing(osr)
	}
	if err := s.AptUpdate(ctx); err != nil {
		return s.failed(osr, err)
	}
	out, err := s.AptInstall(ctx, pkgs...)
	if err == nil {
		return nil
	}
	if notFound(out, err) && osr.Is("ubuntu") {
		// The package may be in "universe", off in some minimal and cloud images.
		if _, aerr := s.LookPath("add-apt-repository"); aerr == nil {
			fmt.Fprintln(s.Log, "pacote não encontrado: ligando o repositório universe do Ubuntu")
			if _, uerr := s.Run(ctx, "add-apt-repository", "-y", "universe"); uerr == nil && s.AptUpdate(ctx) == nil {
				_, err = s.AptInstall(ctx, pkgs...)
			}
		}
	}
	if err != nil && notFound(out, err) && osr.Is("debian") && !osr.Is("ubuntu") {
		if m, cerr := strconv.Atoi(osr.Major()); cerr == nil && m < 11 {
			return fmt.Errorf("%s é antigo demais para este pacote (o Debian 10 já não recebe atualizações): atualize o servidor para o Debian 12 e tente de novo", osr.name())
		}
	}
	return s.failed(osr, err)
}

// rpmInstall is dnf/yum: the package is tried as is, then with EPEL on the RHEL family.
func (s SysPkgs) rpmInstall(ctx context.Context, mgr string, osr OSRelease, pkgs []string) error {
	if len(pkgs) == 0 {
		return s.missing(osr)
	}
	install := func() (string, error) { return s.Run(ctx, mgr, append([]string{"-y", "install"}, pkgs...)...) }
	out, err := install()
	if err == nil {
		return nil
	}
	if !notFound(out, err) || (osr.ID == "fedora") {
		return s.failed(osr, err)
	}
	fmt.Fprintln(s.Log, "pacote não encontrado: ligando o repositório EPEL")
	if eerr := s.enableEPEL(ctx, mgr, osr); eerr != nil {
		return s.failed(osr, errors.Join(err, eerr))
	}
	_, err = install()
	return s.failed(osr, err)
}

// enableEPEL turns on Extra Packages for Enterprise Linux the way each distribution documents it.
func (s SysPkgs) enableEPEL(ctx context.Context, mgr string, osr OSRelease) error {
	switch {
	case osr.ID == "amzn" && osr.Major() == "2":
		_, err := s.Run(ctx, "amazon-linux-extras", "install", "-y", "epel")
		return err
	case osr.ID == "amzn":
		return errors.New("o Amazon Linux 2023 não usa o EPEL")
	}
	if _, err := s.Run(ctx, mgr, "-y", "install", "epel-release"); err == nil {
		return nil
	}
	// RHEL itself has no epel-release package: the Fedora project publishes it (signed RPM).
	m := osr.Major()
	if m == "" {
		return errors.New("versão do sistema desconhecida")
	}
	_, err := s.Run(ctx, mgr, "-y", "install", "https://dl.fedoraproject.org/pub/epel/epel-release-latest-"+m+".noarch.rpm")
	return err
}

func (s SysPkgs) wait(d time.Duration) {
	if s.Wait != nil {
		s.Wait(d)
		return
	}
	time.Sleep(d)
}

func (s SysPkgs) missing(osr OSRelease) error {
	return fmt.Errorf("o painel ainda não sabe instalar isto em %s", osr.name())
}

func (s SysPkgs) failed(osr OSRelease, err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("a instalação falhou em %s: %w", osr.name(), err)
}

// notFound tells a package missing from the configured repositories apart from other failures.
func notFound(out string, err error) bool {
	s := out
	if err != nil {
		s += err.Error()
	}
	for _, m := range []string{"Unable to locate package", "has no installation candidate", "No match for argument", "No package ", "nothing provides", "not found in package names"} {
		if strings.Contains(s, m) {
			return true
		}
	}
	return false
}
