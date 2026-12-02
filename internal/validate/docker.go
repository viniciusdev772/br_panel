package validate

import (
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Everything in this file guards what reaches the Docker Engine (container, image and network
// names, capabilities, mounts, commands). Like the rest of the package it refuses instead of
// cleaning: the caller shows the pt-BR message and nothing is stored.

var (
	// A Docker reference path component: lowercase alphanumerics joined by ".", "_", "__" or "-".
	imageComponentRe = regexp.MustCompile(`^[a-z0-9]+(?:(?:\.|_|__|-+)[a-z0-9]+)*$`)
	imageTagRe       = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$`)
	imageDigestRe    = regexp.MustCompile(`^sha256:[a-f0-9]{64}$`)
	// host[:port]: DNS labels (or an IPv4 address); lowercase only, the canonical form.
	registryHostRe = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)*(?::[0-9]{1,5})?$`)
	// Names the panel gives to containers and networks (brp-<app>-r3-0, brpanel-db-<name>, ...).
	dockerNameRe     = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]{1,62}$`)
	healthPathRe     = regexp.MustCompile(`^/[A-Za-z0-9._~/%:@!$&'()*+,;=?-]*$`)
	buildArgSecretRe = regexp.MustCompile(`(?i)PASSWORD|PASSWD|SECRET|TOKEN|KEY|CREDENTIAL`)
)

// ---- images, containers, networks ----

// dockerHubHosts are the spellings of Docker Hub's registry: `docker.io/brpanel/x` is the very
// same reference as `brpanel/x`, so they share the reserved namespace.
var dockerHubHosts = []string{"docker.io", "index.docker.io", "registry-1.docker.io"}

// ReservedImageNamespace is the image namespace of the panel's own release images
// (brpanel/<app>:r<seq>).
const ReservedImageNamespace = "brpanel"

// ImageRef validates a Docker image reference: [registry[:port]/]repository[:tag][@sha256:digest].
// The `brpanel/` namespace holds the release images of the panel, so an app may only name its own
// (`brpanel/<ownApp>`); pass ownApp "" where no app owns the image (templates, databases).
// Without it an app could run, or overwrite the tag of, another app's release.
func ImageRef(ref, ownApp string) error {
	bad := func(why string) error {
		return fmt.Errorf("imagem inválida: %s (ex.: nginx:1.27, ghcr.io/dono/app:v1)", why)
	}
	if ref == "" || len(ref) > 255 {
		return bad("informe até 255 caracteres")
	}
	if strings.ContainsFunc(ref, func(r rune) bool { return r <= ' ' || r == 0x7f || r > 0x7e }) {
		return bad("sem espaços nem caracteres especiais")
	}
	name, digest, hasDigest := strings.Cut(ref, "@")
	if hasDigest && !imageDigestRe.MatchString(digest) {
		return bad("o digest deve ser sha256:<64 hexadecimais>")
	}
	hasTag := false
	if i := strings.LastIndex(name, ":"); i > strings.LastIndex(name, "/") {
		if tag := name[i+1:]; !imageTagRe.MatchString(tag) {
			return bad("tag inválida")
		}
		name, hasTag = name[:i], true
	}
	parts := strings.Split(name, "/")
	host := ""
	if len(parts) > 1 && isRegistryHost(parts[0]) {
		host, parts = strings.ToLower(parts[0]), parts[1:]
		if err := RegistryHost(host); err != nil {
			return bad("registro inválido")
		}
	}
	for _, p := range parts {
		if !imageComponentRe.MatchString(p) {
			return bad("o nome do repositório usa só letras minúsculas, números e . _ -")
		}
	}
	if len(strings.Join(parts, "/")) > 200 {
		return bad("nome do repositório longo demais")
	}
	// A single component ("brpanel") is library/brpanel on Docker Hub, not the namespace.
	if (host == "" || slices.Contains(dockerHubHosts, host)) && len(parts) > 1 && parts[0] == ReservedImageNamespace {
		if ownApp == "" || len(parts) != 2 || parts[1] != ownApp {
			return errors.New("imagem inválida: o prefixo brpanel/ é reservado às versões do próprio painel")
		}
	}
	// The daemon also resolves "sha256:<id>" and a bare hexadecimal name (a prefix of an image ID)
	// to a local image: that would reach any image of the server, another app's release included,
	// without ever naming brpanel/.
	if host == "" && len(parts) == 1 && (parts[0] == "sha256" || !hasTag && !hasDigest && imageIDPrefixRe.MatchString(parts[0])) {
		return bad("isso é o ID de uma imagem local, não um nome; use repositório:tag")
	}
	return nil
}

// imageIDPrefixRe is a name Docker could take for the start of an image ID.
var imageIDPrefixRe = regexp.MustCompile(`^[a-f0-9]+$`)

// isRegistryHost applies Docker's rule: the first component names a registry when it has a dot
// or a port, is "localhost", or has uppercase letters (a repository cannot).
func isRegistryHost(c string) bool {
	return strings.ContainsAny(c, ".:") || c == "localhost" || c != strings.ToLower(c)
}

// RegistryHost validates the server of a registry credential or image: host[:port], lowercase,
// no scheme, path or credentials.
func RegistryHost(h string) error {
	if h == "" || len(h) > 253 || !registryHostRe.MatchString(h) {
		return errors.New("servidor do registro inválido: use só o host, como ghcr.io ou registro.exemplo.com:5000 (sem https://, caminho ou usuário)")
	}
	if i := strings.LastIndex(h, ":"); i >= 0 {
		// Canonical decimal only: ":05000" would name the same port as ":5000" but become a different
		// credential-store key.
		port := h[i+1:]
		if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 || port != strconv.Itoa(n) {
			return errors.New("servidor do registro: porta inválida")
		}
	}
	return nil
}

// ContainerName validates the name of a container the panel creates.
func ContainerName(n string) error {
	if !dockerNameRe.MatchString(n) {
		return errors.New("nome de contêiner inválido: use 2-63 caracteres (a-z, 0-9, . _ -), começando com letra ou número")
	}
	return nil
}

// builtinNetworks are Docker's own networks: "host" would drop the isolation of a container.
var builtinNetworks = []string{"host", "none", "bridge", "default"}

// NetworkName validates the name of a network the panel creates or joins. The built-in networks
// (host, none, bridge) are refused.
func NetworkName(n string) error {
	if !dockerNameRe.MatchString(n) || slices.Contains(builtinNetworks, n) {
		return errors.New("nome de rede inválido: use 2-63 caracteres (a-z, 0-9, . _ -); host, none e bridge são reservados")
	}
	return nil
}

// ---- capabilities ----

// AllowedCaps are the Linux capabilities an app may add on top of its hardening preset. Never
// allowed (they are root on the host or let the container escape): SYS_ADMIN NET_ADMIN SYS_PTRACE
// SYS_MODULE SYS_RAWIO SYS_TIME SYS_BOOT SYS_RESOURCE DAC_READ_SEARCH BPF PERFMON MAC_ADMIN
// MAC_OVERRIDE LINUX_IMMUTABLE and ALL.
var AllowedCaps = []string{
	"CHOWN", "DAC_OVERRIDE", "FOWNER", "FSETID", "KILL", "SETGID", "SETUID", "SETPCAP",
	"NET_BIND_SERVICE", "NET_RAW", "SYS_CHROOT", "MKNOD", "AUDIT_WRITE", "SETFCAP", "SYS_NICE", "IPC_LOCK",
}

// Cap checks one capability name and returns it in the canonical form (upper case, without the
// CAP_ prefix Compose files often carry).
func Cap(c string) (string, error) {
	n := strings.TrimPrefix(strings.ToUpper(strings.TrimSpace(c)), "CAP_")
	if !slices.Contains(AllowedCaps, n) {
		return "", fmt.Errorf("capability %q não permitida (permitidas: %s)", c, strings.Join(AllowedCaps, ", "))
	}
	return n, nil
}

// Caps validates a list of capabilities, returning it canonical, sorted and without duplicates.
func Caps(list []string) ([]string, error) {
	var out []string
	for _, c := range list {
		n, err := Cap(c)
		if err != nil {
			return nil, err
		}
		if !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	slices.Sort(out)
	return out, nil
}

// ---- ports, health, build arguments, commands ----

// ContainerPort checks the port an app listens on inside its container: 0 (none, a worker) or
// 1-65535 (inside a container the unprivileged-port rule of Port does not apply).
func ContainerPort(p int) error {
	if p < 0 || p > 65535 {
		return errors.New("porta do contêiner deve ser 0 (nenhuma) ou entre 1 e 65535")
	}
	return nil
}

// HealthPath checks the path of the HTTP health probe; "" means a plain TCP connect.
func HealthPath(p string) error {
	if p == "" {
		return nil
	}
	if len(p) > 200 || !healthPathRe.MatchString(p) || strings.HasPrefix(p, "//") || strings.Contains(p, "..") {
		return errors.New("caminho de saúde inválido: comece com / e use só caracteres de URL, sem espaços (ex.: /up)")
	}
	return nil
}

// Limits of the build arguments.
const (
	MaxBuildArgs     = 50
	maxBuildArgValue = 2048
)

// BuildArgs parses KEY=VALUE lines (blank lines and # comments allowed) for `--build-arg`. Build
// arguments are visible in `docker history`, so names that look like secrets (PASSWORD, SECRET,
// TOKEN, KEY, ...) are refused: pass those as build secrets instead.
func BuildArgs(text string) ([][2]string, error) {
	var out [][2]string
	for i, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		k = strings.TrimSpace(k)
		if !ok || !envKeyRe.MatchString(k) || len(k) > 128 {
			return nil, fmt.Errorf("argumentos de build, linha %d: use CHAVE=valor", i+1)
		}
		if strings.ContainsAny(v, "\x00\r\n") || len(v) > maxBuildArgValue {
			return nil, fmt.Errorf("argumentos de build, linha %d: valor inválido", i+1)
		}
		if buildArgSecretRe.MatchString(k) {
			return nil, fmt.Errorf("argumentos de build, linha %d: %s parece um segredo e ficaria visível no histórico da imagem; use um segredo de build", i+1, k)
		}
		out = append(out, [2]string{k, v})
	}
	if len(out) > MaxBuildArgs {
		return nil, fmt.Errorf("máximo de %d argumentos de build", MaxBuildArgs)
	}
	return out, nil
}

// Limits of CommandWords.
const (
	maxCommandWords = 64
	maxCommandLen   = 4096
)

// CommandWords splits a command line into the argv of a container (exec form: no shell runs, so
// nothing is expanded). Single quotes keep everything literal, double quotes allow \" \\ \$ and
// \`; outside quotes a backslash escapes the next character. Because no shell is involved, an
// unquoted shell operator (; & | < > ( ) ` $) is an error rather than a silently literal argument:
// quote it, or start the command with `sh -c '...'` when a pipe or a variable is wanted.
// An empty line returns nil (use the image's own command).
func CommandWords(s string) ([]string, error) {
	if len(s) > maxCommandLen || strings.ContainsAny(s, "\x00\r\n") {
		return nil, fmt.Errorf("comando deve ter uma única linha (até %d caracteres)", maxCommandLen)
	}
	var words []string
	var cur strings.Builder
	inWord := false
	flush := func() {
		if inWord {
			words = append(words, cur.String())
			cur.Reset()
			inWord = false
		}
	}
	rs := []rune(s)
	for i := 0; i < len(rs); i++ {
		c := rs[i]
		switch {
		case c == ' ' || c == '\t':
			flush()
		case c == '\'':
			j := slices.Index(rs[i+1:], '\'')
			if j < 0 {
				return nil, errors.New("comando: aspas simples sem fechar")
			}
			cur.WriteString(string(rs[i+1 : i+1+j]))
			inWord, i = true, i+1+j
		case c == '"':
			inWord = true
			closed := false
			for i++; i < len(rs); i++ {
				if rs[i] == '"' {
					closed = true
					break
				}
				if rs[i] == '\\' && i+1 < len(rs) && strings.ContainsRune("\"\\$`", rs[i+1]) {
					i++
				}
				cur.WriteRune(rs[i])
			}
			if !closed {
				return nil, errors.New("comando: aspas duplas sem fechar")
			}
		case c == '\\':
			if i+1 >= len(rs) {
				return nil, errors.New("comando: barra invertida no fim")
			}
			i++
			cur.WriteRune(rs[i])
			inWord = true
		case strings.ContainsRune(";&|<>()`$", c):
			return nil, fmt.Errorf("comando: %q não é interpretado (o contêiner roda sem shell); coloque entre aspas ou use sh -c '...'", string(c))
		default:
			cur.WriteRune(c)
			inWord = true
		}
		if len(words) > maxCommandWords {
			break
		}
	}
	flush()
	if len(words) > maxCommandWords {
		return nil, fmt.Errorf("comando: no máximo %d palavras", maxCommandWords)
	}
	return words, nil
}

// ---- paths ----

// containerSocketSuffixes are the endings of container-runtime sockets; one of them mounted into a
// container is root on the host.
var containerSocketSuffixes = []string{"docker.sock", "containerd.sock", "podman.sock", "crio.sock"}

func isRuntimeSocket(p string) bool {
	b := strings.ToLower(path.Base(p))
	return slices.ContainsFunc(containerSocketSuffixes, func(s string) bool { return strings.HasSuffix(b, s) })
}

// ContainerMount checks where a mount appears inside a Docker container: an absolute, clean
// path of safe characters (no spaces or colons: they would split the bind option), not "/", not
// under /proc, /sys or /dev, and never a container-runtime socket. Unlike MountTarget it does not
// apply the host's protected directories: /etc or /usr are ordinary paths inside an image.
func ContainerMount(target string) error {
	if !strings.HasPrefix(target, "/") {
		return errors.New("destino: use um caminho absoluto dentro do contêiner, como /data")
	}
	if err := cleanPath("destino", target); err != nil {
		return err
	}
	if target == "/" {
		return errors.New("destino: não é possível montar sobre a raiz do contêiner")
	}
	for _, d := range []string{"/proc", "/sys", "/dev"} {
		if under(target, d) {
			return errors.New("destino: " + d + " pertence ao sistema do contêiner")
		}
	}
	if isRuntimeSocket(target) || slices.Contains(strings.Split(target, "/"), "docker.sock") {
		return errors.New("destino: o socket do Docker não pode ser montado em um contêiner")
	}
	return nil
}

// RelPath checks a path relative to a project directory (Dockerfile, build context, compose
// file): safe characters, no ".." segment, not absolute, no leading "-" (it would read as an
// option), written clean. "." alone is the directory itself. It does not look at the disk: the
// caller still checks symbolic links of the checkout (the repository is hostile).
func RelPath(label, p string) error {
	if p == "." {
		return nil
	}
	if p == "" || strings.HasPrefix(p, "/") {
		return fmt.Errorf("%s: use um caminho relativo à pasta do projeto", label)
	}
	return cleanPath(label, p)
}

// dockerDeniedRoots are host directories that may be neither bound into a container nor be the
// parent of something that is protected (binding /var would expose /var/run/docker.sock).
var dockerDeniedRoots = []string{
	"/", "/etc", "/proc", "/sys", "/dev", "/boot", "/root", "/run", "/var/run", "/var/lib/docker",
	"/var/lib/containerd", "/home", "/usr", "/bin", "/sbin", "/lib", "/lib32", "/lib64", "/libx32",
}

// DockerBindSource checks the host folder or file a user wants bound into a Docker container.
// The panel runs as root and the container may write to the source, so the rules are strict: an
// absolute clean path (no ".."), outside the panel's data directory and the system directories of
// dockerDeniedRoots, none of them an ancestor of the source either, and never a container-runtime
// socket. Symbolic links are resolved first (the longest existing part of the path), so a link
// inside an allowed folder that points at "/" is refused as "/"; a dangling link is refused. The
// check looks at the disk now: callers repeat it when the container is (re)created.
func DockerBindSource(source, dataDir string) error {
	if !strings.HasPrefix(source, "/") {
		return errors.New("origem: use um caminho absoluto do servidor, como /srv/dados")
	}
	if err := cleanPath("origem", source); err != nil {
		return err
	}
	resolved, prefix, viaLink, err := resolveExisting(source)
	if err != nil {
		return fmt.Errorf("origem: %w", err)
	}
	denied := slices.Clone(dockerDeniedRoots)
	if dd := path.Clean(strings.ReplaceAll(dataDir, `\`, "/")); dd != "." && dd != "/" {
		denied = append(denied, dd)
		if rd, _, _, err := resolveExisting(dd); err == nil {
			denied = append(denied, rd)
		}
	}
	// When a link was crossed the part that exists is checked on its own too: a link to "/" plus a
	// folder that does not exist yet resolves to "/folder", which no root names, yet it is a new
	// folder created in the middle of the system.
	candidates := []string{source, resolved}
	if viaLink {
		candidates = append(candidates, prefix)
	}
	for _, p := range candidates {
		if isRuntimeSocket(p) {
			return errors.New("origem: o socket do Docker não pode ser montado em um contêiner")
		}
		for _, d := range denied {
			if under(p, d) || under(d, p) {
				return errors.New("origem: esse diretório do servidor é protegido")
			}
		}
	}
	return nil
}

// resolveExisting resolves the symbolic links of the longest existing prefix of p and appends the
// rest, which does not exist yet. It also returns that resolved prefix and whether resolving
// changed it (a link was crossed). A link whose target is missing is an error: Docker would
// follow it at every start, and whoever creates the target later decides what is mounted.
func resolveExisting(p string) (resolved, prefix string, viaLink bool, err error) {
	rest := ""
	for cur := p; ; {
		target, err := filepath.EvalSymlinks(cur)
		if err == nil {
			prefix = filepath.ToSlash(target)
			return path.Join(prefix, rest), prefix, prefix != cur, nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", "", false, err
		}
		if _, lerr := os.Lstat(cur); lerr == nil {
			return "", "", false, errors.New("atalho quebrado no caminho")
		}
		if cur == "/" || cur == "." {
			return "", "", false, err
		}
		rest = path.Join(path.Base(cur), rest)
		cur = path.Dir(cur)
	}
}

// ---- subnets ----

// SubnetRange validates an IPv4 CIDR for a Docker network: private address space (RFC 1918),
// written canonically (no host bits), with a prefix length between minBits and maxBits. Public
// ranges are refused because a bridge on one would blackhole real destinations.
func SubnetRange(s string, minBits, maxBits int) error {
	p, err := netip.ParsePrefix(s)
	if err != nil || !p.Addr().Is4() {
		return errors.New("sub-rede inválida: use IPv4 no formato 10.250.0.0/20")
	}
	if p != p.Masked() {
		return fmt.Errorf("sub-rede inválida: o endereço de rede de %s é %s", s, p.Masked())
	}
	if p.Bits() < minBits || p.Bits() > maxBits {
		return fmt.Errorf("sub-rede: o prefixo deve ficar entre /%d e /%d", minBits, maxBits)
	}
	for _, r := range []string{"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16"} {
		if rp := netip.MustParsePrefix(r); rp.Bits() <= p.Bits() && rp.Contains(p.Addr()) {
			return nil
		}
	}
	return errors.New("sub-rede: use um bloco privado (10.0.0.0/8, 172.16.0.0/12 ou 192.168.0.0/16)")
}

// Subnet is SubnetRange for any private block from /8 to /29.
func Subnet(s string) error { return SubnetRange(s, 8, 29) }

// ---- enums of the Docker settings of an app ----

// Values of store.DockerSpec fields.
var (
	DockerSources    = []string{"dockerfile", "auto", "image", "compose"}
	DockerStrategies = []string{"bluegreen", "recreate"}
	DockerHardenings = []string{"standard", "strict", "permissive"}
)

// DockerSource checks where the image of a Docker app comes from. It has no default: the form
// makes the admin choose.
func DockerSource(s string) error {
	if !slices.Contains(DockerSources, s) {
		return errors.New("origem do Docker inválida (use dockerfile, auto, image ou compose)")
	}
	return nil
}

// DockerStrategy checks the deploy strategy; "" means the default (bluegreen).
func DockerStrategy(s string) error {
	if s != "" && !slices.Contains(DockerStrategies, s) {
		return errors.New("estratégia inválida (use bluegreen ou recreate)")
	}
	return nil
}

// DockerHardening checks the hardening preset; "" means the default (standard).
func DockerHardening(s string) error {
	if s != "" && !slices.Contains(DockerHardenings, s) {
		return errors.New("nível de proteção inválido (use standard, strict ou permissive)")
	}
	return nil
}

var registryNameRe = regexp.MustCompile(`^[a-z][a-z0-9-]{1,31}$`)

// RegistryName validates the panel's own label of a registry login.
func RegistryName(n string) error {
	if !registryNameRe.MatchString(n) {
		return errors.New("nome do registro inválido: use 2-32 caracteres (a-z, 0-9 e -), começando com letra")
	}
	return nil
}

var dockerUserRe = regexp.MustCompile(`^([0-9]{1,10}|[A-Za-z_][A-Za-z0-9_.-]{0,63})(:([0-9]{1,10}|[A-Za-z_][A-Za-z0-9_.-]{0,63}))?$`)

// DockerUser validates the user a container runs as: "" (the image's own), uid, name, or either
// followed by :gid or :group. The value reaches the container create call, never a shell.
func DockerUser(u string) error {
	if u != "" && !dockerUserRe.MatchString(u) {
		return errors.New("usuário do contêiner inválido: use um número (1000), um nome (node) ou usuário:grupo")
	}
	return nil
}

// MaxDockerfileBytes is the size limit of an inline Dockerfile.
const MaxDockerfileBytes = 64 << 10

var (
	buildTargetRe   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$`)
	buildPlatformRe = regexp.MustCompile(`^linux/[a-z0-9]+(/v[0-9]+)?$`)
)

// BuildTarget checks a multi-stage target name ("" = the last stage).
func BuildTarget(t string) error {
	if t != "" && !buildTargetRe.MatchString(t) {
		return errors.New("target do build inválido: use letras, números, ponto, hífen e sublinhado")
	}
	return nil
}

// BuildPlatform checks a build platform such as linux/amd64 or linux/arm64/v8 ("" = the host's).
func BuildPlatform(p string) error {
	if p != "" && !buildPlatformRe.MatchString(p) {
		return errors.New("plataforma inválida: use o formato linux/amd64 ou linux/arm64")
	}
	return nil
}

// InlineDockerfile checks the text of an inline Dockerfile: a size limit and no NUL byte.
func InlineDockerfile(text string) error {
	switch {
	case len(text) > MaxDockerfileBytes:
		return fmt.Errorf("o Dockerfile passa de %d KB", MaxDockerfileBytes>>10)
	case strings.ContainsRune(text, 0):
		return errors.New("o Dockerfile só pode ter texto")
	}
	return nil
}

// BuildSecretNames parses the names of the app variables exposed as build secrets (separated by
// commas, spaces or lines) and checks each is a variable name present in env (the app's own
// variables, KEY=VALUE lines).
func BuildSecretNames(text, env string) ([]string, error) {
	have := map[string]bool{}
	kv, _ := ParseEnv(env)
	for _, p := range kv {
		have[p[0]] = true
	}
	var out []string
	for _, n := range strings.FieldsFunc(text, func(r rune) bool { return r == ',' || r == ' ' || r == '\n' || r == '\r' || r == '\t' }) {
		if !envKeyRe.MatchString(n) || len(n) > 128 {
			return nil, fmt.Errorf("segredo de build %q: use o nome de uma variável de ambiente (letras, números e _)", n)
		}
		if !have[n] {
			return nil, fmt.Errorf("segredo de build %q: não existe nas variáveis de ambiente do app; crie a variável primeiro", n)
		}
		if !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	if len(out) > 20 {
		return nil, errors.New("máximo de 20 segredos de build")
	}
	return out, nil
}
