// Package templates is the catalog of one-click apps (n8n, Uptime Kuma, Gitea, Vaultwarden…). A
// template is a preset for an ordinary app: repository or generated files, build and start
// commands, variables (some with generated secrets) and persistent storage; and/or a Docker preset
// (an image or an inline compose file). This package only describes presets with plain fields:
// the server turns a Plan into the app, and the deployer runs it like any other app.
package templates

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
)

// RefPrefix starts the Repo of an app whose files come from a template instead of Git.
const RefPrefix = "template:"

// VersionVar is the variable that carries the chosen version into the build commands.
const VersionVar = "TPL_VERSION"

// Runtimes of an app (the values of the store package, repeated here to stay a leaf).
const (
	RuntimeSystemd = "systemd"
	RuntimeDocker  = "docker"
)

// EnvVar is one variable of the new app.
type EnvVar struct {
	Key    string
	Value  string // may use {{domain}}
	Secret bool   // Value is ignored; a random 256-bit hex string is generated per install
	When   string // "", "domain" (only with a domain) or "nodomain" (only without)
}

// Endpoint is one more port of a container app that can be reached by its own domain.
type Endpoint struct {
	ID    string // short key: the install form field is "domain_<ID>" and env values may use {{domain_<ID>}}
	Label string // what it is, as shown to people ("API S3")
	Hint  string // help text of the domain field
	Use   string // how to use it once installed, shown on the app page
	Port  int    // port inside the container
}

// Mount is a persistent storage folder of the new app (a panel "volume"); the app reads its real
// path from VOLUME_<NAME>.
type Mount struct{ Name, Target string }

// DockerMount is storage of a container app. Target is an absolute path INSIDE the container. With
// Content it is a text file kept by the panel and mounted read-only; without, a volume.
type DockerMount struct {
	Name, Target string
	Content      string
}

// DBNeed is a database the app cannot work without. The panel creates it as a container database
// and puts ${{name.URL}} in the variable Var.
type DBNeed struct {
	Kind string // postgres, mysql, mongodb or redis
	Var  string // variable of the app that receives the connection URL
}

// PublishPort is a TCP port of the container published on the same-or-another port of the server.
type PublishPort struct{ Host, Container int }

// TLSFiles describes where the container reads the certificate of the app's domain.
type TLSFiles struct {
	// Dir is an absolute folder inside the container that receives fullchain.pem and privkey.pem
	// (read-only there, written by the panel, 0600).
	Dir string
	// Reload is how the software learns of a renewed certificate: "hup" sends SIGHUP.
	Reload string
}

// TLS reload methods.
const ReloadHUP = "hup"

// DockerPreset is how a template runs as a container: a ready image, or an inline compose file.
type DockerPreset struct {
	// Image is the reference to run, pinned by tag; {{version}} is replaced by the chosen version.
	// Where the vendor publishes a digest it is recorded next to the entry as a comment.
	Image string
	// Version and VersionHint are the default tag and its help text for this runtime.
	Version, VersionHint string
	Port                 int // port the app listens on inside the container (the compose ingress port)
	Cmd                  string
	User                 string // uid[:gid]; empty = the image's
	HealthPath           string // empty = TCP connect
	Caps                 []string
	Env                  []EnvVar
	Mounts               []DockerMount
	Needs                []DBNeed
	// Endpoints are more ports of the container that may get their own domain (the S3 API of
	// MinIO beside its console). Each is published on a loopback host port the panel picks, so
	// a preset with endpoints always deploys with the recreate strategy and one instance.
	Endpoints []Endpoint
	// Publish lists raw TCP ports published on every address of the server (0.0.0.0), such as
	// the mail ports. Docker ignores the firewall (UFW) for published ports, so the template
	// must carry a Confirm field and the install is refused without the person ticking it.
	Publish []PublishPort
	// TLSFiles asks the panel to keep fullchain.pem and privkey.pem of the app's domain inside
	// the container, for software that terminates TLS itself (a mail server).
	TLSFiles *TLSFiles

	// Compose replaces Image: an inline compose file ({{version}} works here too). The variables of
	// Env reach it through ${NAME} interpolation. ComposeService is the service that gets the port.
	Compose        string
	ComposeService string

	// Devices are host devices the container needs: "/dev/kvm" gives an emulator the processor's
	// hardware virtualization. The install is refused on a server without it (server/emulators.go).
	Devices []string
	// ShmMB is the size of /dev/shm (a browser inside the container needs more than Docker's 64 MiB).
	ShmMB int
	// StopTimeout is how many seconds the container gets to shut down (a Windows guest needs ~2 min).
	StopTimeout int
	// Arch lists the processor architectures the image exists for ("amd64"); empty = any.
	Arch []string
	// ImageByArch replaces Image on a server with that processor (dockurr/windows-arm on arm64).
	ImageByArch map[string]string
	// ImageField names a choice question whose answer replaces {{image}} in Image: the variants of
	// a desktop (Ubuntu or Debian, with Firefox or Chromium) are different images.
	ImageField string
}

// imageChoiceRe is an image name with an optional tag, as the answer of an ImageField question
// ("ubuntu-vnc-xfce-firefox-g3:24.04"): it is written into the image reference.
var imageChoiceRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._/-]{0,99}(:[A-Za-z0-9][A-Za-z0-9._-]{0,39})?$`)

// KVMDevice is the device of hardware virtualization.
const KVMDevice = "/dev/kvm"

// Screen is a graphical screen (a VNC viewer in the browser, served by the container on its main
// port) that the panel shows inside the app page, through its own proxy (server/screen.go).
type Screen struct {
	// Path is where the viewer opens, relative to the container's root ("vnc.html?autoconnect=true",
	// "" = the root). The panel serves it under a path of its own, so the viewer must use relative
	// addresses; where it builds an address from the host root (noVNC 1.5 does for its WebSocket),
	// {{base}} gives it that path ("path={{base}}websockify" -> "tela/<app>/<token>/websockify").
	Path string
	// Hint tells people how to use it ("Toque na tela para usar o teclado").
	Hint string
	// PasswordKey is the app variable with the viewer's password (VNC_PASSWORD): the panel hands it
	// to noVNC in the link (&password=), so a logged-in person never types it. Behind the panel the
	// screen is already guarded by the session and the signed link; the password still protects a
	// screen opened by its own domain.
	PasswordKey string
}

// Template describes one installable app.
type Template struct {
	ID          string
	Name        string
	Category    string
	Icon        string // Material icon
	Summary     string
	Description string
	Docs        string // upstream documentation
	After       string // what to do once it is running
	// DomainLabel and DomainHint name the main domain in the install form when "Domínio" alone
	// would be ambiguous (MinIO: the console, beside the API endpoint). Empty = the generic text.
	DomainLabel, DomainHint string
	// MainLabel names the main domain on the app page ("Console web"); empty = "Endereço principal".
	// MainUse says what to do with it; {{url}} becomes the address ("Painel: {{url}}/wp-admin").
	MainLabel, MainUse string
	// NeedsDomain refuses an install without a domain: the app does not work by IP (HTTPS only
	// clients, absolute links).
	NeedsDomain bool
	// NeedsHTTPS also refuses the automatic sslip.io address, which is HTTP only (Vaultwarden:
	// the browser only gives its web vault the crypto API on a secure origin).
	NeedsHTTPS bool
	// Fields are the questions of the install form beyond name, domain and version (EasyPanel
	// style); each answer becomes a variable of the app, for both runtimes.
	Fields []Field
	// Credentials are the logins shown under "Como acessar" (Coolify shows its generated
	// SERVICE_PASSWORD_* the same way), read from the app's variables after the install.
	Credentials []Credential

	// Source: Repo+version-as-branch when Repo is set, otherwise Files written on every deploy.
	// A template without Start has no systemd form (it only exists as a Docker preset).
	Repo        string
	Files       map[string]string
	Version     string // default; installs may override it
	VersionHint string

	Requires []string // programs the build needs (node, npm, curl…)
	Build    string
	Start    string
	Env      []EnvVar
	Mounts   []Mount
	MemoryMB int // advice shown on the page; the app is created without a limit

	// Docker is the container form of the template; nil = systemd only.
	Docker *DockerPreset
	// Screen is the screen the app page shows (emulators, remote desktops); nil = none.
	Screen *Screen
	// DiskGB is advice shown on the page: the free disk the app needs (an emulator's image and disk).
	DiskGB int
}

// NeedsKVM reports whether the container form needs the processor's hardware virtualization.
func (t Template) NeedsKVM() bool {
	return t.Docker != nil && slices.Contains(t.Docker.Devices, KVMDevice)
}

// Ref is the Repo value of a files-based app made from t.
func (t Template) Ref() string { return RefPrefix + t.ID }

// FilesBased reports whether the sources are generated files rather than a Git checkout.
func (t Template) FilesBased() bool { return t.Repo == "" }

// HasSystemd reports whether the template can run as a systemd service.
func (t Template) HasSystemd() bool { return t.Start != "" }

// HasDocker reports whether the template can run as a container.
func (t Template) HasDocker() bool { return t.Docker != nil }

// Runtimes lists the runtimes the template supports, the default (systemd) first.
func (t Template) Runtimes() []string {
	var out []string
	if t.HasSystemd() {
		out = append(out, RuntimeSystemd)
	}
	if t.HasDocker() {
		out = append(out, RuntimeDocker)
	}
	return out
}

// DefaultRuntime is the runtime used when the person does not choose: systemd where it exists.
func (t Template) DefaultRuntime() string {
	if t.HasSystemd() {
		return RuntimeSystemd
	}
	return RuntimeDocker
}

// DefaultVersion is the version an install of runtime rt uses when none is typed.
func (t Template) DefaultVersion(rt string) string {
	if rt == RuntimeDocker && t.Docker != nil {
		return t.Docker.Version
	}
	return t.Version
}

// VersionHintFor is the help text of the version field for runtime rt.
func (t Template) VersionHintFor(rt string) string {
	if rt == RuntimeDocker && t.Docker != nil {
		return t.Docker.VersionHint
	}
	return t.VersionHint
}

var idRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)

// versionRe is deliberately narrow: the version ends up in a branch name, in an image tag and,
// quoted, in a shell command of the build.
var versionRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,39}$`)

// ValidVersion reports whether v can be used as an install version.
func ValidVersion(v string) bool { return versionRe.MatchString(v) && !strings.Contains(v, "..") }

// All returns the catalog ordered by category and name.
func All() []Template {
	out := append([]Template(nil), catalog...)
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Category != out[j].Category {
			return out[i].Category < out[j].Category
		}
		return out[i].Name < out[j].Name
	})
	return out
}

// Get finds a template by id.
func Get(id string) (Template, bool) {
	for _, t := range catalog {
		if t.ID == id {
			return t, true
		}
	}
	return Template{}, false
}

// ForRepo finds the template an app was made from: by its "template:<id>" reference, or, for
// Git-based templates, by the repository URL. Container apps have no template repository.
func ForRepo(repo string) (Template, bool) {
	if id, ok := strings.CutPrefix(repo, RefPrefix); ok {
		return Get(id)
	}
	for _, t := range catalog {
		if t.Repo != "" && t.Repo == repo {
			return t, true
		}
	}
	return Template{}, false
}

// Input is what the person fills in.
type Input struct {
	Name    string // app name (validated by the caller)
	Domain  string // optional, validated by the caller
	Version string // empty = the template default
	Runtime string // "" = the template's default runtime
	// Domains are the optional domains of the endpoints, by Endpoint.ID (validated by the caller).
	Domains map[string]string
	// Fields are the answers to the template's Fields, by variable name (absent = the default).
	Fields map[string]string
	// PlainHTTP: Domain is served over HTTP only (an automatic sslip.io address), so the
	// addresses written into the app's variables use http://.
	PlainHTTP bool
	// Arch is the processor of the server the app goes to ("" = unknown): it picks ImageByArch.
	Arch string
}

// PlanEndpoint is an endpoint of the install: the container port and the domain chosen for it.
type PlanEndpoint struct {
	Label, Domain string
	Port          int
}

// PlanNeed is a database the install must create before the first deploy.
type PlanNeed struct {
	Kind string
	Name string // database name (also the host name containers reach it at)
	Var  string
}

// DockerPlan is the container half of a Plan.
type DockerPlan struct {
	Image          string // empty for a compose template
	Port           int
	Cmd, User      string
	HealthPath     string
	Caps           []string
	Compose        string
	ComposeService string
	Mounts         []DockerMount
	Needs          []PlanNeed
	Endpoints      []PlanEndpoint
	// Publish are the raw ports to publish on 0.0.0.0 (already confirmed by the person); TLSDir and
	// TLSReload carry the preset's TLSFiles.
	Publish           []PublishPort
	TLSDir, TLSReload string
	// Devices, ShmMB and StopTimeout come from the preset as they are.
	Devices     []string
	ShmMB       int
	StopTimeout int
}

// Plan is the app and storage to create.
type Plan struct {
	Runtime                    string
	Repo, Branch, Build, Start string
	Env                        string // KEY=value lines
	Mounts                     []Mount
	Docker                     *DockerPlan // set when Runtime is docker
}

// NeedName is the name of the database an app of this name gets for need n.
func NeedName(app string, n DBNeed) string {
	short := map[string]string{"postgres": "pg", "mysql": "my", "mongodb": "mongo", "redis": "redis"}[n.Kind]
	if short == "" {
		short = n.Kind
	}
	return app + "-" + short
}

// Instantiate turns the template and the input into what the panel stores. Secrets are random
// here, once per install, and live only in the app's variables.
func (t Template) Instantiate(in Input) (Plan, error) {
	rt := in.Runtime
	if rt == "" {
		rt = t.DefaultRuntime()
	}
	switch {
	case rt != RuntimeSystemd && rt != RuntimeDocker:
		return Plan{}, fmt.Errorf("execução inválida: %q (use systemd ou docker)", rt)
	case rt == RuntimeSystemd && !t.HasSystemd():
		return Plan{}, fmt.Errorf("%s só existe como contêiner Docker: use a execução docker", t.Name)
	case rt == RuntimeDocker && !t.HasDocker():
		return Plan{}, fmt.Errorf("%s não tem versão em contêiner Docker: use a execução systemd", t.Name)
	}
	version := in.Version
	if version == "" && rt == RuntimeDocker {
		for _, f := range t.Fields {
			if f.Version {
				version = f.answer(in.Fields) // checked against the list with the other answers
			}
		}
	}
	if version == "" {
		version = t.DefaultVersion(rt)
	}
	if version != "" && !ValidVersion(version) {
		return Plan{}, fmt.Errorf("versão inválida: use letras, números, ponto, hífen e sublinhado (até 40 caracteres)")
	}
	if t.NeedsHTTPS && in.PlainHTTP {
		return Plan{}, fmt.Errorf("%s só funciona com HTTPS: o endereço automático (sslip.io) é só HTTP. Use um domínio próprio", t.Name)
	}
	if t.NeedsDomain && in.Domain == "" {
		return Plan{}, fmt.Errorf("%s precisa de um domínio com SSL para funcionar: informe o domínio", t.Name)
	}
	if rt == RuntimeDocker {
		return t.instantiateDocker(in, version)
	}
	p := Plan{Runtime: rt, Repo: t.Ref(), Branch: "main", Build: t.Build, Start: t.Start, Mounts: append([]Mount(nil), t.Mounts...)}
	if t.Repo != "" {
		p.Repo, p.Branch = t.Repo, version
	}
	var env []string
	if version != "" {
		env = append(env, VersionVar+"="+version)
	}
	lines, err := t.envWithFields(t.Env, in, nil)
	if err != nil {
		return Plan{}, err
	}
	p.Env = strings.Join(append(env, lines...), "\n")
	return p, nil
}

func (t Template) instantiateDocker(in Input, version string) (Plan, error) {
	d := *t.Docker
	sub := func(s string) string { return strings.ReplaceAll(s, "{{version}}", version) }
	plan := &DockerPlan{Image: sub(t.imageFor(in)), Port: d.Port, Cmd: d.Cmd, User: d.User, HealthPath: d.HealthPath,
		Caps: append([]string(nil), d.Caps...), Compose: sub(d.Compose), ComposeService: d.ComposeService,
		Mounts: append([]DockerMount(nil), d.Mounts...), Devices: append([]string(nil), d.Devices...), ShmMB: d.ShmMB, StopTimeout: d.StopTimeout}
	lines, err := t.envWithFields(d.Env, in, in.Domains)
	if err != nil {
		return Plan{}, err
	}
	plan.Publish = append([]PublishPort(nil), d.Publish...)
	if d.TLSFiles != nil {
		plan.TLSDir, plan.TLSReload = d.TLSFiles.Dir, d.TLSFiles.Reload
	}
	for _, n := range d.Needs {
		name := NeedName(in.Name, n)
		plan.Needs = append(plan.Needs, PlanNeed{Kind: n.Kind, Name: name, Var: n.Var})
		lines = append(lines, n.Var+"=${{"+name+".URL}}")
	}
	for _, e := range d.Endpoints {
		plan.Endpoints = append(plan.Endpoints, PlanEndpoint{Label: e.Label, Domain: in.Domains[e.ID], Port: e.Port})
	}
	return Plan{Runtime: RuntimeDocker, Env: strings.Join(lines, "\n"), Docker: plan}, nil
}

// envWithFields is envLines followed by the answers of the install form, which win over a
// preset variable of the same name.
func (t Template) envWithFields(vars []EnvVar, in Input, extra map[string]string) ([]string, error) {
	lines, err := envLines(vars, in.Domain, in.PlainHTTP, extra)
	if err != nil {
		return nil, err
	}
	answers, err := fieldLinesFor(t.Fields, in.Fields, in.Domain)
	if err != nil {
		return nil, err
	}
	return append(withoutKeys(lines, t.Fields), answers...), nil
}

// envLines renders the variables that apply to this install. extra holds the endpoint domains:
// a variable with When "domain_<id>" only exists when that domain was given.
func envLines(vars []EnvVar, domain string, plainHTTP bool, extra map[string]string) ([]string, error) {
	var env []string
	for _, e := range vars {
		if (e.When == "domain" && domain == "") || (e.When == "nodomain" && domain != "") {
			continue
		}
		if id, ok := strings.CutPrefix(e.When, "domain_"); ok && extra[id] == "" {
			continue
		}
		v := e.Value
		if plainHTTP {
			v = strings.ReplaceAll(v, "https://{{domain}}", "http://{{domain}}")
		}
		v = strings.ReplaceAll(v, "{{domain}}", domain)
		for id, dom := range extra {
			v = strings.ReplaceAll(v, "{{domain_"+id+"}}", dom)
		}
		if strings.Contains(v, "{{secret}}") {
			b := make([]byte, 24)
			if _, err := rand.Read(b); err != nil {
				return nil, err
			}
			v = strings.ReplaceAll(v, "{{secret}}", hex.EncodeToString(b))
		}
		if e.Secret {
			b := make([]byte, 32)
			if _, err := rand.Read(b); err != nil {
				return nil, err
			}
			v = hex.EncodeToString(b)
		}
		env = append(env, e.Key+"="+v)
	}
	return env, nil
}

// Validate checks the catalog itself; a test runs it so a bad entry never ships.
func Validate(t Template) error {
	switch {
	case !idRe.MatchString(t.ID):
		return fmt.Errorf("id inválido: %q", t.ID)
	case t.Name == "" || t.Summary == "" || t.Category == "":
		return fmt.Errorf("%s: faltam nome, resumo ou categoria", t.ID)
	case !t.HasSystemd() && !t.HasDocker():
		return fmt.Errorf("%s: precisa de comando de início (systemd) ou de uma receita Docker", t.ID)
	case t.Version != "" && !ValidVersion(t.Version):
		return fmt.Errorf("%s: versão padrão inválida", t.ID)
	}
	if t.HasSystemd() {
		switch {
		case t.Repo == "" && len(t.Files) == 0:
			return fmt.Errorf("%s: precisa de repositório ou arquivos", t.ID)
		case t.Repo != "" && !strings.HasPrefix(t.Repo, "https://"):
			return fmt.Errorf("%s: repositório precisa ser https", t.ID)
		}
	}
	for name := range t.Files {
		if name == "" || strings.HasPrefix(name, "/") || strings.Contains(name, "..") {
			return fmt.Errorf("%s: nome de arquivo inválido: %q", t.ID, name)
		}
	}
	if err := validateFields(t.ID, t); err != nil {
		return err
	}
	if s := t.Screen; s != nil {
		switch {
		case t.Docker == nil || t.Docker.Compose != "":
			return fmt.Errorf("%s: a tela precisa de uma receita Docker com imagem (ela sai da porta principal)", t.ID)
		case !screenPathRe.MatchString(strings.ReplaceAll(s.Path, ScreenBase, "x")) || strings.Contains(s.Path, ".."):
			return fmt.Errorf("%s: caminho da tela inválido: %q (relativo, sem / no começo)", t.ID, s.Path)
		case s.PasswordKey != "" && (!strings.Contains(s.Path, "?") || !slices.ContainsFunc(t.Fields, func(f Field) bool { return f.Key == s.PasswordKey })):
			return fmt.Errorf("%s: a senha da tela precisa ser uma pergunta do modelo e o caminho precisa ter parâmetros (?)", t.ID)
		}
	}
	if d := t.Docker; d != nil {
		return validateDocker(t.ID, *d, t.Fields, t.NeedsDomain && t.NeedsHTTPS)
	}
	return nil
}

// ScreenBase is replaced in Screen.Path by the panel's path of the screen, without the leading "/".
const ScreenBase = "{{base}}"

// screenPathRe: a relative path with an optional plain query; "" is the root.
var screenPathRe = regexp.MustCompile(`^([A-Za-z0-9][A-Za-z0-9._/-]*)?(\?[A-Za-z0-9_=&.-]*)?$`)

func validateDocker(id string, d DockerPreset, tplFields []Field, httpsDomain bool) error {
	switch {
	case (d.Image == "") == (d.Compose == ""):
		return fmt.Errorf("%s: a receita Docker precisa de imagem ou de arquivo compose (só um)", id)
	case d.Port < 1 || d.Port > 65535:
		return fmt.Errorf("%s: porta do contêiner fora do intervalo", id)
	case d.Version != "" && !ValidVersion(d.Version):
		return fmt.Errorf("%s: versão Docker padrão inválida", id)
	case d.Compose != "" && d.ComposeService == "":
		return fmt.Errorf("%s: o compose precisa dizer qual serviço recebe a porta", id)
	case d.Compose == "" && d.ComposeService != "":
		return fmt.Errorf("%s: serviço compose sem arquivo compose", id)
	case (strings.Contains(d.Image, "{{version}}") || strings.Contains(d.Compose, "{{version}}")) && d.Version == "":
		return fmt.Errorf("%s: {{version}} sem versão padrão", id)
	case slices.ContainsFunc(d.Devices, func(dev string) bool { return dev != KVMDevice }) || len(d.Devices) > 1:
		return fmt.Errorf("%s: o único dispositivo permitido é %s", id, KVMDevice)
	case len(d.Devices) > 0 && d.Compose != "":
		return fmt.Errorf("%s: dispositivos só valem para receitas com imagem", id)
	case d.ShmMB < 0 || d.ShmMB > 4096 || d.StopTimeout < 0 || d.StopTimeout > 600:
		return fmt.Errorf("%s: /dev/shm vai até 4096 MB e o tempo para desligar até 600 s", id)
	case slices.ContainsFunc(d.Arch, func(a string) bool { return a != "amd64" && a != "arm64" }):
		return fmt.Errorf("%s: arquitetura desconhecida em %v (use amd64 ou arm64)", id, d.Arch)
	case strings.Contains(d.Image, "{{image}}") != (d.ImageField != ""):
		return fmt.Errorf("%s: {{image}} na imagem e ImageField andam juntos", id)
	}
	for arch, img := range d.ImageByArch {
		if !slices.Contains(d.Arch, arch) || img == "" || d.Compose != "" ||
			strings.Contains(img, "{{version}}") != strings.Contains(d.Image, "{{version}}") || strings.Contains(img, "{{image}}") != strings.Contains(d.Image, "{{image}}") {
			return fmt.Errorf("%s: imagem para %s precisa estar em Arch e usar as mesmas marcas da imagem principal", id, arch)
		}
	}
	if d.ImageField != "" {
		i := slices.IndexFunc(tplFields, func(f Field) bool { return f.Key == d.ImageField })
		if i < 0 || tplFields[i].KindOf() != FieldChoice ||
			slices.ContainsFunc(tplFields[i].Choices, func(c Choice) bool { return !imageChoiceRe.MatchString(c.Value) || strings.Contains(c.Value, "..") }) {
			return fmt.Errorf("%s: ImageField precisa ser uma lista cujas opções são nomes de imagem", id)
		}
	}
	if i := slices.IndexFunc(tplFields, func(f Field) bool { return f.Version }); i >= 0 && (!strings.Contains(d.Image, "{{version}}") || tplFields[i].Default != d.Version) {
		return fmt.Errorf("%s: a pergunta %s escolhe a versão: a imagem usa {{version}} e o padrão dela é a versão padrão", id, tplFields[i].Key)
	}
	seen := map[string]bool{}
	for _, m := range d.Mounts {
		switch {
		case m.Name == "" || !strings.HasPrefix(m.Target, "/"):
			return fmt.Errorf("%s: montagem %q precisa de nome e destino absoluto", id, m.Name)
		case seen[m.Name] || seen[m.Target]:
			return fmt.Errorf("%s: montagem repetida: %s", id, m.Name)
		case strings.Contains(m.Target, "docker.sock"):
			return fmt.Errorf("%s: o socket do Docker não pode ser montado", id)
		case d.Compose != "":
			return fmt.Errorf("%s: um compose declara os próprios volumes", id)
		}
		seen[m.Name], seen[m.Target] = true, true
	}
	for _, n := range d.Needs {
		if n.Var == "" || !map[string]bool{"postgres": true, "mysql": true, "mongodb": true, "redis": true}[n.Kind] {
			return fmt.Errorf("%s: banco necessário inválido: %+v", id, n)
		}
	}
	if len(d.Publish) > 0 {
		if d.Compose != "" {
			return fmt.Errorf("%s: portas publicadas só valem para receitas com imagem", id)
		}
		confirmed := false
		for _, f := range tplFields {
			confirmed = confirmed || f.Confirm
		}
		if !confirmed {
			return fmt.Errorf("%s: portas publicadas para a internet exigem um campo de confirmação (Confirm)", id)
		}
		seenHost := map[int]bool{}
		for _, p := range d.Publish {
			switch {
			case p.Host < 1 || p.Host > 65535 || p.Container < 1 || p.Container > 65535:
				return fmt.Errorf("%s: porta publicada fora do intervalo: %+v", id, p)
			case p.Host == 22 || p.Host == 80 || p.Host == 443:
				return fmt.Errorf("%s: a porta %d é do SSH ou do Nginx", id, p.Host)
			case seenHost[p.Host]:
				return fmt.Errorf("%s: porta publicada repetida: %d", id, p.Host)
			}
			seenHost[p.Host] = true
		}
	}
	if f := d.TLSFiles; f != nil {
		switch {
		case !strings.HasPrefix(f.Dir, "/") || strings.Contains(f.Dir, "..") || strings.ContainsAny(f.Dir, " \t\n:"):
			return fmt.Errorf("%s: pasta do certificado inválida: %q", id, f.Dir)
		case f.Reload != "" && f.Reload != ReloadHUP:
			return fmt.Errorf("%s: recarga do certificado desconhecida: %q", id, f.Reload)
		case !httpsDomain:
			return fmt.Errorf("%s: o certificado no contêiner exige NeedsDomain e NeedsHTTPS", id)
		case d.Compose != "":
			return fmt.Errorf("%s: o certificado no contêiner só vale para receitas com imagem", id)
		}
	}
	ports := map[int]bool{d.Port: true}
	for _, e := range d.Endpoints {
		switch {
		case !endpointIDRe.MatchString(e.ID) || e.Label == "":
			return fmt.Errorf("%s: endpoint precisa de id (letras minúsculas) e rótulo: %+v", id, e)
		case e.Port < 1 || e.Port > 65535 || ports[e.Port]:
			return fmt.Errorf("%s: porta do endpoint %s inválida ou repetida", id, e.ID)
		case d.Compose != "":
			return fmt.Errorf("%s: endpoints só valem para receitas com imagem", id)
		}
		ports[e.Port] = true
	}
	return nil
}

var endpointIDRe = regexp.MustCompile(`^[a-z][a-z0-9]{0,15}$`)

// EndpointField is the name of the install form field that holds the domain of endpoint e.
func EndpointField(e Endpoint) string { return "domain_" + e.ID }

// Endpoints lists the extra ports of the Docker preset that can get their own domain.
func (t Template) Endpoints() []Endpoint {
	if t.Docker == nil {
		return nil
	}
	return t.Docker.Endpoints
}

// DockerImage is the image reference of the Docker preset with the default answers filled in.
func (t Template) DockerImage() string {
	if t.Docker == nil {
		return ""
	}
	return strings.ReplaceAll(t.imageFor(Input{}), "{{version}}", t.DefaultVersion(RuntimeDocker))
}

// imageFor is the preset's image for the install: the one of the server's processor, with the
// answer of the ImageField question in place of {{image}}. {{version}} is left for the caller.
func (t Template) imageFor(in Input) string {
	d := t.Docker
	img := d.Image
	if a := d.ImageByArch[in.Arch]; a != "" {
		img = a
	}
	if d.ImageField != "" {
		for _, f := range t.Fields {
			if f.Key == d.ImageField {
				img = strings.ReplaceAll(img, "{{image}}", f.answer(in.Fields))
			}
		}
	}
	return img
}

// Categories lists the categories of the catalog, in catalog order, without repeats.
func Categories() []string {
	var out []string
	for _, t := range catalog {
		if !slices.Contains(out, t.Category) {
			out = append(out, t.Category)
		}
	}
	return out
}
