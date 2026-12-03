package node

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// fakeDistro is a machine with one package manager, packages that exist only once a repository is
// turned on, and a record of every command.
type fakeDistro struct {
	osr       OSRelease
	have      map[string]bool // programs on the PATH
	repoOn    bool            // universe/EPEL turned on
	needsRepo bool            // the package lives in that repository
	gone      bool            // the package exists nowhere
	listsOK   bool            // apt lists downloaded
	failUpd   int             // apt-get update failures before it works
	calls     []string
}

func (f *fakeDistro) pkgs() SysPkgs {
	return SysPkgs{
		Log: &strings.Builder{},
		Run: f.run,
		LookPath: func(p string) (string, error) {
			if f.have[p] {
				return "/usr/bin/" + p, nil
			}
			return "", errors.New("não achou")
		},
		OS:   func() OSRelease { return f.osr },
		Wait: func(time.Duration) {},
	}
}

func (f *fakeDistro) run(_ context.Context, name string, args ...string) (string, error) {
	line := name + " " + strings.Join(args, " ")
	f.calls = append(f.calls, line)
	switch {
	case strings.HasSuffix(line, " update") && name == "apt-get":
		if f.failUpd > 0 {
			f.failUpd--
			return "Temporary failure resolving", errors.New("exit status 100")
		}
		f.listsOK = true
	case name == "add-apt-repository", strings.Contains(line, "epel"), name == "amazon-linux-extras":
		if strings.HasSuffix(line, "install epel-release") && f.osr.ID == "rhel" {
			return "No match for argument: epel-release", errors.New("exit status 1")
		}
		f.repoOn = true
	case strings.Contains(line, " install"), name == "apk", name == "pacman":
		if name == "apt-get" && !f.listsOK || f.gone || f.needsRepo && !f.repoOn {
			if name == "apt-get" {
				return "E: Unable to locate package wireguard-tools", errors.New("exit status 100")
			}
			return "No match for argument: wireguard-tools", errors.New("exit status 1")
		}
	}
	return "ok", nil
}

func (f *fakeDistro) joined() string { return strings.Join(f.calls, "\n") }

func TestSysPkgsFreshUbuntuRefreshesListsAndWaitsForTheLock(t *testing.T) {
	f := &fakeDistro{osr: OSRelease{ID: "ubuntu", Like: "debian", Version: "24.04"}, have: map[string]bool{"apt-get": true}, failUpd: 1}
	if err := f.pkgs().Install(context.Background(), wgPackages); err != nil {
		t.Fatalf("%v\n%s", err, f.joined())
	}
	if !strings.Contains(f.calls[0], "DPkg::Lock::Timeout=600") || strings.Count(f.joined(), " update") != 2 {
		t.Fatalf("o update deveria esperar a trava e tentar de novo:\n%s", f.joined())
	}
}

func TestSysPkgsUbuntuTurnsOnUniverse(t *testing.T) {
	f := &fakeDistro{osr: OSRelease{ID: "ubuntu", Like: "debian", Version: "22.04"}, have: map[string]bool{"apt-get": true, "add-apt-repository": true}, needsRepo: true}
	if err := f.pkgs().Install(context.Background(), wgPackages); err != nil {
		t.Fatalf("%v\n%s", err, f.joined())
	}
	if !strings.Contains(f.joined(), "add-apt-repository -y universe") {
		t.Fatalf("deveria ligar o universe:\n%s", f.joined())
	}
}

func TestSysPkgsRHELFamilyTurnsOnEPEL(t *testing.T) {
	for _, c := range []struct {
		osr  OSRelease
		want string
	}{
		{OSRelease{ID: "rocky", Like: "rhel centos fedora", Version: "9.4"}, "dnf -y install epel-release"},
		{OSRelease{ID: "rhel", Like: "fedora", Version: "9.4"}, "epel-release-latest-9.noarch.rpm"},
		{OSRelease{ID: "amzn", Like: "centos rhel fedora", Version: "2"}, "amazon-linux-extras install -y epel"},
	} {
		have := map[string]bool{"dnf": true}
		if c.osr.Version == "2" {
			have = map[string]bool{"yum": true}
		}
		f := &fakeDistro{osr: c.osr, have: have, needsRepo: true}
		if err := f.pkgs().Install(context.Background(), wgPackages); err != nil {
			t.Errorf("%s: %v\n%s", c.osr.ID, err, f.joined())
		}
		if !strings.Contains(f.joined(), c.want) {
			t.Errorf("%s: esperava %q:\n%s", c.osr.ID, c.want, f.joined())
		}
	}
}

func TestSysPkgsOtherManagersAndClearFailures(t *testing.T) {
	ctx := context.Background()
	for _, m := range []string{"zypper", "apk", "pacman"} {
		f := &fakeDistro{osr: OSRelease{ID: m}, have: map[string]bool{m: true}}
		if err := f.pkgs().Install(ctx, wgPackages); err != nil || !strings.Contains(f.joined(), "wireguard-tools") {
			t.Errorf("%s: %v\n%s", m, err, f.joined())
		}
	}
	// No package manager at all.
	f := &fakeDistro{osr: OSRelease{Pretty: "Sistema X"}, have: map[string]bool{}}
	if err := f.pkgs().Install(ctx, wgPackages); !errors.Is(err, ErrNoPackageManager) || !strings.Contains(err.Error(), "Sistema X") {
		t.Errorf("sem gerenciador: %v", err)
	}
	// Debian 10: the package is not there; the message says what to do.
	f = &fakeDistro{osr: OSRelease{ID: "debian", Version: "10", Pretty: "Debian GNU/Linux 10 (buster)"}, have: map[string]bool{"apt-get": true}, gone: true}
	if err := f.pkgs().Install(ctx, wgPackages); err == nil || !strings.Contains(err.Error(), "Debian 12") {
		t.Errorf("debian 10: %v", err)
	}
	// Amazon Linux 2023 without the package: the error names the system, never pretends.
	f = &fakeDistro{osr: OSRelease{ID: "amzn", Like: "fedora", Version: "2023", Pretty: "Amazon Linux 2023"}, have: map[string]bool{"dnf": true}, gone: true}
	if err := f.pkgs().Install(ctx, wgPackages); err == nil || !strings.Contains(err.Error(), "Amazon Linux 2023") {
		t.Errorf("amzn 2023: %v", err)
	}
	// A manager without a name for the package.
	f = &fakeDistro{osr: OSRelease{ID: "alpine"}, have: map[string]bool{"apk": true}}
	if err := f.pkgs().Install(ctx, PkgNames{Apt: []string{"x"}}); err == nil {
		t.Error("sem nome de pacote para o apk deveria falhar")
	}
}

func TestParseOSRelease(t *testing.T) {
	o := ParseOSRelease("NAME=\"Rocky Linux\"\nID=\"rocky\"\nID_LIKE=\"rhel centos fedora\"\nVERSION_ID=\"9.4\"\nPRETTY_NAME=\"Rocky Linux 9.4 (Blue Onyx)\"\n")
	if o.ID != "rocky" || !o.Is("rhel") || o.Is("debian") || o.Major() != "9" || o.Pretty != "Rocky Linux 9.4 (Blue Onyx)" {
		t.Fatalf("%+v", o)
	}
	if (OSRelease{Version: "9; rm -rf /"}).Major() != "" {
		t.Fatal("versão maliciosa não pode virar parte de uma URL")
	}
}
