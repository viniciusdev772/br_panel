package docker

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/viniciusdev772/br_panel/internal/validate"
)

// Limits of a compose file the panel accepts.
const (
	composeMaxServices = 20
	composeMaxBytes    = 256 << 10
	composeMaxMounts   = 64
	composeMaxDepth    = 32
	composeMaxShm      = 1 << 30
)

// Policy is what the sanitizer needs to know about the app the file belongs to.
type Policy struct {
	App     string // panel app name
	Project string // compose project name (brp-<app>)
	Release int    // release sequence, part of the tag of the images built for it (brpanel/<app>/<service>:r<seq>)
	// Dir is the project directory (the checkout, or the folder of an inline file): build contexts,
	// env files, secrets and read-only binds must lie under it. FilesDir is the panel's file mounts
	// of the app (read-only binds); VolumesDir is where named volumes become folders. The deploy
	// then copies what the model reads from the checkout into a folder of the release
	// (RewriteHostPaths), so later checkouts never reach a release that is already running.
	Dir, FilesDir, VolumesDir string

	IngressService  string // "" = the only service with exactly one port
	IngressPort     int    // 0 = the service's only port
	HostPort        int    // loopback port the ingress service is published on
	MemoryMB        int    // limits of the ingress service (0 = default)
	CPUPercent      int
	DefaultMemMB    int // mem_limit of every service that does not set one
	PidsLimit       int
	CapAdd, CapDrop []string // hardening preset, added to the capabilities the file declares

	// Networks are the external networks the panel itself injects (brpanel-db-*, brpanel-hostdb-*):
	// every service joins them and the file may name them as external.
	Networks []string
	// Publish are the raw TCP/UDP ports the admin opted into; the only `ports` entries of a
	// service that survive besides the ingress one.
	Publish []PublishedPort
	// Strict also refuses unknown keys that carry no value (a Compose release newer than the
	// tested ones).
	Strict bool
	// Arch is the platform build.platforms must match ("" = this host's).
	Arch string
}

// VolumeDir is a named volume rewritten to a folder of the panel.
type VolumeDir struct {
	Key      string   // name in the file
	Name     string   // folder and storage name (a-z, 0-9, -): what Armazenamento and the backups call it
	Target   string   // where the first service mounts it
	Source   string   // host folder (<data>/volumes/<app>/<key>)
	User     string   // numeric user[:group] of the first service that declares one ("" = use the image's)
	Services []string // services that mount it (the first one decides the owner)
}

// Result is a sanitized model and what the deploy needs to know about it.
type Result struct {
	Model       map[string]any `json:"-"`
	Warnings    []string
	Ingress     string // service that receives the published port ("" = none)
	IngressPort int    // its port inside the container (0 = none)
	Services    []string
	Builds      []string        // services built from a Dockerfile
	Images      []string        // images to pull (services without build)
	Volumes     []VolumeDir     // named volumes, now folders
	Published   []PublishedPort // raw ports kept because the admin opted into them
}

// Violations is the error SanitizeCompose returns: every rule the file broke.
type Violations []string

func (v Violations) Error() string {
	return "o arquivo compose não é aceito pelo painel:\n- " + strings.Join(v, "\n- ")
}

// serviceKeys are the keys of a service the panel runs. Everything else is a violation: a list of
// known-bad keys cannot keep up with Compose releases.
var serviceKeys = setOf("image", "build", "command", "entrypoint", "environment", "env_file", "working_dir", "user",
	"hostname", "domainname", "labels", "ports", "expose", "volumes", "depends_on", "healthcheck", "restart", "init",
	"stop_signal", "stop_grace_period", "read_only", "tmpfs", "networks", "links", "extra_hosts", "dns", "dns_search",
	"dns_opt", "cap_add", "cap_drop", "security_opt", "sysctls", "ulimits", "logging", "mem_limit", "memswap_limit",
	"mem_reservation", "cpus", "cpu_shares", "cpu_quota", "cpu_period", "pids_limit", "shm_size", "tty", "stdin_open",
	"group_add", "platform", "pull_policy", "profiles", "scale", "deploy", "configs", "secrets", "container_name",
	"annotations", "volumes_from", "network_mode", "ipc", "oom_score_adj", "name")

// ServiceKeys lists the allowed service keys (the drift test compares them with Compose's output).
func ServiceKeys() []string { return sortedKeys(serviceKeys) }

// refusedKeys are keys Compose knows that hand the host to the container (or run commands outside
// the service), with the reason shown to the user.
var refusedKeys = map[string]string{
	"use_api_socket":      "dá ao contêiner o socket do Docker (acesso total ao servidor)",
	"post_start":          "roda comandos fora do serviço com o usuário e as permissões que o arquivo escolher",
	"pre_stop":            "roda comandos fora do serviço com o usuário e as permissões que o arquivo escolher",
	"develop":             "é só para desenvolvimento local",
	"models":              "pede modelos de IA ao Docker, que o painel não oferece",
	"provider":            "delega o serviço a um plugin do Compose",
	"storage_opt":         "muda o armazenamento do Docker",
	"volume_driver":       "usa um driver de volume que o painel não controla",
	"isolation":           "muda o isolamento do contêiner",
	"credential_spec":     "só existe no Windows",
	"label_file":          "carrega rótulos de um arquivo; escreva-os em labels",
	"external_links":      "liga o serviço a contêineres de fora do projeto do Compose",
	"runtime":             "troca o runtime do contêiner",
	"gpus":                "acessa dispositivos do servidor",
	"devices":             "acessa dispositivos do servidor",
	"device_cgroup_rules": "acessa dispositivos do servidor",
	"privileged":          "dá ao contêiner acesso total ao servidor",
	"pid":                 "compartilha os processos do servidor ou de outro contêiner",
	"uts":                 "compartilha o nome do servidor",
	"userns_mode":         "desliga o isolamento de usuários",
	"cgroup":              "muda o isolamento de recursos do contêiner",
	"cgroup_parent":       "tira o contêiner dos limites do painel",
	"oom_kill_disable":    "deixa o contêiner consumir toda a memória do servidor",
}

var topKeys = setOf("name", "services", "networks", "volumes", "secrets", "configs")

var buildKeys = setOf("context", "dockerfile", "dockerfile_inline", "args", "target", "labels", "cache_from", "platforms",
	"secrets", "pull", "no_cache")

var buildRefused = map[string]string{
	"ssh": "dá ao build as chaves SSH do servidor", "network": "muda a rede do build", "privileged": "dá ao build acesso total ao servidor",
	"entitlements": "pede permissões extras ao build", "cache_to": "envia o cache do build para fora", "tags": "marca imagens com nomes escolhidos pelo arquivo",
	"additional_contexts": "lê pastas ou repositórios extras", "extra_hosts": "muda os endereços vistos pelo build", "isolation": "muda o isolamento do build",
}

var netKeys = setOf("name", "driver", "internal", "labels", "external", "ipam", "attachable", "enable_ipv6")
var secretKeys = setOf("name", "file", "content", "environment", "external", "labels")

var (
	volumeKeyRe  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,62}$`)
	imageSlugRe  = regexp.MustCompile(`[^a-z0-9._-]+`)
	sysctlOKRe   = regexp.MustCompile(`^(net\.core\.somaxconn|net\.ipv4\.ip_local_port_range|net\.ipv4\.tcp_[a-z0-9_]+)$`)
	numericUser  = regexp.MustCompile(`^[0-9]+(:[0-9]+)?$`)
	allowedBindO = setOf("propagation", "create_host_path", "selinux")
)

func setOf(l ...string) map[string]bool {
	m := make(map[string]bool, len(l))
	for _, s := range l {
		m[s] = true
	}
	return m
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func asMap(v any) map[string]any { m, _ := v.(map[string]any); return m }
func asList(v any) []any         { l, _ := v.([]any); return l }

func str(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(x)
	}
	return ""
}

// zeroValue reports an absent value: null, false, empty text, list or map.
func zeroValue(v any) bool {
	switch x := v.(type) {
	case nil:
		return true
	case bool:
		return !x
	case string:
		return x == ""
	case []any:
		return len(x) == 0
	case map[string]any:
		return len(x) == 0
	}
	return false
}

// bytesOf reads a size: a number of bytes or a text such as "256m" / "1g" / "268435456".
func bytesOf(v any) (int64, bool) {
	switch x := v.(type) {
	case float64:
		return int64(x), true
	case string:
		s := strings.ToLower(strings.TrimSpace(x))
		mult := int64(1)
		for _, u := range []struct {
			suf string
			m   int64
		}{{"gb", 1 << 30}, {"mb", 1 << 20}, {"kb", 1 << 10}, {"g", 1 << 30}, {"m", 1 << 20}, {"k", 1 << 10}, {"b", 1}} {
			if strings.HasSuffix(s, u.suf) {
				s, mult = strings.TrimSuffix(s, u.suf), u.m
				break
			}
		}
		f, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
		if err != nil {
			return 0, false
		}
		return int64(f * float64(mult)), true
	}
	return 0, false
}

func depthOf(v any, d int) int {
	switch x := v.(type) {
	case map[string]any:
		m := d
		for _, c := range x {
			m = max(m, depthOf(c, d+1))
		}
		return m
	case []any:
		m := d
		for _, c := range x {
			m = max(m, depthOf(c, d+1))
		}
		return m
	}
	return d
}

// under reports whether child is parent or lies below it (lexically).
func under(parent, child string) bool {
	rel, err := filepath.Rel(parent, child)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, "../")
}

// NoSymlinks fails when a component of target below base is a symbolic link. Nothing below a
// missing component exists, so nothing can redirect there.
func NoSymlinks(base, target string) error {
	rel, err := filepath.Rel(base, target)
	if err != nil || rel == ".." || strings.HasPrefix(rel, "../") {
		return fmt.Errorf("%q está fora de %q", target, base)
	}
	if rel == "." {
		return nil
	}
	p := base
	for _, seg := range strings.Split(filepath.ToSlash(rel), "/") {
		p = filepath.Join(p, seg)
		fi, err := os.Lstat(p)
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%q é um atalho; o caminho não pode passar por ele", seg)
		}
	}
	return nil
}

type sanitizer struct {
	p      Policy
	v      Violations
	w      []string
	res    Result
	svc    map[string]any
	mounts []bindUse
	count  int
	// declared names of the file
	nets, secrets, configs, vols map[string]any
	ingressTarget                map[string][]int
}

type bindUse struct {
	source   string
	writable bool
	service  string
}

func (s *sanitizer) bad(f string, a ...any)  { s.v = append(s.v, fmt.Sprintf(f, a...)) }
func (s *sanitizer) warn(f string, a ...any) { s.w = append(s.w, fmt.Sprintf(f, a...)) }

// SanitizeCompose checks the output of `docker compose config --format json` against the
// allowlist and returns the model the panel runs. The program runs the sanitized model written to
// disk, never the user's file, so validation and execution see the same bytes. Unknown is an error.
func SanitizeCompose(model map[string]any, p Policy) (Result, error) {
	s := &sanitizer{p: p, ingressTarget: map[string][]int{}}
	if p.Arch == "" {
		p.Arch = runtime.GOARCH
		s.p.Arch = p.Arch
	}
	if raw, err := json.Marshal(model); err != nil || len(raw) > composeMaxBytes {
		s.bad("o arquivo compose (já resolvido) passa de %d KB", composeMaxBytes>>10)
		return Result{}, s.v
	}
	if depthOf(model, 0) > composeMaxDepth {
		s.bad("o arquivo compose tem aninhamento profundo demais (máximo %d níveis)", composeMaxDepth)
		return Result{}, s.v
	}
	for _, k := range sortedKeys(model) {
		switch {
		case topKeys[k]:
		case strings.HasPrefix(k, "x-"): // extensions are dropped
		case k == "models":
			s.bad("\"models\" no topo do arquivo não é aceito: o painel não oferece modelos de IA")
		case k == "include":
			s.bad("\"include\" no topo do arquivo não é aceito: junte os arquivos em um só")
		default:
			if !zeroValue(model[k]) || p.Strict {
				s.bad("a chave \"%s\" no topo do arquivo não é aceita", k)
			}
		}
	}
	s.svc = asMap(model["services"])
	if len(s.svc) == 0 {
		s.bad("o arquivo compose não define nenhum serviço")
		return Result{}, s.v
	}
	if len(s.svc) > composeMaxServices {
		s.bad("são %d serviços; o painel aceita até %d por app", len(s.svc), composeMaxServices)
	}
	s.nets, s.secrets, s.configs, s.vols = asMap(model["networks"]), asMap(model["secrets"]), asMap(model["configs"]), asMap(model["volumes"])

	names := sortedKeys(s.svc)
	for _, n := range names {
		s.collectPorts(n, asMap(s.svc[n]))
	}
	s.pickIngress(names)

	out := map[string]any{"name": p.Project}
	services := map[string]any{}
	for _, n := range names {
		raw := asMap(s.svc[n])
		if raw == nil {
			s.bad("o serviço %q não é um objeto", n)
			continue
		}
		services[n] = s.service(n, raw)
		s.res.Services = append(s.res.Services, n)
	}
	out["services"] = services

	if nets := s.networks(); len(nets) > 0 {
		out["networks"] = nets
	}
	s.volumes()
	s.volumeCollisions()
	if sec := s.fileObjects("secrets", s.secrets); len(sec) > 0 {
		out["secrets"] = sec
	}
	if cfg := s.fileObjects("configs", s.configs); len(cfg) > 0 {
		out["configs"] = cfg
	}
	s.siblingBinds()
	if s.count > composeMaxMounts {
		s.bad("são %d montagens; o painel aceita até %d por app", s.count, composeMaxMounts)
	}
	if len(s.v) > 0 {
		return Result{}, s.v
	}
	s.res.Model, s.res.Warnings = out, s.w
	sort.Strings(s.res.Images)
	return s.res, nil
}

// ---- ingress ----

// collectPorts records the TCP ports a service declares (ports first, expose when it has none).
func (s *sanitizer) collectPorts(name string, svc map[string]any) {
	var ports []int
	for _, e := range asList(svc["ports"]) {
		if m := asMap(e); m != nil {
			if pr := str(m["protocol"]); pr != "" && pr != "tcp" {
				continue
			}
			if t, err := strconv.Atoi(str(m["target"])); err == nil && t > 0 && !slices.Contains(ports, t) {
				ports = append(ports, t)
			}
		}
	}
	if len(ports) == 0 {
		for _, e := range asList(svc["expose"]) {
			t, _, _ := strings.Cut(str(e), "/")
			if n, err := strconv.Atoi(t); err == nil && n > 0 && !slices.Contains(ports, n) {
				ports = append(ports, n)
			}
		}
	}
	s.ingressTarget[name] = ports
}

// pickIngress decides which service receives the published port.
func (s *sanitizer) pickIngress(names []string) {
	p := s.p
	switch {
	case p.IngressService != "":
		if _, ok := s.svc[p.IngressService]; !ok {
			s.bad("o serviço de entrada %q não existe no arquivo (serviços: %s)", p.IngressService, strings.Join(names, ", "))
			return
		}
		s.res.Ingress = p.IngressService
		s.res.IngressPort = p.IngressPort
		if p.IngressPort == 0 {
			switch ports := s.ingressTarget[p.IngressService]; len(ports) {
			case 1:
				s.res.IngressPort = ports[0]
			case 0:
				s.bad("o serviço %q não declara porta: informe a porta do serviço de entrada", p.IngressService)
			default:
				s.bad("o serviço %q tem várias portas (%v): informe a porta do serviço de entrada", p.IngressService, ports)
			}
		}
	case p.IngressPort > 0:
		if len(names) != 1 {
			s.bad("escolha o serviço de entrada: há %d serviços (%s) e só a porta %d foi informada", len(names), strings.Join(names, ", "), p.IngressPort)
			return
		}
		s.res.Ingress, s.res.IngressPort = names[0], p.IngressPort
	default:
		var cand []string
		for _, n := range names {
			if len(s.ingressTarget[n]) == 1 {
				cand = append(cand, n)
			}
		}
		switch {
		case len(cand) == 1:
			s.res.Ingress, s.res.IngressPort = cand[0], s.ingressTarget[cand[0]][0]
		case len(cand) > 1:
			s.bad("escolha o serviço de entrada: mais de um serviço tem uma porta (%s)", strings.Join(cand, ", "))
		}
		// No candidate at all: a stack of workers, nothing is published.
	}
}

// ---- services ----

func (s *sanitizer) service(name string, raw map[string]any) map[string]any {
	out := map[string]any{}
	where := fmt.Sprintf("serviço %q", name)
	for _, k := range sortedKeys(raw) {
		v := raw[k]
		switch {
		case serviceKeys[k]:
		case strings.HasPrefix(k, "x-"):
			continue
		case refusedKeys[k] != "":
			if k == "oom_score_adj" || !zeroValue(v) {
				s.bad("%s: \"%s\" não é aceito: %s", where, k, refusedKeys[k])
			}
			continue
		default:
			if !zeroValue(v) || s.p.Strict {
				s.bad("%s: a chave \"%s\" não é aceita pelo painel", where, k)
			}
			continue
		}
		if v == nil {
			continue
		}
		out[k] = v
	}
	// A key compose names but the panel lists as refused only when set (the check above skipped
	// zero values); oom_score_adj has its own rule below.
	if v, ok := raw["oom_score_adj"]; ok {
		if n, err := strconv.Atoi(str(v)); err == nil && n < 0 {
			s.bad("%s: oom_score_adj negativo não é aceito: protegeria o contêiner do OOM killer do servidor", where)
		}
	}
	delete(out, "name")
	delete(out, "annotations")
	if _, ok := out["container_name"]; ok {
		delete(out, "container_name")
		s.warn("%s: container_name foi ignorado (o painel dá nomes próprios aos contêineres)", where)
	}
	if v, ok := out["scale"]; ok && str(v) != "1" {
		s.bad("%s: scale %s não é aceito: apps compose rodam uma instância de cada serviço", where, str(v))
	}
	delete(out, "scale")
	s.image(name, where, out)
	s.build(name, where, out)
	s.restartInit(out)
	s.security(where, out)
	s.deploy(where, out)
	s.limits(name, where, out)
	s.userKey(where, out)
	s.simpleValues(where, out)
	s.ports(name, where, out)
	s.labels(name, out)
	s.svcNetworks(where, out)
	s.svcVolumes(name, where, out)
	s.fileRefs(where, out)
	s.envFiles(where, out)
	out["logging"] = map[string]any{"driver": "local", "options": map[string]any{"max-size": "10m", "max-file": "3"}}
	return out
}

func (s *sanitizer) image(name, where string, svc map[string]any) {
	img := str(svc["image"])
	_, hasBuild := svc["build"]
	switch {
	case hasBuild:
		slug := imageSlugRe.ReplaceAllString(strings.ToLower(name), "-")
		svc["image"] = fmt.Sprintf("%s/%s/%s:r%d", validate.ReservedImageNamespace, s.p.App, slug, s.p.Release)
		delete(svc, "pull_policy")
		s.res.Builds = append(s.res.Builds, name)
	case img == "":
		s.bad("%s: informe image ou build", where)
	default:
		if err := validate.ImageRef(img, s.p.App); err != nil {
			s.bad("%s: %v", where, err)
		} else if strings.HasPrefix(img, validate.ReservedImageNamespace+"/") || strings.Contains(img, "/"+validate.ReservedImageNamespace+"/") {
			// brpanel/<own app> is allowed by ImageRef; nothing to pull for it.
		} else if !slices.Contains(s.res.Images, img) {
			s.res.Images = append(s.res.Images, img)
		}
	}
}

func (s *sanitizer) build(name, where string, svc map[string]any) {
	v, ok := svc["build"]
	if !ok {
		return
	}
	b := asMap(v)
	if b == nil {
		s.bad("%s: build precisa ser um objeto na forma resolvida", where)
		delete(svc, "build")
		return
	}
	out := map[string]any{}
	for _, k := range sortedKeys(b) {
		bv := b[k]
		switch {
		case buildKeys[k]:
			if bv != nil {
				out[k] = bv
			}
		case buildRefused[k] != "":
			if !zeroValue(bv) {
				s.bad("%s: build.%s não é aceito: %s", where, k, buildRefused[k])
			}
		default:
			if !zeroValue(bv) || s.p.Strict {
				s.bad("%s: a chave build.%s não é aceita", where, k)
			}
		}
	}
	ctx := str(b["context"])
	switch {
	case ctx == "":
		s.bad("%s: build sem contexto", where)
	case strings.Contains(ctx, "://") || strings.HasPrefix(ctx, "git@") || strings.HasPrefix(ctx, "github.com/"):
		s.bad("%s: o contexto do build não pode ser uma URL (%s): use uma pasta do repositório", where, ctx)
	case !filepath.IsAbs(ctx):
		s.bad("%s: o contexto do build %q não é uma pasta do projeto do Compose", where, ctx)
	case !under(s.p.Dir, ctx):
		s.bad("%s: o contexto do build %q está fora da pasta do projeto do Compose", where, ctx)
	default:
		if err := NoSymlinks(s.p.Dir, ctx); err != nil {
			s.bad("%s: contexto do build: %v", where, err)
		}
		if df := str(b["dockerfile"]); df != "" {
			full := df
			if !filepath.IsAbs(df) {
				full = filepath.Join(ctx, df)
			}
			switch {
			case b["dockerfile_inline"] != nil:
			case !under(ctx, full):
				s.bad("%s: o Dockerfile %q está fora do contexto do build", where, df)
			default:
				if err := NoSymlinks(s.p.Dir, full); err != nil {
					s.bad("%s: Dockerfile do build: %v", where, err)
				}
			}
		}
	}
	if in := str(b["dockerfile_inline"]); in != "" {
		if err := validate.InlineDockerfile(in); err != nil {
			s.bad("%s: dockerfile_inline: %v", where, err)
		}
	}
	for _, c := range asList(b["cache_from"]) {
		if !strings.HasPrefix(str(c), "type=local") {
			s.bad("%s: build.cache_from só aceita cache local (type=local,...): %q", where, str(c))
		}
	}
	for _, pl := range asList(b["platforms"]) {
		if str(pl) != "linux/"+s.p.Arch {
			s.bad("%s: build.platforms só aceita a plataforma do servidor (linux/%s), não %q", where, s.p.Arch, str(pl))
		}
	}
	for _, e := range asList(b["secrets"]) {
		src := str(e)
		if m := asMap(e); m != nil {
			src = str(m["source"])
		}
		if _, ok := s.secrets[src]; !ok {
			s.bad("%s: o segredo %q do build não está declarado em secrets", where, src)
		}
	}
	svc["build"] = out
	_ = name
}

func (s *sanitizer) restartInit(svc map[string]any) {
	if str(svc["restart"]) == "" {
		svc["restart"] = "unless-stopped"
	}
	svc["init"] = true
}

func (s *sanitizer) security(where string, svc map[string]any) {
	var add []string
	for _, c := range asList(svc["cap_add"]) {
		n, err := validate.Cap(str(c))
		if err != nil {
			s.bad("%s: cap_add: %v", where, err)
			continue
		}
		add = append(add, n)
	}
	for _, c := range s.p.CapAdd {
		if !slices.Contains(add, c) {
			add = append(add, c)
		}
	}
	sort.Strings(add)
	delete(svc, "cap_add")
	delete(svc, "cap_drop")
	if len(add) > 0 {
		svc["cap_add"] = toAny(add)
	}
	if len(s.p.CapDrop) > 0 {
		svc["cap_drop"] = toAny(s.p.CapDrop)
	}
	for _, o := range asList(svc["security_opt"]) {
		switch str(o) {
		case "no-new-privileges", "no-new-privileges:true", "no-new-privileges=true":
		default:
			s.bad("%s: security_opt %q não é aceito (só no-new-privileges): desligaria uma proteção do contêiner", where, str(o))
		}
	}
	svc["security_opt"] = []any{"no-new-privileges:true"}
	if nm := str(svc["network_mode"]); nm != "" {
		switch {
		case nm == "none":
		case strings.HasPrefix(nm, "service:"):
			if _, ok := s.svc[strings.TrimPrefix(nm, "service:")]; !ok {
				s.bad("%s: network_mode %q aponta para um serviço que não existe", where, nm)
			}
		case nm == "host":
			s.bad("%s: network_mode host não é aceito: o contêiner usaria a rede do servidor", where)
		case strings.HasPrefix(nm, "container:"):
			s.bad("%s: network_mode %q não é aceito: ele entraria na rede de um contêiner de fora do app", where, nm)
		default:
			s.bad("%s: network_mode %q não é aceito (use service:<nome> ou none)", where, nm)
		}
	}
	if ipc := str(svc["ipc"]); ipc != "" && ipc != "private" && ipc != "shareable" {
		s.bad("%s: ipc %q não é aceito (só private ou shareable)", where, ipc)
	}
	for _, vf := range asList(svc["volumes_from"]) {
		t := str(vf)
		if strings.HasPrefix(t, "container:") {
			s.bad("%s: volumes_from %q não é aceito: ele copiaria as pastas de um contêiner de fora do app", where, t)
		}
	}
	switch sc := svc["sysctls"].(type) {
	case map[string]any:
		for k := range sc {
			if !sysctlOKRe.MatchString(k) {
				s.bad("%s: sysctl %q não é aceito (só net.core.somaxconn, net.ipv4.ip_local_port_range e net.ipv4.tcp_*)", where, k)
			}
		}
	case []any:
		for _, e := range sc {
			k, _, _ := strings.Cut(str(e), "=")
			if !sysctlOKRe.MatchString(k) {
				s.bad("%s: sysctl %q não é aceito (só net.core.somaxconn, net.ipv4.ip_local_port_range e net.ipv4.tcp_*)", where, k)
			}
		}
	}
	if strings.Contains(strings.ToLower(fmt.Sprint(svc["extra_hosts"])), "host-gateway") {
		s.bad("%s: extra_hosts com host-gateway não é aceito: abriria o servidor ao contêiner", where)
	}
	if v, ok := svc["shm_size"]; ok {
		if n, ok := bytesOf(v); !ok || n > composeMaxShm {
			s.bad("%s: shm_size acima de 1 GiB não é aceito", where)
		}
	}
}

func (s *sanitizer) limits(name, where string, svc map[string]any) {
	defMB := s.p.DefaultMemMB
	if defMB <= 0 {
		defMB = 1024
	}
	mem := int64(defMB) << 20
	if name == s.res.Ingress && s.p.MemoryMB > 0 {
		mem = int64(s.p.MemoryMB) << 20
	}
	if v, ok := svc["mem_limit"]; ok {
		if n, ok := bytesOf(v); ok && n > 0 && !(name == s.res.Ingress && s.p.MemoryMB > 0) {
			mem = n
		} else if !ok {
			s.bad("%s: mem_limit %q não é um tamanho válido", where, str(v))
		}
	}
	svc["mem_limit"] = strconv.FormatInt(mem, 10)
	swap := mem
	if v, ok := svc["memswap_limit"]; ok {
		if n, ok := bytesOf(v); ok && n >= mem {
			swap = min(n, 2*mem)
		}
	}
	svc["memswap_limit"] = strconv.FormatInt(swap, 10)
	pids := int64(s.p.PidsLimit)
	if pids <= 0 {
		pids = 512
	}
	if v, ok := svc["pids_limit"]; ok {
		if n, err := strconv.ParseInt(str(v), 10, 64); err == nil && n > 0 {
			pids = n
		}
	}
	svc["pids_limit"] = pids
	if name == s.res.Ingress && s.p.CPUPercent > 0 {
		svc["cpus"] = float64(s.p.CPUPercent) / 100
	}
}

// deploy folds deploy.resources.limits into the plain keys and refuses the rest.
func (s *sanitizer) deploy(where string, svc map[string]any) {
	d := asMap(svc["deploy"])
	delete(svc, "deploy")
	for _, k := range sortedKeys(d) {
		v := d[k]
		switch k {
		case "replicas":
			if n := str(v); n != "" && n != "1" {
				s.bad("%s: deploy.replicas %s não é aceito: apps compose rodam uma instância de cada serviço", where, n)
			}
		case "resources":
			r := asMap(v)
			for _, rk := range sortedKeys(r) {
				switch rk {
				case "limits":
					l := asMap(r[rk])
					for _, lk := range sortedKeys(l) {
						switch lk {
						case "memory":
							if _, has := svc["mem_limit"]; !has {
								if n, ok := bytesOf(l[lk]); ok && n > 0 {
									svc["mem_limit"] = strconv.FormatInt(n, 10)
								}
							}
						case "cpus":
							if _, ok := svc["cpus"]; !ok {
								if f, err := strconv.ParseFloat(str(l[lk]), 64); err == nil && f > 0 {
									svc["cpus"] = f
								}
							}
						case "pids":
							if n, err := strconv.ParseInt(str(l[lk]), 10, 64); err == nil && n > 0 {
								svc["pids_limit"] = n
							}
						default:
							s.bad("%s: deploy.resources.limits.%s não é aceito", where, lk)
						}
					}
				case "reservations":
					if !zeroValue(r[rk]) {
						s.bad("%s: deploy.resources.reservations não é aceito (pode pedir GPUs e dispositivos)", where)
					}
				default:
					if !zeroValue(r[rk]) {
						s.bad("%s: deploy.resources.%s não é aceito", where, rk)
					}
				}
			}
		default:
			if !zeroValue(v) {
				s.bad("%s: deploy.%s não é aceito (só resources.limits e replicas: 1)", where, k)
			}
		}
	}
}

func (s *sanitizer) userKey(where string, svc map[string]any) {
	if u := str(svc["user"]); u != "" {
		if err := validate.DockerUser(u); err != nil {
			s.bad("%s: %v", where, err)
		}
	}
}

// simpleValues refuses values of allowed keys that Docker would treat as a path or reference
// outside the app.
func (s *sanitizer) simpleValues(where string, svc map[string]any) {
	for _, k := range []string{"working_dir"} {
		if v := str(svc[k]); v != "" && !strings.HasPrefix(v, "/") {
			s.bad("%s: %s precisa ser um caminho absoluto dentro do contêiner", where, k)
		}
	}
	for _, t := range asList(svc["tmpfs"]) {
		target, _, _ := strings.Cut(str(t), ":")
		if err := validate.ContainerMount(target); err != nil {
			s.bad("%s: tmpfs %q: %v", where, target, err)
		}
	}
}

func (s *sanitizer) ports(name, where string, svc map[string]any) {
	var kept []any
	dropped := false
	for _, e := range asList(svc["ports"]) {
		m := asMap(e)
		if m == nil {
			dropped = true
			continue
		}
		t, _ := strconv.Atoi(str(m["target"]))
		if name == s.res.Ingress && t == s.res.IngressPort && (str(m["protocol"]) == "" || str(m["protocol"]) == "tcp") && len(kept) == 0 {
			kept = append(kept, ingressPort(s.p.HostPort, t))
			continue
		}
		if pub, ok := s.publishFor(t, str(m["protocol"])); ok {
			kept = append(kept, rawPort(pub))
			s.res.Published = append(s.res.Published, pub)
			continue
		}
		dropped = true
	}
	if name == s.res.Ingress && len(kept) == 0 && s.res.IngressPort > 0 {
		kept = append(kept, ingressPort(s.p.HostPort, s.res.IngressPort))
	}
	if dropped {
		s.warn("%s: portas publicadas não são aceitas: use o domínio do painel (as portas foram removidas)", where)
	}
	delete(svc, "ports")
	if len(kept) > 0 && s.p.HostPort > 0 {
		svc["ports"] = kept
	}
}

func ingressPort(host, target int) map[string]any {
	return map[string]any{"host_ip": "127.0.0.1", "published": strconv.Itoa(host), "target": float64(target), "protocol": "tcp"}
}

var reservedLabelPrefixes = []string{"brpanel.", "traefik.", "com.docker.compose."}

func (s *sanitizer) labels(name string, svc map[string]any) {
	out := map[string]any{}
	switch l := svc["labels"].(type) {
	case map[string]any:
		for k, v := range l {
			if !slices.ContainsFunc(reservedLabelPrefixes, func(p string) bool { return strings.HasPrefix(k, p) }) {
				out[k] = v
			}
		}
	case []any:
		for _, e := range l {
			k, v, _ := strings.Cut(str(e), "=")
			if !slices.ContainsFunc(reservedLabelPrefixes, func(p string) bool { return strings.HasPrefix(k, p) }) {
				out[k] = v
			}
		}
	}
	out["brpanel.managed"] = "1"
	out["brpanel.kind"] = "app"
	out["brpanel.app"] = s.p.App
	out["brpanel.service"] = name
	svc["labels"] = out
}

func (s *sanitizer) svcNetworks(where string, svc map[string]any) {
	nets := map[string]any{}
	switch n := svc["networks"].(type) {
	case map[string]any:
		for k, v := range n {
			if _, ok := s.nets[k]; !ok && k != "default" {
				s.bad("%s: a rede %q não está declarada em networks", where, k)
			}
			if c := asMap(v); c != nil {
				for ck := range c {
					switch ck {
					case "aliases", "ipv4_address", "ipv6_address", "priority":
					default:
						if !zeroValue(c[ck]) {
							s.bad("%s: a opção %q da rede %q não é aceita", where, ck, k)
						}
					}
				}
			}
			nets[k] = v
		}
	case []any:
		for _, k := range n {
			nets[str(k)] = nil
		}
	}
	if str(svc["network_mode"]) != "" {
		delete(svc, "networks")
		return
	}
	if len(nets) == 0 {
		nets["default"] = nil
	}
	for _, n := range s.p.Networks {
		if _, ok := nets[n]; !ok {
			nets[n] = nil
		}
	}
	svc["networks"] = nets
}

func (s *sanitizer) fileRefs(where string, svc map[string]any) {
	for _, kind := range []struct {
		key  string
		decl map[string]any
	}{{"secrets", s.secrets}, {"configs", s.configs}} {
		for _, e := range asList(svc[kind.key]) {
			src := str(e)
			if m := asMap(e); m != nil {
				src = str(m["source"])
				for k := range m {
					switch k {
					case "source", "target", "uid", "gid", "mode":
					default:
						s.bad("%s: %s: a opção %q não é aceita", where, kind.key, k)
					}
				}
			}
			if _, ok := kind.decl[src]; !ok {
				s.bad("%s: %s %q não está declarado", where, kind.key, src)
			}
		}
	}
}

func (s *sanitizer) envFiles(where string, svc map[string]any) {
	for _, e := range asList(svc["env_file"]) {
		p := str(e)
		if m := asMap(e); m != nil {
			p = str(m["path"])
		}
		if p == "" || !filepath.IsAbs(p) || !under(s.p.Dir, p) {
			s.bad("%s: env_file %q precisa ficar dentro da pasta do projeto do Compose", where, p)
			continue
		}
		if err := NoSymlinks(s.p.Dir, p); err != nil {
			s.bad("%s: env_file: %v", where, err)
		}
	}
}

// ---- volumes ----

func (s *sanitizer) svcVolumes(name, where string, svc map[string]any) {
	var out []any
	for _, e := range asList(svc["volumes"]) {
		m := asMap(e)
		if m == nil {
			s.bad("%s: volume em forma curta; o painel espera a forma resolvida", where)
			continue
		}
		s.count++
		typ, src, target := str(m["type"]), str(m["source"]), str(m["target"])
		if typ != "tmpfs" || target != "" {
			if err := validate.ContainerMount(target); err != nil {
				s.bad("%s: montagem em %q: %v", where, target, err)
				continue
			}
		}
		ro, _ := m["read_only"].(bool)
		switch typ {
		case "tmpfs":
			out = append(out, m)
		case "volume":
			if src == "" { // anonymous volume: Docker keeps it, "down -v" removes it
				out = append(out, map[string]any{"type": "volume", "target": target, "read_only": ro})
				break
			}
			if _, ok := s.vols[src]; !ok {
				s.bad("%s: o volume %q não está declarado em volumes", where, src)
				continue
			}
			if !volumeKeyRe.MatchString(src) {
				s.bad("%s: nome de volume %q inválido (use letras, números, . _ -)", where, src)
				continue
			}
			if v := asMap(m["volume"]); v != nil {
				for k, x := range v {
					if k == "subpath" && str(x) != "" {
						s.bad("%s: volume.subpath não é aceito (o volume vira uma pasta do painel)", where)
					}
				}
			}
			vname := volumeFolder(src)
			host := filepath.Join(s.p.VolumesDir, vname)
			s.noteVolume(src, vname, host, name, str(svc["user"]), target)
			s.mount(host, !ro, name)
			out = append(out, map[string]any{"type": "bind", "source": host, "target": target, "read_only": ro, "bind": map[string]any{"create_host_path": true}})
		case "bind":
			if b := asMap(m["bind"]); b != nil {
				for k, x := range b {
					if !allowedBindO[k] && !zeroValue(x) {
						s.bad("%s: bind.%s não é aceito", where, k)
					}
				}
				if pr := str(b["propagation"]); pr != "" && pr != "rprivate" {
					s.bad("%s: bind.propagation %q não é aceito (só rprivate)", where, pr)
				}
			}
			if !filepath.IsAbs(src) {
				s.bad("%s: origem de bind %q precisa ser um caminho absoluto", where, src)
				continue
			}
			host := filepath.Clean(src)
			switch {
			case under(s.p.VolumesDir, host) && filepath.Dir(host) == filepath.Clean(s.p.VolumesDir):
				// exactly a volume root of the app
				if err := NoSymlinks(s.p.VolumesDir, host); err != nil {
					s.bad("%s: bind %q: %v", where, src, err)
				}
				s.mount(host, !ro, name)
			case (under(s.p.Dir, host) && s.p.Dir != "") || (s.p.FilesDir != "" && under(s.p.FilesDir, host)):
				base := s.p.Dir
				if !under(base, host) {
					base = s.p.FilesDir
				}
				if !ro {
					s.bad("%s: o bind %q da pasta do projeto do Compose precisa ser somente leitura (read_only: true): para guardar dados use um volume nomeado, que vira uma pasta em Armazenamento", where, src)
					continue
				}
				if err := NoSymlinks(base, host); err != nil {
					s.bad("%s: bind %q: %v", where, src, err)
					continue
				}
				s.mount(host, false, name)
			default:
				s.bad("%s: o bind %q aponta para fora do app: só pastas do projeto do Compose (somente leitura) ou volumes nomeados são aceitos", where, src)
				continue
			}
			out = append(out, map[string]any{"type": "bind", "source": host, "target": target, "read_only": ro})
		case "image":
			s.bad("%s: montagem do tipo image não é aceita", where)
		case "npipe", "cluster":
			s.bad("%s: montagem do tipo %s não é aceita", where, typ)
		default:
			s.bad("%s: tipo de montagem %q não é aceito", where, typ)
		}
	}
	delete(svc, "volumes")
	if len(out) > 0 {
		svc["volumes"] = out
	}
}

func (s *sanitizer) mount(source string, writable bool, service string) {
	s.mounts = append(s.mounts, bindUse{source: source, writable: writable, service: service})
}

func (s *sanitizer) noteVolume(key, vname, host, service, user, target string) {
	for i := range s.res.Volumes {
		if s.res.Volumes[i].Key == key {
			if !slices.Contains(s.res.Volumes[i].Services, service) {
				s.res.Volumes[i].Services = append(s.res.Volumes[i].Services, service)
			}
			if s.res.Volumes[i].User == "" && numericUser.MatchString(user) {
				s.res.Volumes[i].User = user
			}
			return
		}
	}
	v := VolumeDir{Key: key, Name: vname, Source: host, Target: target, Services: []string{service}}
	if numericUser.MatchString(user) {
		v.User = user
	}
	s.res.Volumes = append(s.res.Volumes, v)
}

// siblingBinds refuses a source that lies inside another source a container can write: that
// service could swap a folder for a symbolic link to "/" and Docker resolves the sources again at
// every start, with no panel check.
func (s *sanitizer) siblingBinds() {
	for i, a := range s.mounts {
		for j, b := range s.mounts {
			if i == j || a.source == b.source || !a.writable {
				continue
			}
			if under(a.source, b.source) {
				s.bad("o bind %q fica dentro de %q, que o serviço %q pode escrever: ele poderia trocar a pasta por um atalho", b.source, a.source, a.service)
			}
		}
	}
}

func (s *sanitizer) volumes() {
	for _, k := range sortedKeys(s.vols) {
		v := asMap(s.vols[k])
		if ext, _ := v["external"].(bool); ext {
			s.bad("o volume %q é external: volumes de fora do app não são aceitos", k)
			continue
		}
		if len(asMap(v["driver_opts"])) > 0 {
			s.bad("o volume %q usa driver_opts: um volume local com type=none,o=bind seria um bind disfarçado", k)
		}
		if d := str(v["driver"]); d != "" && d != "local" {
			s.bad("o volume %q usa o driver %q: só local é aceito", k, d)
		}
		if n := str(v["name"]); n != "" && n != s.p.Project+"_"+k {
			s.bad("o volume %q define name: %q; o nome é escolhido pelo painel (ele poderia ligar o app a um volume de outro app)", k, n)
		}
		if !volumeKeyRe.MatchString(k) {
			s.bad("nome de volume %q inválido (use letras, números, . _ -)", k)
		}
	}
	sort.Slice(s.res.Volumes, func(i, j int) bool { return s.res.Volumes[i].Key < s.res.Volumes[j].Key })
}

// ---- networks, secrets, configs ----

func (s *sanitizer) networks() map[string]any {
	out := map[string]any{}
	for _, k := range sortedKeys(s.nets) {
		n := asMap(s.nets[k])
		for _, nk := range sortedKeys(n) {
			switch {
			case netKeys[nk] || nk == "ipam":
			case !zeroValue(n[nk]) || s.p.Strict:
				s.bad("a rede %q: a chave \"%s\" não é aceita", k, nk)
			}
		}
		name := str(n["name"])
		if ext, _ := n["external"].(bool); ext {
			if !slices.Contains(s.p.Networks, name) {
				s.bad("a rede %q é external (%q): só as redes de bancos que o app referencia podem ser external", k, name)
				continue
			}
			out[k] = map[string]any{"name": name, "external": true}
			continue
		}
		if name != "" && name != s.p.Project+"_"+k {
			s.bad("a rede %q define name: %q; o nome é escolhido pelo painel (ela poderia entrar na rede de outro app)", k, name)
			continue
		}
		if len(asMap(n["driver_opts"])) > 0 {
			s.bad("a rede %q usa driver_opts, que não é aceito", k)
		}
		if d := str(n["driver"]); d != "" && d != "bridge" {
			s.bad("a rede %q usa o driver %q (macvlan, ipvlan e overlay não são aceitos): só bridge", k, d)
		}
		if ip := asMap(n["ipam"]); len(ip) > 0 && !zeroValue(ip) {
			s.bad("a rede %q usa ipam: sub-redes escolhidas pelo arquivo podem colidir com as do servidor", k)
		}
		o := map[string]any{"name": s.p.Project + "_" + k}
		for _, f := range []string{"internal", "attachable", "enable_ipv6"} {
			if b, ok := n[f].(bool); ok && b {
				o[f] = true
			}
		}
		if l := asMap(n["labels"]); len(l) > 0 {
			o["labels"] = l
		}
		out[k] = o
	}
	for _, n := range s.p.Networks {
		out[n] = map[string]any{"name": n, "external": true}
	}
	return out
}

func (s *sanitizer) fileObjects(kind string, decl map[string]any) map[string]any {
	out := map[string]any{}
	for _, k := range sortedKeys(decl) {
		o := asMap(decl[k])
		for _, ok := range sortedKeys(o) {
			if !secretKeys[ok] && (!zeroValue(o[ok]) || s.p.Strict) {
				s.bad("%s %q: a chave \"%s\" não é aceita", kind, k, ok)
			}
		}
		if ext, _ := o["external"].(bool); ext {
			s.bad("%s %q é external: não é aceito", kind, k)
			continue
		}
		if n := str(o["name"]); n != "" && n != s.p.Project+"_"+k {
			s.bad("%s %q define name: %q; o nome é escolhido pelo painel", kind, k, n)
			continue
		}
		c := map[string]any{"name": s.p.Project + "_" + k}
		if f := str(o["file"]); f != "" {
			switch {
			case !filepath.IsAbs(f):
				s.bad("%s %q: file %q precisa ficar dentro da pasta do projeto do Compose", kind, k, f)
			case under(s.p.Dir, f):
				if err := NoSymlinks(s.p.Dir, f); err != nil {
					s.bad("%s %q: %v", kind, k, err)
				}
			case s.p.FilesDir != "" && under(s.p.FilesDir, f):
				if err := NoSymlinks(s.p.FilesDir, f); err != nil {
					s.bad("%s %q: %v", kind, k, err)
				}
			default:
				s.bad("%s %q: file %q fica fora da pasta do projeto do Compose", kind, k, f)
			}
			c["file"] = f
		}
		for _, f := range []string{"content", "environment"} {
			if v, ok := o[f]; ok && v != nil {
				c[f] = v
			}
		}
		out[k] = c
	}
	return out
}

func toAny(l []string) []any {
	out := make([]any, len(l))
	for i, s := range l {
		out[i] = s
	}
	return out
}

// ModelImages lists the image references of a sanitized model.
func ModelImages(model map[string]any) []string {
	var out []string
	for _, svc := range asMap(model["services"]) {
		if img := str(asMap(svc)["image"]); img != "" && !slices.Contains(out, img) {
			out = append(out, img)
		}
	}
	sort.Strings(out)
	return out
}

// RewriteHostPaths calls fn with every host path of a sanitized model that is read again after the
// deploy, each time compose loads the model or Docker starts a container: bind sources (named
// volumes included, they are binds by now), env_file paths and the file of secrets and configs.
// What fn returns replaces the path. Build contexts are left out on purpose: `up` always runs with
// --no-build, so only the build of the release itself reads them.
func RewriteHostPaths(model map[string]any, fn func(string) (string, error)) error {
	svcs := asMap(model["services"])
	for _, name := range sortedKeys(svcs) {
		svc := asMap(svcs[name])
		for _, e := range asList(svc["volumes"]) {
			m := asMap(e)
			if m == nil || str(m["type"]) != "bind" {
				continue
			}
			p, err := fn(str(m["source"]))
			if err != nil {
				return err
			}
			m["source"] = p
		}
		envs := asList(svc["env_file"])
		for i, e := range envs {
			if m := asMap(e); m != nil {
				p, err := fn(str(m["path"]))
				if err != nil {
					return err
				}
				m["path"] = p
			} else if s, ok := e.(string); ok {
				p, err := fn(s)
				if err != nil {
					return err
				}
				envs[i] = p
			}
		}
	}
	for _, top := range []string{"secrets", "configs"} {
		objs := asMap(model[top])
		for _, k := range sortedKeys(objs) {
			o := asMap(objs[k])
			f := str(o["file"])
			if f == "" {
				continue
			}
			p, err := fn(f)
			if err != nil {
				return err
			}
			o["file"] = p
		}
	}
	return nil
}

// volumeFolder turns a volume key of the file into the name of its folder, which is also its name
// in Armazenamento (a-z, 0-9 and -, starting with a letter, at most 32 characters).
func volumeFolder(key string) string {
	b := []byte(strings.ToLower(key))
	for i, c := range b {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9') {
			b[i] = '-'
		}
	}
	n := strings.Trim(string(b), "-")
	if n == "" || n[0] < 'a' || n[0] > 'z' {
		n = "v" + n
	}
	if len(n) > 32 {
		n = strings.TrimRight(n[:32], "-")
	}
	return n
}

// volumeCollisions refuses two keys of the file that would share one folder.
func (s *sanitizer) volumeCollisions() {
	seen := map[string]string{}
	for _, k := range sortedKeys(s.vols) {
		n := volumeFolder(k)
		if other, ok := seen[n]; ok {
			s.bad("os volumes %q e %q dariam a mesma pasta (%s): renomeie um deles", other, k, n)
		}
		seen[n] = k
	}
}

// PublishedPort is an opt-in raw mapping of the app (store.DockerSpec.Publish) the compose file
// may use: a service `ports` entry whose target and protocol match is rewritten to the host
// address and port the admin chose, every other entry is still dropped.
type PublishedPort struct {
	HostIP    string
	Host      int
	Container int
	Proto     string // tcp | udp
}

// publishFor returns the opt-in mapping an entry with this target and protocol asks for.
func (s *sanitizer) publishFor(target int, proto string) (PublishedPort, bool) {
	if proto == "" {
		proto = "tcp"
	}
	for _, p := range s.p.Publish {
		if p.Container == target && p.Proto == proto {
			return p, true
		}
	}
	return PublishedPort{}, false
}

func rawPort(p PublishedPort) map[string]any {
	return map[string]any{"host_ip": p.HostIP, "published": strconv.Itoa(p.Host), "target": float64(p.Container), "protocol": p.Proto}
}
