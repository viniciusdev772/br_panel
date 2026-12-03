package docker

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/viniciusdev772/br_panel/internal/execx"
)

// dockerKeyFingerprint is the fingerprint Docker publishes for the key that signs download.docker.com.
const dockerKeyFingerprint = "9DC858229FC7DD38854AE2D88D81803C0EBFCD88"

// MinDockerVersion is the oldest Engine the panel works with.
const MinDockerVersion = "20.10"

// RecommendedMajor is the Engine major version the panel is tested with; older ones get a warning.
const RecommendedMajor = 28

// conflictingPackages are distribution packages that clash with docker-ce. The installer never
// removes them: it stops and says what to do.
var conflictingPackages = []string{"docker.io", "containerd.io", "containerd", "podman-docker"}

var suiteRe = regexp.MustCompile(`^[a-z][a-z0-9-]{1,30}$`)
var archRe = regexp.MustCompile(`^[a-z0-9]{2,20}$`)

// Distro is the Debian-family system the installer targets.
type Distro struct {
	ID    string // ubuntu | debian: the name of the folder at download.docker.com/linux
	Suite string // release codename (noble, bookworm)
}

// DetectDistro reads the text of /etc/os-release. Only Ubuntu, Debian and their derivatives
// (through ID_LIKE) are supported.
func DetectDistro(osRelease string) (Distro, error) {
	kv := map[string]string{}
	for _, line := range strings.Split(osRelease, "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok {
			continue
		}
		kv[k] = strings.Trim(strings.TrimSpace(v), `"'`)
	}
	ids := append([]string{kv["ID"]}, strings.Fields(kv["ID_LIKE"])...)
	var id string
	for _, want := range []string{"ubuntu", "debian"} {
		for _, have := range ids {
			if have == want {
				id = want
				break
			}
		}
		if id != "" {
			break
		}
	}
	if id == "" {
		return Distro{}, errors.New("a instalação automática do Docker funciona em Ubuntu e Debian e nas distribuições RPM (Fedora, RHEL, Rocky, AlmaLinux, CentOS, Amazon Linux); veja docs.docker.com/engine/install para o seu sistema e depois use o Docker existente")
	}
	suite := kv["VERSION_CODENAME"]
	if id == "ubuntu" && kv["UBUNTU_CODENAME"] != "" {
		suite = kv["UBUNTU_CODENAME"]
	}
	if !suiteRe.MatchString(suite) {
		return Distro{}, errors.New("não consegui descobrir o codinome da versão do sistema em /etc/os-release")
	}
	return Distro{ID: id, Suite: suite}, nil
}

// Sources renders the deb822 file that points apt at download.docker.com.
func (d Distro) Sources(arch, keyPath string) string {
	return fmt.Sprintf("Types: deb\nURIs: https://download.docker.com/linux/%s\nSuites: %s\nComponents: stable\nArchitectures: %s\nSigned-By: %s\n",
		d.ID, d.Suite, arch, keyPath)
}

// Installer installs Docker Engine from Docker's own apt repository. It never removes a package,
// never touches an Engine that already answers and never edits the docker group.
type Installer struct {
	Log io.Writer
	// Client returns the Engine client used to look for a running daemon and to verify the install.
	Client func() *Client
	// Root is prefixed to every path the installer writes ("" in production; a temp dir in tests).
	Root string
	// OSRelease overrides the path of os-release (tests).
	OSRelease string
	// Daemon writes daemon.json after the packages are in.
	Daemon DaemonApply
	// Wait is how long to wait for the daemon after the start; zero means 60 s.
	Wait time.Duration
}

func (in *Installer) log() io.Writer {
	if in.Log == nil {
		return io.Discard
	}
	return in.Log
}

func (in *Installer) p(path string) string { return in.Root + path }

// Existing is what an Engine that is already on the machine offers.
type Existing struct {
	Present        bool   // a docker binary or a socket that answers
	Running        bool   // the daemon answers
	Version        string // Engine version
	Compose        string
	Buildx         string
	Missing        []string // what the panel needs and is not there, in pt-BR
	VersionTooOld  bool
	BelowRecommend bool
}

// CheckExisting looks at the Docker already on the machine and reports what is missing. It never
// changes anything.
func CheckExisting(ctx context.Context, c *Client) Existing {
	var e Existing
	if _, err := exec.LookPath("docker"); err == nil {
		e.Present = true
	}
	if c != nil && c.SocketExists() {
		e.Present = true
	}
	if c == nil {
		return e
	}
	if _, err := c.Ping(ctx); err == nil {
		e.Running, e.Present = true, true
		if v, err := c.Version(ctx); err == nil {
			e.Version = v.Version
		}
	}
	if !e.Present {
		return e
	}
	if e.Running {
		if e.Version != "" && !VersionAtLeast(e.Version, MinDockerVersion) {
			e.VersionTooOld = true
			e.Missing = append(e.Missing, "Docker "+e.Version+" é antigo demais (mínimo "+MinDockerVersion+")")
		}
		if e.Version != "" && !VersionAtLeast(e.Version, fmt.Sprint(RecommendedMajor)) {
			e.BelowRecommend = true
		}
	} else {
		e.Missing = append(e.Missing, "o serviço do Docker não está respondendo (tente: systemctl start docker)")
	}
	if v, err := c.BuildxVersion(ctx); err == nil {
		e.Buildx = v
	} else {
		e.Missing = append(e.Missing, "plugin buildx (docker-buildx-plugin)")
	}
	if v, err := c.ComposeVersion(ctx); err == nil {
		e.Compose = v
	} else {
		e.Missing = append(e.Missing, "plugin compose (docker-compose-plugin)")
	}
	return e
}

// Report writes a short pt-BR summary of what CheckExisting found.
func (e Existing) Report(w io.Writer) {
	fmt.Fprintf(w, "Docker já instalado: versão %s, buildx %s, compose %s.\n", dash(e.Version), dash(e.Buildx), dash(e.Compose))
	if len(e.Missing) == 0 {
		fmt.Fprintln(w, "Nada a instalar: o painel usa o Docker existente.")
		return
	}
	fmt.Fprintln(w, "Falta ajustar no Docker existente (o painel não mexe nele):")
	for _, m := range e.Missing {
		fmt.Fprintln(w, "  - "+m)
	}
	fmt.Fprintln(w, "Guia oficial: https://docs.docker.com/engine/install/")
}

func dash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// Install runs the whole flow. It returns nil when an Engine already answered (nothing to do).
func (in *Installer) Install(ctx context.Context) error {
	log := in.log()
	var c *Client
	if in.Client != nil {
		c = in.Client()
	}
	if ex := CheckExisting(ctx, c); ex.Present {
		ex.Report(log)
		return nil
	}
	osr := in.OSRelease
	if osr == "" {
		osr = "/etc/os-release"
	}
	raw, err := os.ReadFile(osr)
	if err != nil {
		return fmt.Errorf("não consegui ler %s: %w", osr, err)
	}
	dist, err := DetectDistro(string(raw))
	if err != nil {
		if rd, ok := DetectRPMDistro(string(raw)); ok {
			return in.installRPM(ctx, rd)
		}
		return err
	}
	fmt.Fprintf(log, "Sistema: %s (%s)\n", dist.ID, dist.Suite)
	for _, pkg := range conflictingPackages {
		var out bytes.Buffer
		if err := execx.RunOpts(ctx, io.Discard, execx.Opts{Capture: &out}, "dpkg", "-s", pkg); err == nil && strings.Contains(out.String(), "install ok installed") {
			return fmt.Errorf("o pacote %s já está instalado e conflita com o docker-ce; o painel não remove pacotes. Remova-o você mesmo (apt-get remove %s) ou instale o Docker pelo guia oficial e use o Docker existente", pkg, pkg)
		}
	}
	if in.officialScript(ctx) {
		return in.configureAndStart(ctx)
	}
	keyring := "/etc/apt/keyrings/docker.asc"
	steps := [][]string{
		append(append([]string{"apt-get"}, aptOpts...), "update"),
		append(append([]string{"apt-get"}, aptOpts...), "install", "-y", "ca-certificates", "curl", "gnupg"),
		{"install", "-m", "0755", "-d", in.p("/etc/apt/keyrings")},
		{"curl", "-fsSL", "-o", in.p(keyring), "https://download.docker.com/linux/" + dist.ID + "/gpg"},
	}
	for _, s := range steps {
		if err := execx.Run(ctx, log, s[0], s[1:]...); err != nil {
			return fmt.Errorf("%s: %w", s[0], err)
		}
	}
	if err := in.checkFingerprint(ctx, in.p(keyring)); err != nil {
		_ = os.Remove(in.p(keyring))
		return err
	}
	if err := execx.Run(ctx, log, "chmod", "a+r", in.p(keyring)); err != nil {
		return fmt.Errorf("chmod: %w", err)
	}
	var arch bytes.Buffer
	if err := execx.RunOpts(ctx, io.Discard, execx.Opts{Capture: &arch}, "dpkg", "--print-architecture"); err != nil {
		return fmt.Errorf("dpkg --print-architecture: %w", err)
	}
	a := strings.TrimSpace(arch.String())
	if !archRe.MatchString(a) {
		return fmt.Errorf("arquitetura inesperada: %q", a)
	}
	src := in.p("/etc/apt/sources.list.d/docker.sources")
	if err := os.MkdirAll(filepath.Dir(src), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(src, []byte(dist.Sources(a, keyring)), 0o644); err != nil {
		return err
	}
	fmt.Fprintln(log, "Gravado "+src)
	for _, s := range [][]string{
		append(append([]string{"apt-get"}, aptOpts...), "update"),
		append(append([]string{"apt-get"}, aptOpts...), append([]string{"install", "-y"}, dockerPackages...)...),
	} {
		if err := execx.Run(ctx, log, s[0], s[1:]...); err != nil {
			return fmt.Errorf("%s: %w", s[0], err)
		}
	}
	return in.configureAndStart(ctx)
}

// checkFingerprint aborts unless the downloaded key is Docker's.
func (in *Installer) checkFingerprint(ctx context.Context, key string) error {
	return in.checkKey(ctx, key, dockerKeyFingerprint)
}

// checkKey aborts unless the key file carries the fingerprint want.
func (in *Installer) checkKey(ctx context.Context, key, want string) error {
	var out bytes.Buffer
	if err := execx.RunOpts(ctx, in.log(), execx.Opts{Capture: &out}, "gpg", "--show-keys", "--with-colons", key); err != nil {
		return fmt.Errorf("gpg: %w", err)
	}
	for _, line := range strings.Split(out.String(), "\n") {
		f := strings.Split(line, ":")
		if len(f) > 9 && f[0] == "fpr" {
			if strings.EqualFold(f[9], want) {
				fmt.Fprintln(in.log(), "Impressão digital da chave do Docker conferida.")
				return nil
			}
			return fmt.Errorf("a chave baixada tem a impressão digital %s, diferente da publicada pelo Docker; a instalação foi interrompida e a chave removida", f[9])
		}
	}
	return errors.New("não encontrei a impressão digital na chave baixada; a instalação foi interrompida")
}

func (in *Installer) configureAndStart(ctx context.Context) error {
	log := in.log()
	d := in.Daemon
	if d.Log == nil {
		d.Log = log
	}
	if d.Path == "" {
		d.Path = in.p(DefaultDaemonPath)
	}
	used := HostPrefixes()
	opts := DaemonOpts{KeepGB: KeepStorageGB(in.p("/var/lib"))}
	if p, ok := PickPool(used); ok {
		opts.Pool = p
	}
	cur, err := d.Read()
	if err != nil {
		return err
	}
	if hasKey(cur, "default-address-pools") {
		opts.Pool = netip.Prefix{}
	}
	merged, changes, err := MergeDaemonConfig(cur, WantedDaemonConfig(opts))
	if err != nil {
		return err
	}
	if len(changes) > 0 {
		if _, err := d.Write(ctx, merged); err != nil {
			return err
		}
		fmt.Fprintln(log, "daemon.json: adicionado "+strings.Join(changes, ", "))
	}
	if err := execx.Run(ctx, log, "systemctl", "enable", "--now", "docker"); err != nil {
		return fmt.Errorf("systemctl enable --now docker: %w", err)
	}
	if len(changes) > 0 {
		// A fresh install has no containers, so a restart is safe and makes every key effective.
		if err := Restart(ctx, log); err != nil {
			return fmt.Errorf("systemctl restart docker: %w", err)
		}
	}
	return in.verify(ctx)
}

func hasKey(b []byte, key string) bool {
	return bytes.Contains(b, []byte(`"`+key+`"`))
}

// verify waits for the daemon and checks the plugins.
func (in *Installer) verify(ctx context.Context) error {
	wait := in.Wait
	if wait == 0 {
		wait = 60 * time.Second
	}
	var c *Client
	if in.Client != nil {
		c = in.Client()
	}
	if c == nil {
		return nil
	}
	deadline := time.Now().Add(wait)
	for {
		if _, err := c.Ping(ctx); err == nil {
			break
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			return errors.New("o Docker foi instalado mas não respondeu no tempo esperado; veja: systemctl status docker")
		}
		time.Sleep(500 * time.Millisecond)
	}
	var missing []string
	if _, err := c.ComposeVersion(ctx); err != nil {
		missing = append(missing, "compose")
	}
	if _, err := c.BuildxVersion(ctx); err != nil {
		missing = append(missing, "buildx")
	}
	if len(missing) > 0 {
		return fmt.Errorf("o Docker respondeu, mas falta o plugin %s", strings.Join(missing, " e "))
	}
	fmt.Fprintln(in.log(), "Docker instalado e funcionando.")
	return nil
}

// ---- cloud metadata block ----

// MetadataUnitName is the oneshot unit that keeps a DOCKER-USER rule dropping the cloud metadata
// address for containers.
const MetadataUnitName = "brpanel-docker-metadata.service"

// MetadataUnit is the text of that unit. PartOf=docker.service re-runs it whenever Docker
// restarts (which recreates the DOCKER-USER chain).
func MetadataUnit() string {
	return `[Unit]
Description=BR Panel: bloqueia o endereço de metadados da nuvem para contêineres
After=docker.service
PartOf=docker.service

[Service]
Type=oneshot
RemainAfterExit=yes
ExecStart=/bin/sh -c 'iptables -C DOCKER-USER -d 169.254.169.254 -j DROP 2>/dev/null || iptables -I DOCKER-USER -d 169.254.169.254 -j DROP'
ExecStop=/bin/sh -c 'iptables -D DOCKER-USER -d 169.254.169.254 -j DROP 2>/dev/null || true'

[Install]
WantedBy=multi-user.target docker.service
`
}

// SetBlockMetadata installs (on) or removes (off) the metadata-block unit in unitDir.
func SetBlockMetadata(ctx context.Context, log io.Writer, unitDir string, on bool) error {
	path := filepath.Join(unitDir, MetadataUnitName)
	if !on {
		if _, err := os.Stat(path); err != nil {
			return nil
		}
		_ = execx.Run(ctx, log, "systemctl", "disable", "--now", MetadataUnitName)
		if err := os.Remove(path); err != nil {
			return err
		}
		return execx.Run(ctx, log, "systemctl", "daemon-reload")
	}
	if err := os.WriteFile(path, []byte(MetadataUnit()), 0o644); err != nil {
		return err
	}
	if err := execx.Run(ctx, log, "systemctl", "daemon-reload"); err != nil {
		return err
	}
	return execx.Run(ctx, log, "systemctl", "enable", "--now", MetadataUnitName)
}
