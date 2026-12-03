// Package settings defines the panel configuration that lives in the database
// (what used to be environment variables), its validation, and password hashing.
package settings

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"net/mail"
	"os"
	"os/exec"
	"os/user"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/crypto/argon2"

	"github.com/viniciusdev772/br_panel/internal/ai"
	"github.com/viniciusdev772/br_panel/internal/cloudflare"
	"github.com/viniciusdev772/br_panel/internal/githubapp"
	"github.com/viniciusdev772/br_panel/internal/nodeenv"
	"github.com/viniciusdev772/br_panel/internal/validate"
)

// Settings is everything the panel used to read from environment variables.
// It lives in the SQLite "settings" table (key/value).
type Settings struct {
	AdminUser string
	AdminHash string

	PanelDomain string
	AcmeEmail   string
	PublicIP    string // public IPv4 for the automatic sslip.io addresses; empty = detected
	AppUser     string
	DBUser      string // unprivileged system user that runs managed databases

	NginxDir string
	AcmeRoot string
	CertDir  string
	UnitDir  string

	GitHubAppID         string
	GitHubKey           string // PEM private key of the GitHub App
	GitHubWebhookSecret string

	GitHubAppSlug string // set when the App was created through the manifest flow; builds the install link

	NodeVersion string // Node.js version installed with nvm (nodeenv.ValidVersion)

	CloudflareEmail string // set only when CloudflareToken is the Global API Key
	CloudflareToken string // scoped API token (Zone:Read + DNS:Edit) or Global API Key; empty disables DNS automation

	AIFormat  string // wire format of the assistant's API: chat | responses | messages (ai.Formats)
	AIBaseURL string // API root, e.g. https://openrouter.ai/api/v1
	AIKey     string // API key; may be empty for a local server such as Ollama
	AIModel   string // model id; empty keeps the assistant off

	// Docker runtime. Everything is a string because settings are stored as text: numbers go
	// through the ...N accessors (which fall back to the default when the value is empty) and
	// booleans are "1" (on) or "" (off). They are edited on the /docker page, not in the wizard.
	DockerSocket        string // unix socket of the Engine API
	DockerKeepReleases  string // releases (images) kept per app for rollback
	DockerImagePrefix   string // prepended to the base images of generated Dockerfiles only
	DockerHealthTimeout string // seconds a new container may take to become healthy
	DockerDrainSeconds  string // seconds the old containers stay up after the switch
	DockerPidsLimit     string // processes per container
	DockerMaxBuilds     string // concurrent image builds
	DockerPrune         string // off | daily | weekly
	DockerPruneHours    string // age (hours) of what the prune removes
	DockerHostSubnet    string // private supernet for the host-database networks; empty = picked on first use
	DockerBlockMetadata string // "1" = DOCKER-USER rule that drops the cloud metadata address

	// ClusterPort is the TCP port the agents of the other servers dial (docs/adr/0010). Empty =
	// DefaultClusterPort; the listener only opens once the first server is invited.
	ClusterPort string
	// WGPort is the UDP port of the private WireGuard network on this server, where the other
	// servers connect (docs/adr/0010). Empty = DefaultWGPort.
	WGPort string
	// WGMode is the shape of the private network: "star" (default; every server talks to this one)
	// or "mesh" (servers also talk to each other directly, docs/adr/0010).
	WGMode string
	// WGFirewall switches the panel's firewall policy on the servers of the private network:
	// "" or "on" (default) applies it, "off" leaves every firewall alone.
	WGFirewall string
}

// WGFirewallOn reports whether the panel manages the firewall of the servers.
func (s Settings) WGFirewallOn() bool { return s.WGFirewall != "off" }

// WGMode values.
const (
	WGModeStar = "star"
	WGModeMesh = "mesh"
)

// WGModeN is the network shape in use: empty means the star.
func (s Settings) WGModeN() string {
	if s.WGMode == WGModeMesh {
		return WGModeMesh
	}
	return WGModeStar
}

// DefaultClusterPort is where the agents of the other servers connect.
const DefaultClusterPort = 7443

// ClusterPortN is the port of the agents' listener.
func (s Settings) ClusterPortN() int {
	return intSetting(s.ClusterPort, DefaultClusterPort, clusterPortRange)
}

// DefaultWGPort is the usual WireGuard port.
const DefaultWGPort = 51820

// WGPortN is the UDP port of the private network on this server.
func (s Settings) WGPortN() int {
	return intSetting(s.WGPort, DefaultWGPort, wgPortRange)
}

// Defaults of the Docker settings (also what an empty stored value means).
const (
	DefaultDockerSocket = "/var/run/docker.sock"
	defaultKeep         = 5
	defaultHealth       = 120
	defaultDrain        = 30
	defaultPids         = 512
	defaultBuilds       = 1
	defaultPruneHours   = 168
)

func Default() Settings {
	return Settings{
		NginxDir:    "/etc/nginx/conf.d",
		AcmeRoot:    "/var/www/brpanel-acme",
		CertDir:     "/etc/letsencrypt/live",
		UnitDir:     "/etc/systemd/system",
		DBUser:      "brdb",
		NodeVersion: nodeenv.DefaultVersion,
		AIFormat:    ai.FormatChat,
		AIBaseURL:   "https://openrouter.ai/api/v1",

		DockerSocket:        DefaultDockerSocket,
		DockerKeepReleases:  strconv.Itoa(defaultKeep),
		DockerHealthTimeout: strconv.Itoa(defaultHealth),
		DockerDrainSeconds:  strconv.Itoa(defaultDrain),
		DockerPidsLimit:     strconv.Itoa(defaultPids),
		DockerMaxBuilds:     strconv.Itoa(defaultBuilds),
		DockerPrune:         "weekly",
		DockerPruneHours:    strconv.Itoa(defaultPruneHours),
		DockerBlockMetadata: "1",
	}
}

// Fields maps each stored setting key to the struct field that holds it.
func (s *Settings) Fields() map[string]*string {
	return map[string]*string{
		"admin_user": &s.AdminUser, "admin_hash": &s.AdminHash,
		"panel_domain": &s.PanelDomain, "acme_email": &s.AcmeEmail, "public_ip": &s.PublicIP, "app_user": &s.AppUser, "db_user": &s.DBUser,
		"nginx_dir": &s.NginxDir, "acme_root": &s.AcmeRoot, "cert_dir": &s.CertDir, "unit_dir": &s.UnitDir,
		"github_app_id": &s.GitHubAppID, "github_key": &s.GitHubKey, "github_webhook_secret": &s.GitHubWebhookSecret, "github_app_slug": &s.GitHubAppSlug,
		"cloudflare_token": &s.CloudflareToken, "node_version": &s.NodeVersion, "cloudflare_email": &s.CloudflareEmail,
		"ai_format": &s.AIFormat, "ai_base_url": &s.AIBaseURL, "ai_key": &s.AIKey, "ai_model": &s.AIModel,
		"docker_socket": &s.DockerSocket, "docker_keep_releases": &s.DockerKeepReleases, "docker_image_prefix": &s.DockerImagePrefix,
		"docker_health_timeout": &s.DockerHealthTimeout, "docker_drain_seconds": &s.DockerDrainSeconds, "docker_pids_limit": &s.DockerPidsLimit,
		"docker_max_builds": &s.DockerMaxBuilds, "docker_prune": &s.DockerPrune, "docker_prune_hours": &s.DockerPruneHours,
		"docker_host_subnet": &s.DockerHostSubnet, "docker_block_metadata": &s.DockerBlockMetadata,
		"cluster_port": &s.ClusterPort, "wg_port": &s.WGPort, "wg_mode": &s.WGMode, "wg_firewall": &s.WGFirewall,
	}
}

// Bounds of the numeric Docker settings.
var (
	clusterPortRange = [2]int{1024, 65535}
	wgPortRange      = [2]int{1024, 65535}
	keepRange        = [2]int{1, 20}
	healthRange      = [2]int{10, 900}
	drainRange       = [2]int{0, 600}
	pidsRange        = [2]int{32, 32768}
	buildsRange      = [2]int{1, 8}
	pruneRange       = [2]int{1, 8760}
)

// intSetting reads a numeric setting; empty means def. Out-of-range or non-numeric text also
// yields def (Validate refuses it before it is ever stored).
func intSetting(v string, def int, r [2]int) int {
	n, err := strconv.Atoi(v)
	if err != nil || n < r[0] || n > r[1] {
		return def
	}
	return n
}

// DockerSocketPath is the Engine API socket, falling back to the default when unset.
func (s Settings) DockerSocketPath() string {
	if s.DockerSocket == "" {
		return DefaultDockerSocket
	}
	return s.DockerSocket
}

// DockerKeepReleasesN is how many releases of a Docker app are kept for rollback.
func (s Settings) DockerKeepReleasesN() int {
	return intSetting(s.DockerKeepReleases, defaultKeep, keepRange)
}

// DockerHealthTimeoutN is how many seconds a new container has to become healthy.
func (s Settings) DockerHealthTimeoutN() int {
	return intSetting(s.DockerHealthTimeout, defaultHealth, healthRange)
}

// DockerDrainSecondsN is how long the old containers keep running after the switch.
func (s Settings) DockerDrainSecondsN() int {
	return intSetting(s.DockerDrainSeconds, defaultDrain, drainRange)
}

// DockerPidsLimitN is the process limit of every container.
func (s Settings) DockerPidsLimitN() int {
	return intSetting(s.DockerPidsLimit, defaultPids, pidsRange)
}

// DockerMaxBuildsN is how many image builds may run at once.
func (s Settings) DockerMaxBuildsN() int {
	return intSetting(s.DockerMaxBuilds, defaultBuilds, buildsRange)
}

// DockerPruneMode is "off", "daily" or "weekly" (default weekly).
func (s Settings) DockerPruneMode() string {
	if s.DockerPrune == "" {
		return "weekly"
	}
	return s.DockerPrune
}

// DockerPruneHoursN is the minimum age, in hours, of what the prune removes.
func (s Settings) DockerPruneHoursN() int {
	return intSetting(s.DockerPruneHours, defaultPruneHours, pruneRange)
}

// DockerBlocksMetadata reports whether the cloud-metadata block rule is wanted.
func (s Settings) DockerBlocksMetadata() bool { return s.DockerBlockMetadata != "" }

// ---- password hashing (Argon2id, OWASP-recommended family) ----

const (
	argonMem     = 32 * 1024 // KiB; above OWASP's 19 MiB minimum
	argonTime    = 3
	argonThreads = 1
	argonKeyLen  = 32
	MinPassword  = 12
	MaxPassword  = 128 // bounds hashing work for oversized input
)

func HashPassword(pw string) (string, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	key := argon2.IDKey([]byte(pw), salt, argonTime, argonMem, argonThreads, argonKeyLen)
	return fmt.Sprintf("$argon2id$v=19$m=%d,t=%d,p=%d$%s$%s", argonMem, argonTime, argonThreads,
		base64.RawStdEncoding.EncodeToString(salt), base64.RawStdEncoding.EncodeToString(key)), nil
}

func VerifyPassword(pw, encoded string) bool {
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[1] != "argon2id" {
		return false
	}
	var m, t uint32
	var p uint8
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &m, &t, &p); err != nil || m > 256*1024 || t > 10 || p == 0 {
		return false
	}
	salt, err1 := base64.RawStdEncoding.DecodeString(parts[4])
	want, err2 := base64.RawStdEncoding.DecodeString(parts[5])
	if err1 != nil || err2 != nil || len(want) == 0 {
		return false
	}
	got := argon2.IDKey([]byte(pw), salt, t, m, p, uint32(len(want)))
	return subtle.ConstantTimeCompare(got, want) == 1
}

func ValidatePassword(pw string) error {
	if len(pw) < MinPassword || len(pw) > MaxPassword {
		return fmt.Errorf("a senha deve ter entre %d e %d caracteres", MinPassword, MaxPassword)
	}
	return nil
}

// ---- validation ----

var (
	userNameRe = regexp.MustCompile(`^[a-z][a-z0-9_-]{2,31}$`)
	sysUserRe  = regexp.MustCompile(`^[a-z_][a-z0-9_-]{0,31}$`)
	appIDRe    = regexp.MustCompile(`^[A-Za-z0-9._-]{1,40}$`)
	cfTokenRe  = regexp.MustCompile(`^[A-Za-z0-9_-]{20,128}$`)
	aiModelRe  = regexp.MustCompile(`^[A-Za-z0-9._:/@+-]{1,100}$`)
)

func validateAbsDir(label, p string) error {
	// path, not filepath: these are paths on the Linux server, whatever system the panel is built on.
	if p == "" || !path.IsAbs(p) || strings.ContainsAny(p, "\x00\r\n\"';{}$ ") || path.Clean(p) != p {
		return fmt.Errorf("%s: informe um caminho absoluto simples (sem espaços ou caracteres especiais)", label)
	}
	return nil
}

// Validate checks everything except the admin credentials.
func Validate(s Settings) error {
	if err := validate.Domain(s.PanelDomain); err != nil {
		return fmt.Errorf("domínio do painel: %w", err)
	}
	if err := validate.PublicIPv4(s.PublicIP); err != nil {
		return err
	}
	if s.AcmeEmail != "" {
		a, err := mail.ParseAddress(s.AcmeEmail)
		if err != nil || a.Address != s.AcmeEmail || len(s.AcmeEmail) > 254 || strings.ContainsAny(s.AcmeEmail, " \"'") {
			return errors.New("e-mail do Let's Encrypt inválido")
		}
	}
	if s.AppUser != "" && !sysUserRe.MatchString(s.AppUser) {
		return errors.New("usuário das aplicações inválido (use letras minúsculas, números, _ e -)")
	}
	if !sysUserRe.MatchString(s.DBUser) {
		return errors.New("usuário dos bancos de dados inválido (use letras minúsculas, números, _ e -)")
	}
	for label, p := range map[string]string{"diretório do Nginx": s.NginxDir, "webroot ACME": s.AcmeRoot, "diretório de certificados": s.CertDir, "diretório das units": s.UnitDir} {
		if err := validateAbsDir(label, p); err != nil {
			return err
		}
	}
	if (s.GitHubAppID == "") != (s.GitHubKey == "") {
		return errors.New("GitHub App: informe o App ID e a chave privada juntos (ou deixe ambos vazios)")
	}
	if s.GitHubAppID != "" {
		if !appIDRe.MatchString(s.GitHubAppID) {
			return errors.New("GitHub App ID inválido")
		}
		if _, err := githubapp.Parse(s.GitHubAppID, []byte(s.GitHubKey)); err != nil {
			return fmt.Errorf("GitHub App: %w", err)
		}
	}
	if !nodeenv.ValidVersion(s.NodeVersion) {
		return errors.New("versão do Node.js inválida (use 24, 22.12, 20.18.1 ou lts/*)")
	}
	if s.GitHubAppSlug != "" && !githubapp.AppSlugRe.MatchString(s.GitHubAppSlug) {
		return errors.New("slug do GitHub App inválido")
	}
	if s.GitHubWebhookSecret != "" && (len(s.GitHubWebhookSecret) < 16 || len(s.GitHubWebhookSecret) > 128 || strings.ContainsAny(s.GitHubWebhookSecret, " \t\r\n")) {
		return errors.New("segredo do webhook: use 16 a 128 caracteres, sem espaços")
	}
	if s.CloudflareToken != "" && !cfTokenRe.MatchString(s.CloudflareToken) {
		return errors.New("credencial da Cloudflare inválida (use um API Token ou a Global API Key, sem espaços)")
	}
	if s.CloudflareEmail != "" {
		a, err := mail.ParseAddress(s.CloudflareEmail)
		if err != nil || a.Address != s.CloudflareEmail || len(s.CloudflareEmail) > 254 || strings.ContainsAny(s.CloudflareEmail, " \"'") {
			return errors.New("e-mail da Cloudflare inválido")
		}
		if s.CloudflareToken == "" {
			return errors.New("Cloudflare: informe a credencial junto com o e-mail")
		}
	}
	if cloudflare.GlobalKeyRe.MatchString(s.CloudflareToken) && s.CloudflareEmail == "" {
		return errors.New("Cloudflare: a Global API Key exige o e-mail da conta (um API Token não precisa)")
	}
	if err := validateAI(s); err != nil {
		return err
	}
	return validateDocker(s)
}

// validateDocker checks the Docker settings. Empty numeric values are allowed (they mean the
// default); a value that is present must be a number inside its bounds.
func validateDocker(s Settings) error {
	if s.DockerSocket != "" {
		if err := validateAbsDir("socket do Docker", s.DockerSocket); err != nil {
			return err
		}
		// A non-default path that exists must be a socket. The default is not checked here: a
		// stray directory at /var/run/docker.sock must not block saving unrelated settings.
		if s.DockerSocket != DefaultDockerSocket {
			if err := CheckDockerSocket(s.DockerSocket); err != nil {
				return err
			}
		}
	}
	for _, f := range []struct {
		label, v string
		r        [2]int
	}{
		{"versões mantidas", s.DockerKeepReleases, keepRange},
		{"tempo para o contêiner ficar saudável", s.DockerHealthTimeout, healthRange},
		{"tempo de escoamento", s.DockerDrainSeconds, drainRange},
		{"limite de processos", s.DockerPidsLimit, pidsRange},
		{"builds simultâneos", s.DockerMaxBuilds, buildsRange},
		{"idade da limpeza", s.DockerPruneHours, pruneRange},
	} {
		if f.v == "" {
			continue
		}
		if n, err := strconv.Atoi(f.v); err != nil || n < f.r[0] || n > f.r[1] {
			return fmt.Errorf("Docker, %s: informe um número de %d a %d", f.label, f.r[0], f.r[1])
		}
	}
	if s.ClusterPort != "" {
		if n, err := strconv.Atoi(s.ClusterPort); err != nil || n < clusterPortRange[0] || n > clusterPortRange[1] {
			return fmt.Errorf("porta dos outros servidores: informe um número de %d a %d", clusterPortRange[0], clusterPortRange[1])
		}
	}
	if s.WGPort != "" {
		if n, err := strconv.Atoi(s.WGPort); err != nil || n < wgPortRange[0] || n > wgPortRange[1] {
			return fmt.Errorf("porta da rede privada (WireGuard): informe um número de %d a %d", wgPortRange[0], wgPortRange[1])
		}
	}
	if !slices.Contains([]string{"", WGModeStar, WGModeMesh}, s.WGMode) {
		return errors.New("rede privada: use star (estrela) ou mesh (malha)")
	}
	if !slices.Contains([]string{"", "on", "off"}, s.WGFirewall) {
		return errors.New("firewall da rede privada: use on ou off")
	}
	if !slices.Contains([]string{"", "off", "daily", "weekly"}, s.DockerPrune) {
		return errors.New("Docker, limpeza automática: use off, daily ou weekly")
	}
	if s.DockerBlockMetadata != "" && s.DockerBlockMetadata != "1" {
		return errors.New("Docker, bloqueio do endereço de metadados: valor inválido")
	}
	if s.DockerHostSubnet != "" {
		if err := validate.SubnetRange(s.DockerHostSubnet, 16, 24); err != nil {
			return fmt.Errorf("Docker, rede dos bancos do servidor: %w", err)
		}
	}
	if p := s.DockerImagePrefix; p != "" {
		if !strings.HasSuffix(p, "/") || validate.ImageRef(p+"x", "") != nil {
			return errors.New("Docker, prefixo das imagens base: use um registro e caminho terminados em /, como mirror.gcr.io/library/")
		}
	}
	return nil
}

// CheckDockerSocket reports an error when p exists but is not a unix socket (a directory made by
// a bind mount gone wrong, a regular file). A path that does not exist yet is fine: the daemon
// may simply not be installed or started.
func CheckDockerSocket(p string) error {
	// Stat follows links: /run vs /var/run aliases and relocated sockets are common.
	fi, err := os.Stat(p)
	if err != nil {
		return nil
	}
	if fi.Mode()&os.ModeSocket == 0 {
		return fmt.Errorf("socket do Docker: %s existe mas não é um socket", p)
	}
	return nil
}

// validateAI checks the assistant's settings; the key and the model may stay empty (assistant off).
func validateAI(s Settings) error {
	if !slices.Contains(ai.Formats, s.AIFormat) {
		return errors.New("formato da API de IA inválido (use chat, responses ou messages)")
	}
	if err := ai.ValidBaseURL(s.AIBaseURL); err != nil {
		return err
	}
	if s.AIModel != "" && !aiModelRe.MatchString(s.AIModel) {
		return errors.New("modelo de IA inválido (ex.: anthropic/claude-sonnet-4.5)")
	}
	if len(s.AIKey) > 256 || strings.ContainsAny(s.AIKey, " \t\r\n\"'") {
		return errors.New("chave da API de IA inválida (sem espaços, até 256 caracteres)")
	}
	return nil
}

// EnsureAppUser creates the unprivileged system user for apps if it does not exist.
func EnsureAppUser(name string) error {
	if name == "" {
		return nil
	}
	if _, err := user.Lookup(name); err == nil {
		return nil
	}
	if os.Geteuid() != 0 {
		return fmt.Errorf("o usuário %q não existe e o painel não roda como root para criá-lo", name)
	}
	out, err := exec.Command("useradd", "--system", "--no-create-home", "--shell", "/usr/sbin/nologin", name).CombinedOutput()
	if err != nil {
		return fmt.Errorf("falha ao criar o usuário %q: %s", name, strings.TrimSpace(string(out)))
	}
	return nil
}

// Check is one item of the server readiness checklist shown on the setup page.
type Check struct {
	Name, Hint string
	OK         bool
	Optional   bool
}

func CheckSystem() []Check {
	have := func(bin string) bool { _, err := exec.LookPath(bin); return err == nil }
	return []Check{
		{Name: "Executando como root", OK: os.Geteuid() == 0, Hint: "necessário para gerenciar systemd e Nginx"},
		{Name: "git", OK: have("git"), Hint: "apt install git"},
		{Name: "systemd (systemctl)", OK: have("systemctl"), Hint: "o painel gerencia serviços via systemd"},
		{Name: "runuser", OK: have("runuser"), Hint: "apt install util-linux", Optional: true},
		{Name: "nginx", OK: have("nginx"), Hint: "apt install nginx — necessário para domínios", Optional: true},
		{Name: "certbot", OK: have("certbot"), Hint: "apt install certbot — necessário para SSL automático", Optional: true},
		{Name: "docker", OK: have("docker"), Hint: "opcional: necessário só para apps e bancos em contêiner; instale na aba Docker do painel", Optional: true},
	}
}

// ValidUsername reports whether name is acceptable as the admin username.
func ValidUsername(name string) bool { return userNameRe.MatchString(name) }
