package docker

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/viniciusdev772/br_panel/internal/execx"
)

// Docker Engine on the RPM distributions, from Docker's own repositories
// (https://docs.docker.com/engine/install/centos/, /rhel/, /fedora/): the .repo file and the key
// come from download.docker.com, the key is checked against the fingerprint Docker publishes before
// rpm trusts it, and dnf then checks every package against it (gpgcheck=1 in the .repo file).
// Rocky, AlmaLinux and Oracle Linux use the CentOS repository, as Docker's guides do. Amazon Linux
// ships its own docker package.

// dockerRPMKeyFingerprint is the key that signs Docker's RPM repositories (centos, rhel, fedora).
const dockerRPMKeyFingerprint = "060A61C51B558A7F742B77AAC52FEB6B621E9F35"

// dockerPackages are the Engine with the two CLI plugins the panel uses (buildx, compose).
var dockerPackages = []string{"docker-ce", "docker-ce-cli", "containerd.io", "docker-buildx-plugin", "docker-compose-plugin"}

// aptOpts makes apt wait for the dpkg lock (held for minutes on a fresh server) and keep the
// configuration files it finds.
var aptOpts = []string{"-o", "DPkg::Lock::Timeout=600", "-o", "Acquire::Retries=3", "-o", "Dpkg::Options::=--force-confdef", "-o", "Dpkg::Options::=--force-confold"}

// rpmConflicts are packages Docker's guides ask to remove first. The installer never removes them.
var rpmConflicts = []string{"podman-docker", "docker", "docker-engine", "moby-engine"}

// RPMDistro is an RPM-based system the installer knows.
type RPMDistro struct {
	Repo string // folder at download.docker.com/linux: centos | rhel | fedora; "amzn" = the distribution's package
	Name string // for messages
}

// DetectRPMDistro reads the text of /etc/os-release for the RPM family.
func DetectRPMDistro(osRelease string) (RPMDistro, bool) {
	kv := map[string]string{}
	for _, line := range strings.Split(osRelease, "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(line), "=")
		if ok {
			kv[k] = strings.ToLower(strings.Trim(strings.TrimSpace(v), `"'`))
		}
	}
	name := kv["ID"]
	switch id := kv["ID"]; id {
	case "fedora":
		return RPMDistro{Repo: "fedora", Name: name}, true
	case "rhel":
		return RPMDistro{Repo: "rhel", Name: name}, true
	case "amzn":
		return RPMDistro{Repo: "amzn", Name: name}, true
	case "centos", "rocky", "almalinux", "ol":
		return RPMDistro{Repo: "centos", Name: name}, true
	}
	for _, l := range strings.Fields(kv["ID_LIKE"]) {
		if l == "rhel" || l == "centos" {
			return RPMDistro{Repo: "centos", Name: name}, true
		}
	}
	return RPMDistro{}, false
}

func (in *Installer) installRPM(ctx context.Context, d RPMDistro) error {
	log := in.log()
	mgr := "dnf"
	if _, err := exec.LookPath("dnf"); err != nil {
		mgr = "yum"
	}
	fmt.Fprintf(log, "Sistema: %s (pacotes RPM, %s)\n", d.Name, mgr)
	for _, pkg := range rpmConflicts {
		if d.Repo == "amzn" && pkg == "docker" {
			continue // Amazon's own package is the one installed below
		}
		if err := execx.RunOpts(ctx, io.Discard, execx.Opts{Capture: &bytes.Buffer{}}, "rpm", "-q", pkg); err == nil {
			return fmt.Errorf("o pacote %s já está instalado e conflita com o Docker; o painel não remove pacotes. Remova-o você mesmo (%s remove %s) e tente de novo", pkg, mgr, pkg)
		}
	}
	if d.Repo != "amzn" && in.officialScript(ctx) { // the script does not know Amazon Linux
		return in.configureAndStart(ctx)
	}
	if d.Repo == "amzn" {
		if err := execx.Run(ctx, log, mgr, "-y", "install", "docker"); err != nil {
			return fmt.Errorf("%s install docker: %w", mgr, err)
		}
		fmt.Fprintln(log, "O Amazon Linux não traz os plugins buildx e compose: apps de imagem pronta funcionam; para construir imagens, instale os plugins pelo guia oficial.")
		return in.configureAndStart(ctx)
	}
	base := "https://download.docker.com/linux/" + d.Repo
	key := in.p("/etc/pki/rpm-gpg/docker-ce.asc")
	if err := os.MkdirAll(filepath.Dir(key), 0o755); err != nil {
		return err
	}
	if err := execx.Run(ctx, log, "curl", "-fsSL", "--proto", "=https", "-o", key, base+"/gpg"); err != nil {
		return fmt.Errorf("baixar a chave do Docker: %w", err)
	}
	if err := in.checkKey(ctx, key, dockerRPMKeyFingerprint); err != nil {
		_ = os.Remove(key)
		return err
	}
	if err := execx.Run(ctx, log, "rpm", "--import", key); err != nil {
		return fmt.Errorf("rpm --import: %w", err)
	}
	repo := in.p("/etc/yum.repos.d/docker-ce.repo")
	if err := os.MkdirAll(filepath.Dir(repo), 0o755); err != nil {
		return err
	}
	if err := execx.Run(ctx, log, "curl", "-fsSL", "--proto", "=https", "-o", repo, base+"/docker-ce.repo"); err != nil {
		return fmt.Errorf("baixar o repositório do Docker: %w", err)
	}
	if b, err := os.ReadFile(repo); err != nil || !bytes.Contains(b, []byte("gpgcheck=1")) || !bytes.Contains(b, []byte("https://download.docker.com/")) {
		_ = os.Remove(repo)
		return errors.New("o arquivo do repositório do Docker veio diferente do esperado; a instalação foi interrompida")
	}
	if err := execx.Run(ctx, log, mgr, append([]string{"-y", "install"}, dockerPackages...)...); err != nil {
		return fmt.Errorf("%s install: %w", mgr, err)
	}
	return in.configureAndStart(ctx)
}
