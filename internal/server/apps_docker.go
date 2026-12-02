package server

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/viniciusdev772/br_panel/internal/store"
	"github.com/viniciusdev772/br_panel/internal/validate"
)

// dockerSourcesNow are the sources a docker app can use in this version of the panel; the other
// ones named in validate.DockerSources arrive with the packages that implement them.
var dockerSourcesNow = []string{"image", "dockerfile", "auto", "compose"}

// runtimeOf reads the runtime of a new app from the form: "" and "systemd" are the native one.
func runtimeOf(r *http.Request) (string, error) {
	switch v := strings.TrimSpace(r.PostFormValue("runtime")); v {
	case "", "systemd":
		return store.RuntimeSystemd, nil
	case "docker":
		return store.RuntimeDocker, nil
	default:
		return "", fmt.Errorf("runtime inválido %q (use systemd ou docker)", v)
	}
}

// applyDockerForm reads the docker fields into a.Docker. On edit it starts from the stored spec
// and overlays only what the form posted, so the fields that are not form inputs (Keep,
// StopTimeout, PidsLimit, Platform, BuildSecrets, Stride, Publish...) survive an edit. A browser
// form marks itself with docker_form: there an unchecked box is simply absent and means off.
func applyDockerForm(r *formReader, a *store.App, old *store.App) error {
	spec := store.DockerSpec{Source: "image"}
	if old != nil {
		spec = old.Docker
	}
	browser := r.has("docker_form")
	text := func(key string, cur string) string {
		if r.has(key) {
			return strings.TrimSpace(r.value(key))
		}
		return cur
	}
	flag := func(key string, cur bool) bool {
		switch r.value(key) {
		case "on":
			return true
		case "off":
			return false
		}
		if browser {
			return false
		}
		return cur
	}
	spec.Source = text("docker_source", spec.Source)
	if spec.Source == "" {
		spec.Source = "image"
	}
	if err := validate.DockerSource(spec.Source); err != nil {
		return err
	}
	if !contains(dockerSourcesNow, spec.Source) {
		return fmt.Errorf("a origem %q de apps Docker ainda não está disponível nesta versão: use image, dockerfile, auto ou compose", spec.Source)
	}
	spec.Dockerfile = text("dockerfile", spec.Dockerfile)
	spec.Context = text("docker_context", spec.Context)
	spec.Target = text("docker_target", spec.Target)
	spec.Platform = text("docker_platform", spec.Platform)
	spec.BuildArgs = strings.ReplaceAll(text("build_args", spec.BuildArgs), "\r\n", "\n")
	if r.has("dockerfile_inline") {
		spec.DockerfileInline = strings.ReplaceAll(r.value("dockerfile_inline"), "\r\n", "\n")
		if strings.TrimSpace(spec.DockerfileInline) == "" {
			spec.DockerfileInline = ""
		}
	}
	spec.Pull = flag("docker_pull", spec.Pull)
	spec.Image = text("image", spec.Image)
	spec.Registry = text("registry", spec.Registry)
	spec.Command = text("docker_cmd", spec.Command)
	spec.User = text("docker_user", spec.User)
	spec.HealthPath = text("health_path", spec.HealthPath)
	spec.HealthHost = text("health_host", spec.HealthHost)
	spec.Strategy = text("strategy", spec.Strategy)
	spec.Hardening = text("hardening", spec.Hardening)
	if r.has("container_port") {
		n, err := strconv.Atoi(strings.TrimSpace(r.value("container_port")))
		if err != nil && strings.TrimSpace(r.value("container_port")) != "" {
			return errors.New("a porta do contêiner precisa ser um número")
		}
		spec.ContainerPort = n
	}
	spec.HealthAny = flag("health_any", spec.HealthAny)
	spec.ReadOnly = flag("read_only", spec.ReadOnly)
	if r.has("cap_add") || browser {
		var caps []string
		for _, v := range r.values("cap_add") {
			for _, c := range strings.Split(v, ",") {
				if c = strings.TrimSpace(c); c != "" {
					caps = append(caps, c)
				}
			}
		}
		canon, err := validate.Caps(caps)
		if err != nil {
			return err
		}
		spec.CapAdd = canon
	}

	if spec.Source == "image" {
		if spec.Image == "" {
			return errors.New("informe a imagem (ex.: nginx:1.27 ou ghcr.io/dono/app:v1)")
		}
		if err := validate.ImageRef(spec.Image, a.Name); err != nil {
			return err
		}
	}
	if spec.Source == "compose" {
		if err := applyComposeForm(r, a, &spec); err != nil {
			return err
		}
	}
	if spec.Source == "auto" {
		// The generated Dockerfile has no ARG, secret mounts or stages to pick: only the platform
		// and the pull policy apply.
		spec.Dockerfile, spec.Context, spec.Target, spec.DockerfileInline, spec.BuildArgs, spec.BuildSecrets = "", "", "", "", "", nil
		if err := validate.BuildPlatform(spec.Platform); err != nil {
			return err
		}
	}
	if spec.Source == "dockerfile" {
		if err := validateBuildFields(&spec, a.Env, text("build_secrets", strings.Join(spec.BuildSecrets, ","))); err != nil {
			return err
		}
	}
	if spec.Registry != "" {
		if err := validate.RegistryName(spec.Registry); err != nil {
			return err
		}
	}
	if err := validate.ContainerPort(spec.ContainerPort); err != nil {
		return err
	}
	if spec.Command != "" {
		if _, err := validate.CommandWords(spec.Command); err != nil {
			return err
		}
	}
	for _, err := range []error{validate.DockerUser(spec.User), validate.HealthPath(spec.HealthPath),
		validate.DockerStrategy(spec.Strategy), validate.DockerHardening(spec.Hardening)} {
		if err != nil {
			return err
		}
	}
	if h := spec.HealthHost; h != "" && net.ParseIP(h) == nil {
		if err := validate.Domain(h); err != nil {
			return errors.New("host do healthcheck inválido: use um domínio ou um IP")
		}
	}
	if err := applyPublishForm(r, a, &spec); err != nil {
		return err
	}
	if spec.Strategy == store.DockerStrategyBlueGreen {
		spec.Strategy = "" // the default is stored as nothing
	}
	if spec.ContainerPort > 0 && spec.IsBlueGreen() && a.Domain == "" {
		return errors.New("sem domínio não há Nginx para trocar de versão sem parada: informe um domínio ou escolha a estratégia recreate (o app fica só em 127.0.0.1)")
	}
	// The stride (size of one blue/green port block) is fixed at creation and only ever grows.
	grown := *a
	grown.Docker = spec
	spec.Stride = max(spec.Stride, grown.ColorSlots())
	a.Docker = spec
	// Native-only fields mean nothing to a container, except for the auto source: there the build
	// and start commands (empty = derived from the project), the monorepo folder and the watched
	// paths shape the generated Dockerfile.
	if spec.Source != "auto" {
		a.BuildCmd, a.StartCmd, a.RootDir, a.WatchPaths = "", "", "", ""
	}
	return nil
}

func contains(l []string, v string) bool {
	for _, x := range l {
		if x == v {
			return true
		}
	}
	return false
}

// formReader is the posted form, with the lookups applyDockerForm needs.
type formReader struct{ f map[string][]string }

func (r *formReader) has(k string) bool        { _, ok := r.f[k]; return ok }
func (r *formReader) values(k string) []string { return r.f[k] }
func (r *formReader) value(k string) string {
	if v := r.f[k]; len(v) > 0 {
		return v[0]
	}
	return ""
}

// checkDockerRefs verifies what a docker app names that lives in the database: its registry.
func (s *Server) checkDockerRefs(a store.App) error {
	if a.IsDocker() && a.Docker.Registry != "" {
		if _, ok := s.store.GetRegistry(a.Docker.Registry); !ok {
			return fmt.Errorf("o registro %q não existe (cadastre em Docker > Registros)", a.Docker.Registry)
		}
	}
	return nil
}

// nameFromImage derives an app name from an image reference: ghcr.io/dono/meu-app:v1 -> meu-app.
func nameFromImage(img string) string {
	base := img
	if i := strings.LastIndex(base, "/"); i >= 0 {
		base = base[i+1:]
	}
	base, _, _ = strings.Cut(base, "@")
	base, _, _ = strings.Cut(base, ":")
	n := strings.Trim(nameSlug.ReplaceAllString(strings.ToLower(base), "-"), "-")
	if len(n) > 32 {
		n = strings.Trim(n[:32], "-")
	}
	return n
}

var nameSlug = regexp.MustCompile(`[^a-z0-9]+`)

// validateDockerMount checks a storage entry of a docker app: the target is a path INSIDE the
// container (so /etc/nginx/conf.d is fine), and a host source goes through the bind-source deny
// list instead of the host-target rules.
func validateDockerMount(m store.Mount, dataDir string) error {
	if err := validate.MountName(m.Name); err != nil {
		return err
	}
	if err := validate.ContainerMount(m.Target); err != nil {
		return err
	}
	switch m.Kind {
	case store.MountVolume:
		if m.Source != "" || m.Content != "" {
			return errors.New("um volume não tem origem nem conteúdo")
		}
	case store.MountBind:
		if m.Content != "" {
			return errors.New("uma pasta do servidor não tem conteúdo")
		}
		if !strings.HasPrefix(m.Source, "/") {
			return errors.New("origem: use um caminho absoluto do servidor, como /srv/dados")
		}
		return validate.DockerBindSource(m.Source, dataDir)
	case store.MountFile:
		if m.Source != "" {
			return errors.New("um arquivo não tem origem")
		}
		if len(m.Content) > validate.MaxFileBytes {
			return fmt.Errorf("o arquivo passa de %d KB", validate.MaxFileBytes>>10)
		}
		if strings.ContainsRune(m.Content, 0) {
			return errors.New("o arquivo só pode ter texto")
		}
	default:
		return errors.New("tipo de armazenamento inválido")
	}
	return nil
}

// validateBuildFields checks what a Dockerfile build reads: the paths, the stage, the platform,
// the build args (never secrets) and the names of the variables exposed as BuildKit secrets.
// When the form did not post build_secrets (an edit from the CLI) the stored names are kept, but
// they must still exist in the app's variables.
func validateBuildFields(spec *store.DockerSpec, env, secretsText string) error {
	if spec.DockerfileInline != "" {
		if err := validate.InlineDockerfile(spec.DockerfileInline); err != nil {
			return err
		}
		spec.Dockerfile, spec.Context = "", "" // an inline file is built in its own empty context
	} else {
		if spec.Dockerfile != "" {
			if err := validate.RelPath("Dockerfile", spec.Dockerfile); err != nil {
				return err
			}
		}
		if spec.Context != "" {
			if err := validate.RelPath("Contexto do build", spec.Context); err != nil {
				return err
			}
		}
	}
	if err := validate.BuildTarget(spec.Target); err != nil {
		return err
	}
	if err := validate.BuildPlatform(spec.Platform); err != nil {
		return err
	}
	if _, err := validate.BuildArgs(spec.BuildArgs); err != nil {
		return err
	}
	names, err := validate.BuildSecretNames(secretsText, env)
	if err != nil {
		return err
	}
	spec.BuildSecrets = names
	return nil
}

var composeServiceRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,62}$`)

// maxComposeInline is the size of a pasted compose file (the sanitizer's own limit).
const maxComposeInline = 256 << 10

// applyComposeForm reads and checks the compose fields. A compose app runs one instance of each
// service, replaced in place: replicas are forced to 1, the strategy to recreate, and autoscale
// is refused. A pasted file wins over a path in the repository.
func applyComposeForm(r *formReader, a *store.App, spec *store.DockerSpec) error {
	if r.has("compose_file") {
		spec.ComposeFile = strings.TrimSpace(r.value("compose_file"))
	}
	if r.has("compose_inline") {
		spec.ComposeInline = strings.ReplaceAll(r.value("compose_inline"), "\r\n", "\n")
		if strings.TrimSpace(spec.ComposeInline) == "" {
			spec.ComposeInline = ""
		}
	}
	if r.has("compose_service") {
		spec.ComposeService = strings.TrimSpace(r.value("compose_service"))
	}
	if r.has("compose_port") {
		raw := strings.TrimSpace(r.value("compose_port"))
		n, err := strconv.Atoi(raw)
		if err != nil && raw != "" {
			return errors.New("a porta do serviço de entrada precisa ser um número")
		}
		spec.ComposePort = n
	}
	if spec.ComposeInline != "" {
		if len(spec.ComposeInline) > maxComposeInline {
			return fmt.Errorf("o arquivo compose passa de %d KB", maxComposeInline>>10)
		}
		if strings.ContainsRune(spec.ComposeInline, 0) {
			return errors.New("o arquivo compose só pode ter texto")
		}
		spec.ComposeFile = ""
	}
	if spec.ComposeFile != "" {
		if err := validate.RelPath("Arquivo compose", spec.ComposeFile); err != nil {
			return err
		}
	}
	if spec.ComposeService != "" && !composeServiceRe.MatchString(spec.ComposeService) {
		return errors.New("nome de serviço inválido: use letras, números, . _ -")
	}
	if err := validate.ContainerPort(spec.ComposePort); err != nil {
		return err
	}
	if a.AutoScale.Enabled {
		return errors.New("o autoscale não existe para apps compose: cada serviço roda em uma instância")
	}
	a.Replicas = 1
	spec.Strategy = store.DockerStrategyRecreate
	spec.Image, spec.Dockerfile, spec.Context, spec.Target, spec.DockerfileInline, spec.BuildArgs, spec.BuildSecrets = "", "", "", "", "", "", nil
	spec.Command = ""
	return nil
}

// applyPublishForm reads the opt-in raw TCP/UDP ports (textarea "publish", one HOST:CONTAINER[/udp]
// per line, 0.0.0.0: prefix for the whole world). The confirmations "publish_public" and
// "publish_low" are only needed for entries that were not already saved, so editing something else
// never asks again. A browser form always carries the textarea; the CLI sends it only to change it.
func applyPublishForm(r *formReader, a *store.App, spec *store.DockerSpec) error {
	if r.has("publish") || r.has("docker_form") {
		var lines []string
		for _, v := range r.values("publish") {
			lines = append(lines, validate.SplitPublish(v)...)
		}
		known := map[string]bool{}
		for _, p := range spec.Publish {
			known[validate.Published{HostIP: p.IP(), Host: p.Host, Container: p.Container, Proto: p.Protocol()}.String()] = true
		}
		opt := validate.PublishOptions{Public: r.value("publish_public") == "on", Low: r.value("publish_low") == "on"}
		var list []store.PublishedPort
		seen := map[string]bool{}
		for _, l := range lines {
			p, err := validate.ParsePublish(l, opt)
			if err != nil {
				// An entry saved earlier stays valid without asking again.
				q, err2 := validate.ParsePublish(l, validate.PublishOptions{Public: true, Low: true})
				if err2 != nil || !known[q.String()] {
					return err
				}
				p = q
			}
			key := strconv.Itoa(p.Host) + "/" + p.Proto
			if seen[key] {
				return fmt.Errorf("a porta %d/%s foi informada duas vezes", p.Host, p.Proto)
			}
			seen[key] = true
			list = append(list, store.PublishedPort{Host: p.Host, Container: p.Container, Proto: p.Proto, HostIP: p.HostIP})
		}
		if len(list) > validate.MaxPublish {
			return fmt.Errorf("no máximo %d portas publicadas por app", validate.MaxPublish)
		}
		spec.Publish = list
	}
	if len(spec.Publish) == 0 {
		return nil
	}
	// A fixed host port has one owner: no second color, no replicas.
	spec.Strategy = store.DockerStrategyRecreate
	return validate.PublishWith(len(spec.Publish), spec.Strategy, a.Replicas, a.AutoScale.Enabled)
}

// publishText spells one published port the way the form and the CLI read it back.
func publishText(p store.PublishedPort) string {
	return validate.Published{HostIP: p.IP(), Host: p.Host, Container: p.Container, Proto: p.Protocol()}.String()
}

// publishLines is the textarea value of the "Portas TCP/UDP" field: one mapping per line.
func publishLines(list []store.PublishedPort) string {
	var out []string
	for _, p := range list {
		out = append(out, publishText(p))
	}
	return strings.Join(out, "\n")
}
