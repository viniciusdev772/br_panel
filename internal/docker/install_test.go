package docker

import (
	"bytes"
	"context"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const ubuntuRelease = `NAME="Ubuntu"
VERSION="24.04 LTS (Noble Numbat)"
ID=ubuntu
ID_LIKE=debian
VERSION_CODENAME=noble
UBUNTU_CODENAME=noble
`

const debianRelease = `PRETTY_NAME="Debian GNU/Linux 12 (bookworm)"
ID=debian
VERSION_CODENAME=bookworm
`

func TestDetectDistro(t *testing.T) {
	cases := []struct {
		in      string
		id, ste string
		err     bool
	}{
		{ubuntuRelease, "ubuntu", "noble", false},
		{debianRelease, "debian", "bookworm", false},
		{"ID=linuxmint\nID_LIKE=\"ubuntu debian\"\nVERSION_CODENAME=wilma\nUBUNTU_CODENAME=noble\n", "ubuntu", "noble", false},
		{"ID=raspbian\nID_LIKE=debian\nVERSION_CODENAME=bookworm\n", "debian", "bookworm", false},
		{"ID=fedora\nVERSION_CODENAME=\n", "", "", true},
		{"ID=alpine\n", "", "", true},
		{"ID=debian\n", "", "", true}, // no codename
		{"ID=debian\nVERSION_CODENAME=\"x; rm -rf /\"\n", "", "", true},
	}
	for _, c := range cases {
		d, err := DetectDistro(c.in)
		if (err != nil) != c.err || d.ID != c.id || d.Suite != c.ste {
			t.Errorf("%q: %+v %v", c.in, d, err)
		}
	}
}

func TestSourcesDeb822(t *testing.T) {
	got := Distro{ID: "ubuntu", Suite: "noble"}.Sources("amd64", "/etc/apt/keyrings/docker.asc")
	want := "Types: deb\nURIs: https://download.docker.com/linux/ubuntu\nSuites: noble\nComponents: stable\nArchitectures: amd64\nSigned-By: /etc/apt/keyrings/docker.asc\n"
	if got != want {
		t.Errorf("got\n%s", got)
	}
}

// shims builds a PATH holding only fake commands that log their argv.
type shims struct {
	dir, calls string
}

func newShims(t *testing.T, body map[string]string) shims {
	t.Helper()
	dir := t.TempDir()
	calls := filepath.Join(dir, "calls")
	for name, extra := range body {
		script := "#!/bin/sh\necho \"" + name + " $*\" >> " + calls + "\n" + extra + "\n"
		if err := os.WriteFile(filepath.Join(dir, name), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir)
	return shims{dir, calls}
}

func (s shims) log() []string {
	b, _ := os.ReadFile(s.calls)
	return strings.Split(strings.TrimSpace(string(b)), "\n")
}

func fingerprintLine(fp string) string {
	return "echo 'pub:-:4096:1:8D81803C0EBFCD88:1:::-:::scESC::::::23::0:'; echo 'fpr:::::::::" + fp + ":'"
}

func installShims(t *testing.T, fp string, extra map[string]string) shims {
	b := map[string]string{
		"apt-get": "", "install": "", "chmod": "", "systemctl": "",
		"curl":    "while [ $# -gt 0 ]; do [ \"$1\" = -o ] && echo key > \"$2\"; shift; done",
		"gpg":     fingerprintLine(fp),
		"dpkg":    "case \"$1\" in --print-architecture) echo amd64;; -s) exit 1;; esac",
		"dockerd": "",
	}
	for k, v := range extra {
		b[k] = v
	}
	return newShims(t, b)
}

func fakeInstaller(t *testing.T, root string, osr string, buf *bytes.Buffer) *Installer {
	t.Helper()
	osPath := filepath.Join(root, "os-release")
	if err := os.WriteFile(osPath, []byte(osr), 0o644); err != nil {
		t.Fatal(err)
	}
	return &Installer{
		Log: buf, Root: root, OSRelease: osPath,
		Client: func() *Client { return New(filepath.Join(root, "nenhum.sock")) },
		Daemon: DaemonApply{Dockerd: "dockerd"},
		Wait:   time.Millisecond,
	}
}

func TestInstallArgvSequenceAndFiles(t *testing.T) {
	sh := installShims(t, dockerKeyFingerprint, nil)
	root := t.TempDir()
	var buf bytes.Buffer
	in := fakeInstaller(t, root, ubuntuRelease, &buf)
	// the Engine never comes up in the test: the flow must get as far as verification
	err := in.Install(context.Background())
	if err == nil || !strings.Contains(err.Error(), "não respondeu") {
		t.Fatalf("err = %v\n%s", err, buf.String())
	}
	got := strings.Join(sh.log(), "\n")
	order := []string{
		"dpkg -s docker.io", "dpkg -s containerd.io", "dpkg -s containerd", "dpkg -s podman-docker",
		"DPkg::Lock::Timeout=600", "--force-confold update", "--force-confold install -y ca-certificates curl gnupg",
		"install -m 0755 -d " + root + "/etc/apt/keyrings",
		"curl -fsSL -o " + root + "/etc/apt/keyrings/docker.asc https://download.docker.com/linux/ubuntu/gpg",
		"gpg --show-keys --with-colons " + root + "/etc/apt/keyrings/docker.asc",
		"chmod a+r " + root + "/etc/apt/keyrings/docker.asc",
		"dpkg --print-architecture",
		"--force-confold update",
		"--force-confold install -y docker-ce docker-ce-cli containerd.io docker-buildx-plugin docker-compose-plugin",
		"dockerd --validate",
		"systemctl enable --now docker",
		"systemctl restart docker",
	}
	pos := 0
	for _, want := range order {
		i := strings.Index(got[pos:], want)
		if i < 0 {
			t.Fatalf("faltou %q (na ordem) em:\n%s", want, got)
		}
		pos += i + len(want)
	}
	if strings.Contains(got, "remove") || strings.Contains(got, "purge") {
		t.Errorf("o instalador nunca remove pacotes:\n%s", got)
	}
	src, _ := os.ReadFile(root + "/etc/apt/sources.list.d/docker.sources")
	if want := "Types: deb\nURIs: https://download.docker.com/linux/ubuntu\nSuites: noble\nComponents: stable\nArchitectures: amd64\nSigned-By: /etc/apt/keyrings/docker.asc\n"; string(src) != want {
		t.Errorf("docker.sources = %q", src)
	}
	dj, _ := os.ReadFile(root + "/etc/docker/daemon.json")
	if !strings.Contains(string(dj), `"live-restore": true`) {
		t.Errorf("daemon.json = %s", dj)
	}
}

func TestInstallDebianSources(t *testing.T) {
	installShims(t, dockerKeyFingerprint, nil)
	root := t.TempDir()
	in := fakeInstaller(t, root, debianRelease, &bytes.Buffer{})
	_ = in.Install(context.Background())
	src, _ := os.ReadFile(root + "/etc/apt/sources.list.d/docker.sources")
	if !strings.Contains(string(src), "linux/debian") || !strings.Contains(string(src), "Suites: bookworm") {
		t.Errorf("docker.sources = %q", src)
	}
}

func TestInstallAbortsOnFingerprintMismatch(t *testing.T) {
	sh := installShims(t, "0000000000000000000000000000000000000000", nil)
	root := t.TempDir()
	in := fakeInstaller(t, root, ubuntuRelease, &bytes.Buffer{})
	err := in.Install(context.Background())
	if err == nil || !strings.Contains(err.Error(), "impressão digital") {
		t.Fatalf("err = %v", err)
	}
	got := strings.Join(sh.log(), "\n")
	if strings.Contains(got, "docker-ce") || strings.Contains(got, "chmod") {
		t.Errorf("nada deveria rodar depois da chave errada:\n%s", got)
	}
	if _, err := os.Stat(root + "/etc/apt/keyrings/docker.asc"); err == nil {
		t.Error("a chave errada deve ser apagada")
	}
	if _, err := os.Stat(root + "/etc/apt/sources.list.d/docker.sources"); err == nil {
		t.Error("o repositório não pode ser configurado")
	}
}

func TestInstallRefusesConflictingPackageWithoutRemoving(t *testing.T) {
	sh := installShims(t, dockerKeyFingerprint, map[string]string{
		"dpkg": "case \"$*\" in '-s docker.io') echo 'Status: install ok installed';; '--print-architecture') echo amd64;; *) exit 1;; esac",
	})
	in := fakeInstaller(t, t.TempDir(), ubuntuRelease, &bytes.Buffer{})
	err := in.Install(context.Background())
	if err == nil || !strings.Contains(err.Error(), "docker.io") {
		t.Fatalf("err = %v", err)
	}
	if got := strings.Join(sh.log(), "\n"); strings.Contains(got, "apt-get") {
		t.Errorf("não deveria chamar o apt:\n%s", got)
	}
}

// Docker's official script (get.docker.com) is tried first: saved to a file and run with sh; when it
// works, the step-by-step repository install does not run.
func TestInstallUsesTheOfficialScript(t *testing.T) {
	mark := filepath.Join(t.TempDir(), "rodou")
	sh := installShims(t, dockerKeyFingerprint, map[string]string{
		"curl": "while [ $# -gt 0 ]; do if [ \"$1\" = -o ]; then printf '#!/bin/sh\\n# https://github.com/docker/docker-install\\necho ok > " + mark + "\\n' > \"$2\"; fi; shift; done",
		"sh":   "exec /bin/sh \"$@\"",
	})
	var buf bytes.Buffer
	in := fakeInstaller(t, t.TempDir(), ubuntuRelease, &buf)
	err := in.Install(context.Background())
	if err == nil || !strings.Contains(err.Error(), "não respondeu") {
		t.Fatalf("err = %v", err)
	}
	if _, err := os.Stat(mark); err != nil {
		t.Fatalf("o script oficial não rodou:\n%s", buf.String())
	}
	got := strings.Join(sh.log(), "\n")
	if !strings.Contains(got, "--tlsv1.2 -o") || !strings.Contains(got, "https://get.docker.com") || !strings.Contains(got, "systemctl enable --now docker") {
		t.Errorf("chamadas:\n%s", got)
	}
	if strings.Contains(got, "install -y docker-ce") || strings.Contains(got, "download.docker.com/linux/ubuntu/gpg") {
		t.Errorf("com o script oficial o caminho manual não roda:\n%s", got)
	}
}

// Rocky Linux: Docker's CentOS repository, its key checked before rpm trusts it, nothing removed.
func TestInstallRPMDistro(t *testing.T) {
	sh := installShims(t, dockerRPMKeyFingerprint, map[string]string{
		"rpm":  "[ \"$1\" = -q ] && exit 1; exit 0",
		"dnf":  "",
		"curl": "while [ $# -gt 0 ]; do if [ \"$1\" = -o ]; then case \"$2\" in *.repo) printf '[docker-ce-stable]\\nbaseurl=https://download.docker.com/linux/centos/x\\ngpgcheck=1\\n' > \"$2\";; *) echo key > \"$2\";; esac; fi; shift; done",
	})
	root := t.TempDir()
	var buf bytes.Buffer
	in := fakeInstaller(t, root, "ID=\"rocky\"\nID_LIKE=\"rhel centos fedora\"\nVERSION_ID=\"9.4\"\n", &buf)
	err := in.Install(context.Background())
	if err == nil || !strings.Contains(err.Error(), "não respondeu") {
		t.Fatalf("err = %v\n%s", err, buf.String())
	}
	got := strings.Join(sh.log(), "\n")
	pos := 0
	for _, want := range []string{
		"rpm -q podman-docker",
		"curl -fsSL --proto =https -o " + root + "/etc/pki/rpm-gpg/docker-ce.asc https://download.docker.com/linux/centos/gpg",
		"gpg --show-keys --with-colons " + root + "/etc/pki/rpm-gpg/docker-ce.asc",
		"rpm --import " + root + "/etc/pki/rpm-gpg/docker-ce.asc",
		"https://download.docker.com/linux/centos/docker-ce.repo",
		"dnf -y install docker-ce docker-ce-cli containerd.io docker-buildx-plugin docker-compose-plugin",
		"systemctl enable --now docker",
	} {
		i := strings.Index(got[pos:], want)
		if i < 0 {
			t.Fatalf("faltou %q (na ordem) em:\n%s", want, got)
		}
		pos += i + len(want)
	}
	if strings.Contains(got, "remove") || strings.Contains(got, "apt-get") {
		t.Errorf("nada de apt nem remoção:\n%s", got)
	}

	// A key with another fingerprint stops everything before rpm trusts it.
	sh = installShims(t, dockerKeyFingerprint, map[string]string{"rpm": "[ \"$1\" = -q ] && exit 1; exit 0", "dnf": ""})
	in = fakeInstaller(t, t.TempDir(), "ID=fedora\nVERSION_ID=41\n", &bytes.Buffer{})
	if err := in.Install(context.Background()); err == nil || !strings.Contains(err.Error(), "impressão digital") {
		t.Fatalf("chave errada: %v", err)
	}
	if got := strings.Join(sh.log(), "\n"); strings.Contains(got, "rpm --import") || strings.Contains(got, "dnf -y install") {
		t.Errorf("não deveria confiar na chave nem instalar:\n%s", got)
	}
}

func TestInstallUnsupportedDistro(t *testing.T) {
	sh := installShims(t, dockerKeyFingerprint, nil)
	in := fakeInstaller(t, t.TempDir(), "ID=arch\n", &bytes.Buffer{})
	err := in.Install(context.Background())
	if err == nil || !strings.Contains(err.Error(), "Ubuntu e Debian") {
		t.Fatalf("err = %v", err)
	}
	if got := strings.Join(sh.log(), "\n"); strings.Contains(got, "apt-get") {
		t.Errorf("nada deveria rodar:\n%s", got)
	}
}

func TestInstallUsesExistingDaemon(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "d.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("API-Version", "1.44")
		if strings.HasSuffix(r.URL.Path, "/version") {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"Version":"28.3.3","ApiVersion":"1.51"}`))
			return
		}
		_, _ = w.Write([]byte("OK"))
	})
	srv := &http.Server{Handler: mux}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	sh := installShims(t, dockerKeyFingerprint, nil)
	var buf bytes.Buffer
	in := fakeInstaller(t, t.TempDir(), ubuntuRelease, &buf)
	in.Client = func() *Client { return New(sock) }
	if err := in.Install(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "Docker já instalado") {
		t.Errorf("log = %s", buf.String())
	}
	if got := strings.Join(sh.log(), "\n"); got != "" && strings.Contains(got, "apt-get") {
		t.Errorf("com um Docker respondendo nada é instalado:\n%s", got)
	}
}

func TestSetBlockMetadata(t *testing.T) {
	sh := newShims(t, map[string]string{"systemctl": ""})
	dir := t.TempDir()
	if err := SetBlockMetadata(context.Background(), &bytes.Buffer{}, dir, true); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(dir, MetadataUnitName))
	if err != nil || !strings.Contains(string(b), "169.254.169.254") || !strings.Contains(string(b), "DOCKER-USER") {
		t.Fatalf("unit = %q %v", b, err)
	}
	if err := SetBlockMetadata(context.Background(), &bytes.Buffer{}, dir, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, MetadataUnitName)); err == nil {
		t.Error("a unit deveria ser removida")
	}
	got := strings.Join(sh.log(), "\n")
	for _, want := range []string{"systemctl enable --now " + MetadataUnitName, "systemctl disable --now " + MetadataUnitName} {
		if !strings.Contains(got, want) {
			t.Errorf("faltou %q:\n%s", want, got)
		}
	}
}
