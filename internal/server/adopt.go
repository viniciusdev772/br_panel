package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"path"
	"regexp"
	"strings"
	"time"

	"github.com/viniciusdev772/br_panel/internal/cluster"
	"github.com/viniciusdev772/br_panel/internal/cron"
	"github.com/viniciusdev772/br_panel/internal/s3"
	"github.com/viniciusdev772/br_panel/internal/store"
	"github.com/viniciusdev772/br_panel/internal/templates"
	"github.com/viniciusdev772/br_panel/internal/validate"
)

// Adopting an existing BR Panel (docs/adr/0010, cluster/adopt.go): clusterReg is the panel's side.
// The old server is not trusted more than a browser: every field goes through the same validators
// as the forms, and the whole bundle is recorded in one transaction or not at all.

// InviteName implements cluster.Adopter.
func (c clusterReg) InviteName(hash string) (string, error) { return c.st.InviteName(hash) }

var (
	hexSumRe   = regexp.MustCompile(`^[0-9a-f]{64}$`)
	bcryptRe   = regexp.MustCompile(`^\$2[aby]\$[0-9]{2}\$[./A-Za-z0-9]{53}$`)
	dbIdentRe  = regexp.MustCompile(`^[A-Za-z0-9_]{0,63}$`)
	imageTagRe = regexp.MustCompile(`^[A-Za-z0-9._:/@-]{0,300}$`)
)

var adoptDBKinds = map[string]bool{"postgres": true, "mysql": true, "mariadb": true, "mongodb": true, "redis": true}

// adoptBuild is a validated bundle in the shapes the store records.
type adoptBuild struct {
	apps    []store.AdoptedApp
	dbs     []store.AdoptedDatabase
	regs    []store.Registry
	targets []store.BackupTarget
}

// unmarshalOpt decodes an optional JSON blob into v.
func unmarshalOpt(raw json.RawMessage, v any) error {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	return json.Unmarshal(raw, v)
}

// appOf validates one adopted app (every field, its storage, tasks, releases) and maps it.
func (c clusterReg) appOf(x cluster.AdoptApp, node, dataDir string) (store.AdoptedApp, error) {
	var ad store.AdoptedApp
	a := store.App{Name: x.Name, Repo: x.Repo, Branch: x.Branch, BuildCmd: x.BuildCmd, StartCmd: x.StartCmd, Port: x.Port,
		Domain: x.Domain, AutoDeploy: x.AutoDeploy, Env: x.Env, Replicas: max(x.Replicas, 1), MemoryMB: x.MemoryMB,
		CPUPercent: x.CPUPercent, RateLimit: x.RateLimit, RootDir: x.RootDir, WatchPaths: x.WatchPaths, Kind: x.Kind, Node: node,
		Runtime: x.Runtime, PortOff: x.PortOff, ActiveN: x.ActiveN}
	if a.Runtime != store.RuntimeSystemd && a.Runtime != store.RuntimeDocker {
		return ad, errors.New("tipo de execução inválido")
	}
	if err := unmarshalOpt(x.Docker, &a.Docker); err != nil {
		return ad, fmt.Errorf("configuração Docker ilegível: %w", err)
	}
	if err := unmarshalOpt(x.Web, &a.Web); err != nil {
		return ad, fmt.Errorf("opções do site ilegíveis: %w", err)
	}
	if err := unmarshalOpt(x.AutoScale, &a.AutoScale); err != nil {
		return ad, fmt.Errorf("ajuste automático ilegível: %w", err)
	}
	if a.PortOff < 0 || a.PortOff > 4096 || a.ActiveN < 0 || a.ActiveN > validate.MaxReplicas {
		return ad, errors.New("bloco de portas inválido")
	}
	// Kind is a label the panel wrote itself ("Node.js", "Template: n8n"); it is only shown.
	if len(a.Kind) > 100 || strings.ContainsAny(a.Kind, "\n\r\x00") {
		return ad, errors.New("tipo de projeto inválido")
	}
	checks := []error{validate.Name(a.Name), validate.Branch(a.Branch),
		validate.Command("Comando de build", a.BuildCmd, false), validate.Command("Comando de início", a.StartCmd, false),
		validate.Port(a.Port), validate.Domain(a.Domain), validate.Scale(a.Replicas, a.MemoryMB, a.CPUPercent, a.RateLimit)}
	// The repository: a template app has its files written by the panel, an image-only Docker app
	// has none; everything else goes through the same check as the form.
	switch {
	case strings.HasPrefix(a.Repo, templates.RefPrefix):
		if _, ok := templates.ForRepo(a.Repo); !ok {
			checks = append(checks, fmt.Errorf("modelo %q desconhecido neste painel (versões diferentes?)", a.Repo))
		}
	case a.Runtime == store.RuntimeDocker && a.Repo == "":
	default:
		checks = append(checks, validate.Repo(a.Repo))
	}
	for _, err := range checks {
		if err != nil {
			return ad, err
		}
	}
	var err error
	if a.RootDir, err = validate.RootDir(a.RootDir); err != nil {
		return ad, err
	}
	if a.WatchPaths, err = validate.WatchPaths(a.WatchPaths); err != nil {
		return ad, err
	}
	if _, err = validate.ParseEnv(a.Env); err != nil {
		return ad, err
	}
	if err := validateAdoptDocker(a); err != nil {
		return ad, err
	}
	if err := validateAdoptWeb(a.Web); err != nil {
		return ad, err
	}
	if s := a.AutoScale; s.Enabled && (s.Min < 1 || s.Max < s.Min || s.Max > validate.MaxReplicas || s.TargetCPU < 0 || s.TargetCPU > 100 || s.TargetMem < 0 || s.TargetMem > 100) {
		return ad, errors.New("ajuste automático inválido")
	}
	ad.App = a
	for _, m := range x.Mounts {
		sm := store.Mount{App: a.Name, Name: m.Name, Kind: m.Kind, Source: m.Source, Target: m.Target, Content: m.Content}
		if err := validateAdoptMount(a, sm, dataDir); err != nil {
			return ad, fmt.Errorf("pasta %q: %w", m.Name, err)
		}
		ad.Mounts = append(ad.Mounts, sm)
	}
	if len(x.Jobs) > store.MaxJobsPerApp {
		return ad, errors.New("tarefas demais")
	}
	for _, j := range x.Jobs {
		err := validate.JobName(j.Name)
		if err == nil {
			_, err = cron.Parse(j.Schedule)
		}
		if err == nil {
			err = errors.Join(validate.JobCommand(j.Command), validate.JobService(j.Service), validate.JobTimeout(j.Timeout))
		}
		if err == nil && j.Service != "" && !(a.IsDocker() && a.Docker.Source == "compose") {
			err = errServiceNeedsCompose
		}
		if err != nil {
			return ad, fmt.Errorf("tarefa %q: %w", j.Name, err)
		}
		ad.Jobs = append(ad.Jobs, store.Job{Name: j.Name, Schedule: j.Schedule, Command: j.Command, Service: j.Service, Enabled: j.Enabled, Timeout: j.Timeout})
	}
	if len(x.Releases) > 0 && !a.IsDocker() {
		return ad, errors.New("só apps Docker têm versões")
	}
	if len(x.Releases) > 100 {
		return ad, errors.New("versões demais")
	}
	seen := map[int]bool{}
	for _, r := range x.Releases {
		rel, err := adoptRelease(a.Name, r)
		if err != nil {
			return ad, fmt.Errorf("versão %d: %w", r.Seq, err)
		}
		if seen[r.Seq] {
			return ad, fmt.Errorf("versão %d repetida", r.Seq)
		}
		seen[r.Seq] = true
		ad.Releases = append(ad.Releases, store.AdoptedRelease{Release: rel, Active: r.Active})
	}
	if x.VolumeBkp != "" {
		if _, err := validate.BackupSchedule(x.VolumeBkp); err != nil {
			return ad, err
		}
	}
	if x.BackupTgt != "" {
		if err := validate.Name(x.BackupTgt); err != nil {
			return ad, errors.New("destino de backup inválido")
		}
	}
	if x.DeployTok != "" && !hexSumRe.MatchString(x.DeployTok) {
		return ad, errors.New("segredo da URL de publicação inválido")
	}
	ad.VolumeBackup, ad.BackupTarget, ad.DeployToken = x.VolumeBkp, x.BackupTgt, x.DeployTok
	return ad, nil
}

// validateAdoptDocker checks the DockerSpec of a docker app the way the app form does.
func validateAdoptDocker(a store.App) error {
	if !a.IsDocker() {
		if a.Docker.Source != "" {
			return errors.New("só apps Docker têm configuração Docker")
		}
		return nil
	}
	spec := a.Docker
	if err := validate.DockerSource(spec.Source); err != nil {
		return err
	}
	if spec.Image != "" {
		if err := validate.ImageRef(spec.Image, a.Name); err != nil {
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
	if spec.Stride < 0 || spec.Stride > 64 {
		return errors.New("tamanho do bloco de portas inválido")
	}
	for _, err := range []error{validate.DockerUser(spec.User), validate.HealthPath(spec.HealthPath),
		validate.DockerStrategy(spec.Strategy), validate.DockerHardening(spec.Hardening)} {
		if err != nil {
			return err
		}
	}
	if _, err := validate.Caps(spec.CapAdd); err != nil {
		return err
	}
	if len(spec.Publish) > 32 {
		return errors.New("portas publicadas demais")
	}
	for _, p := range spec.Publish {
		// The canonical spelling below drops an address or protocol it does not know, so those two
		// are checked as stored: "::" or another interface must not slip in as "local".
		if (p.HostIP != "" && p.HostIP != validate.PublishLocalIP && p.HostIP != validate.PublishPublicIP) || (p.Proto != "" && p.Proto != "tcp" && p.Proto != "udp") {
			return errors.New("porta publicada inválida: o endereço é 127.0.0.1 ou 0.0.0.0 e o protocolo tcp ou udp")
		}
		if _, err := validate.ParsePublish(validate.Published{HostIP: p.IP(), Host: p.Host, Container: p.Container, Proto: p.Protocol()}.String(), validate.PublishOptions{Public: true, Low: true}); err != nil {
			return err
		}
	}
	return validateAdoptSpecFields(spec)
}

var buildSecretRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,127}$`)

// maxSpecNumber bounds the plain counters of a DockerSpec (seconds, pids, releases kept).
const maxSpecNumber = 1 << 22

// validateAdoptSpecFields checks the rest of a DockerSpec: what the app form validates per source
// (build and compose fields) and what only a template sets (devices, /dev/shm, the certificate
// folder). An adopted app can later be moved to another server, and a release keeps a copy of the
// spec for rollbacks, so none of it is recorded unchecked.
func validateAdoptSpecFields(spec store.DockerSpec) error {
	for _, p := range [][2]string{{"Dockerfile", spec.Dockerfile}, {"Contexto do build", spec.Context}, {"Arquivo compose", spec.ComposeFile}} {
		if p[1] != "" {
			if err := validate.RelPath(p[0], p[1]); err != nil {
				return err
			}
		}
	}
	if _, err := validate.BuildArgs(spec.BuildArgs); err != nil {
		return err
	}
	if len(spec.BuildSecrets) > 64 {
		return errors.New("segredos de build demais")
	}
	for _, n := range spec.BuildSecrets {
		if !buildSecretRe.MatchString(n) {
			return errors.New("segredo de build inválido")
		}
	}
	if len(spec.ComposeInline) > maxComposeInline || strings.ContainsRune(spec.ComposeInline, 0) {
		return errors.New("arquivo compose inválido")
	}
	if spec.ComposeService != "" && !composeServiceRe.MatchString(spec.ComposeService) {
		return errors.New("nome de serviço inválido")
	}
	if h := spec.HealthHost; h != "" && net.ParseIP(h) == nil && validate.Domain(h) != nil {
		return errors.New("host do healthcheck inválido")
	}
	if _, err := validate.Devices(spec.Devices); err != nil {
		return err
	}
	if spec.TLSDir != "" {
		if spec.TLSDir != path.Clean(spec.TLSDir) || validate.ContainerMount(spec.TLSDir) != nil {
			return errors.New("pasta do certificado inválida")
		}
	}
	if spec.TLSReload != "" && spec.TLSReload != "hup" {
		return errors.New("aviso de certificado inválido")
	}
	for _, n := range []int{spec.HealthTimeout, spec.PidsLimit, spec.StopTimeout, spec.DrainSeconds, spec.Keep} {
		if n < 0 || n > maxSpecNumber {
			return errors.New("número fora da faixa na configuração Docker")
		}
	}
	return errors.Join(validate.BuildTarget(spec.Target), validate.BuildPlatform(spec.Platform), validate.InlineDockerfile(spec.DockerfileInline),
		validate.ContainerPort(spec.ComposePort), validate.ShmMB(spec.ShmMB))
}

// adoptEndpointHost refuses a backup destination that names this machine or a link-local address
// (cloud metadata at 169.254.169.254): the old server's "localhost" is not the main panel's, and
// the panel would send signed requests from its own network position. A name that resolves there
// is the S3 client's job to refuse when it connects.
func adoptEndpointHost(endpoint string) error {
	u, err := url.Parse(endpoint)
	if err != nil {
		return errors.New("endereço inválido")
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return errors.New("o endereço aponta para o próprio servidor (localhost), que no painel principal é outra máquina")
	}
	if ip := net.ParseIP(host); ip != nil && (ip.IsLoopback() || ip.IsUnspecified() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast()) {
		return errors.New("o endereço aponta para o próprio servidor ou para um endereço local do enlace")
	}
	return nil
}

// validateAdoptWeb checks the extra domains, the password users (bcrypt hashes) and the
// maintenance page of an app.
func validateAdoptWeb(w store.Web) error {
	if len(w.Domains) > 50 || len(w.Users) > 50 {
		return errors.New("domínios ou usuários demais")
	}
	for _, d := range w.Domains {
		if err := validate.Domain(d.Name); err != nil {
			return err
		}
		if d.To != "" {
			if err := validate.Domain(d.To); err != nil {
				return err
			}
		}
		if d.Port < 0 || d.Port > 65535 || len(d.Label) > 64 || strings.ContainsAny(d.Label, "\n\r\x00") {
			return errors.New("domínio extra inválido")
		}
	}
	for _, u := range w.Users {
		if err := validate.WebUser(u.Name); err != nil {
			return err
		}
		// Only a bcrypt hash can come: a hash is never a password, and it goes into the Nginx
		// password file, where any other text would be an injection.
		if !bcryptRe.MatchString(u.Hash) {
			return fmt.Errorf("usuário %q: a senha não é um hash válido", u.Name)
		}
	}
	return errors.Join(validate.UploadMB(w.MaxBodyMB), validate.ReadTimeout(w.ReadTimeout), validate.MaintenanceText(w.MaintTitle, w.MaintText))
}

// validateAdoptMount checks one storage entry. The files of a volume stay where they are (the
// old server makes the main panel's data path lead to them), a folder of the server keeps its
// absolute path, a text file is rewritten at the next deploy from the content kept here.
func validateAdoptMount(a store.App, m store.Mount, dataDir string) error {
	if a.IsDocker() {
		return validateDockerMountLexical(m, dataDir)
	}
	return validate.Mount(m.Kind, m.Name, m.Source, m.Target, m.Content, dataDir)
}

// validateDockerMountLexical is validateDockerMount without the bind-source resolution, which
// would look at the main panel's file system, not at the server that holds the folder.
func validateDockerMountLexical(m store.Mount, dataDir string) error {
	if err := errors.Join(validate.MountName(m.Name), validate.ContainerMount(m.Target)); err != nil {
		return err
	}
	switch m.Kind {
	case store.MountVolume:
		if m.Source != "" || m.Content != "" {
			return errors.New("um volume não tem origem nem conteúdo")
		}
	case store.MountBind:
		if m.Content != "" || !strings.HasPrefix(m.Source, "/") || strings.Contains(m.Source, "..") || strings.ContainsAny(m.Source, "\n\r\x00 '\"\\$`;|&<>") {
			return errors.New("origem inválida")
		}
		if validate.DeniedPath(m.Source, dataDir) {
			return errors.New("origem: esse diretório do servidor é protegido")
		}
	case store.MountFile:
		if m.Source != "" || len(m.Content) > validate.MaxFileBytes || strings.ContainsRune(m.Content, 0) {
			return errors.New("arquivo inválido")
		}
	default:
		return errors.New("tipo de armazenamento inválido")
	}
	return nil
}

// adoptRelease validates a release row of a docker app and decodes its snapshot.
func adoptRelease(app string, r cluster.AdoptRelease) (store.Release, error) {
	rel := store.Release{App: app, Seq: r.Seq, Reason: r.Reason, Commit: r.Commit, CommitMsg: r.CommitMsg, Image: r.Image, ImageID: r.ImageID,
		Status: r.Status, Owner: r.Owner, PortOff: r.PortOff, Stride: r.Stride, Instances: r.Instances}
	if r.Seq < 1 || (r.Status != store.ReleaseActive && r.Status != store.ReleaseRetired) {
		return rel, errors.New("só versões ativas ou antigas são adotadas")
	}
	if !imageTagRe.MatchString(r.Image) || !imageTagRe.MatchString(r.ImageID) || len(r.CommitMsg) > 2000 || len(r.Reason) > 200 || len(r.Commit) > 64 || len(r.Owner) > 64 {
		return rel, errors.New("campo inválido")
	}
	if r.PortOff < 0 || r.PortOff > 4096 || r.Stride < 0 || r.Stride > 64 || r.Instances < 0 || r.Instances > validate.MaxReplicas {
		return rel, errors.New("bloco de portas inválido")
	}
	rel.Created = time0(r.Created)
	if r.Finished > 0 {
		rel.Finished = time0(r.Finished)
	}
	if err := unmarshalOpt(r.Snapshot, &rel.Snapshot); err != nil {
		return rel, errors.New("fotografia ilegível")
	}
	if _, err := validate.ParseEnv(rel.Snapshot.Env); err != nil {
		return rel, err
	}
	// A rollback runs from this copy (deploy.appAt swaps the whole spec in: image, registry, ports,
	// published ports, limits): it gets the same checks as the app's own configuration. An empty
	// source is checked like the default one.
	snap := rel.Snapshot
	spec := snap.Spec
	if spec.Source == "" {
		spec.Source = "image"
	}
	if err := validateAdoptDocker(store.App{Name: app, Runtime: store.RuntimeDocker, Docker: spec}); err != nil {
		return rel, err
	}
	if err := errors.Join(validate.Command("Comando de início", snap.StartCmd, false), validate.ContainerPort(snap.ContainerPort),
		validate.Scale(1, snap.MemoryMB, snap.CPUPercent, 0)); err != nil {
		return rel, err
	}
	if snap.ComposeModel != "" {
		if err := validate.RelPath("Modelo compose", snap.ComposeModel); err != nil {
			return rel, err
		}
	}
	return rel, nil
}

// build validates the bundle against itself and against the panel and returns what to record.
// errs are the reasons it cannot be adopted, in Portuguese, one per problem.
func (c clusterReg) build(node string, b cluster.AdoptBundle) (out adoptBuild, errs []string) {
	dataDir := c.dataDir
	if c.unitDir != nil && b.UnitDir != "" && b.UnitDir != c.unitDir() {
		errs = append(errs, fmt.Sprintf("a pasta de serviços do systemd é outra (%s aqui, %s no painel principal); as units não são reescritas, então as duas precisam coincidir", b.UnitDir, c.unitDir()))
	}
	names, domains := map[string]bool{}, map[string]bool{}
	claim := func(n string) bool { // one name space for apps and databases
		if names[n] {
			errs = append(errs, n+": nome repetido no pedido")
			return false
		}
		names[n] = true
		if c.st.NameTaken(n) {
			errs = append(errs, n+": já existe uma aplicação ou banco com esse nome neste painel")
		}
		return true
	}
	claimDomain := func(app, d string) {
		if d == "" {
			return
		}
		switch owner, taken := c.st.DomainOwner(d); {
		case domains[d]:
			errs = append(errs, app+": domínio repetido no pedido: "+d)
		case taken:
			errs = append(errs, fmt.Sprintf("%s: o domínio %s já é da aplicação %s", app, d, owner))
		case c.panelDomain != nil && d == c.panelDomain():
			errs = append(errs, fmt.Sprintf("%s: o domínio %s é o do próprio painel", app, d))
		}
		domains[d] = true
	}

	regNames, tgtNames := map[string]bool{}, map[string]bool{}
	for _, g := range b.Registries {
		err := errors.Join(validate.RegistryName(g.Name), validate.RegistryHost(g.Server))
		if err == nil && (len(g.Username) > 256 || len(g.Password) > 4096 || strings.ContainsAny(g.Username, "\n\r\x00")) {
			err = errors.New("credencial inválida")
		}
		if err != nil || regNames[g.Name] {
			errs = append(errs, "registro "+g.Name+": "+firstErr(err, "repetido"))
			continue
		}
		regNames[g.Name] = true
		out.regs = append(out.regs, store.Registry{Name: g.Name, Server: g.Server, Username: g.Username, Password: g.Password})
	}
	for _, t := range b.Targets {
		err := validate.Name(t.Name)
		if err == nil {
			err = s3.Config{Endpoint: t.Endpoint, Region: t.Region, Bucket: t.Bucket, AccessKey: t.AccessKey, SecretKey: t.SecretKey, PathStyle: t.PathStyle}.Validate()
		}
		if err == nil {
			err = adoptEndpointHost(t.Endpoint)
		}
		if err == nil {
			t.Prefix, err = cleanPrefix(t.Prefix) // recorded normalized, as the form does
		}
		if err == nil && (t.Keep < 0 || t.Keep > 365) {
			err = errors.New("quantidade a manter inválida")
		}
		if err != nil || tgtNames[t.Name] {
			errs = append(errs, "destino de backup "+t.Name+": "+firstErr(err, "repetido"))
			continue
		}
		tgtNames[t.Name] = true
		out.targets = append(out.targets, store.BackupTarget{Name: t.Name, Endpoint: t.Endpoint, Region: t.Region, Bucket: t.Bucket, Prefix: t.Prefix,
			AccessKey: t.AccessKey, SecretKey: t.SecretKey, PathStyle: t.PathStyle, Keep: t.Keep})
	}
	haveReg := func(n string) bool { _, ok := c.st.GetRegistry(n); return ok || regNames[n] }
	haveTgt := func(n string) bool { _, ok := c.st.BackupTargetByName(n); return ok || tgtNames[n] }

	ports := map[int]string{}
	for _, d := range b.Databases {
		if !claim(d.Name) {
			continue
		}
		if err := validateAdoptDB(d); err != nil {
			errs = append(errs, d.Name+": "+err.Error())
			continue
		}
		if d.BackupTarget != "" && !haveTgt(d.BackupTarget) {
			errs = append(errs, d.Name+": o destino de backup "+d.BackupTarget+" não veio junto nem existe no painel principal")
		}
		if other, dup := ports[d.Port]; dup {
			errs = append(errs, fmt.Sprintf("%s: a porta %d também é de %s", d.Name, d.Port, other))
		}
		ports[d.Port] = d.Name
		out.dbs = append(out.dbs, store.AdoptedDatabase{Database: store.Database{Name: d.Name, Kind: d.Kind, Port: d.Port, Username: d.Username,
			Password: d.Password, DBName: d.DBName, Public: d.Public, BackupSchedule: d.BackupSchedule, Runtime: d.Runtime, Image: d.Image}, BackupTarget: d.BackupTarget})
	}
	for _, x := range b.Apps {
		if !claim(x.Name) {
			continue
		}
		ad, err := c.appOf(x, node, dataDir)
		if err != nil {
			errs = append(errs, x.Name+": "+err.Error())
			continue
		}
		claimDomain(x.Name, x.Domain)
		for _, d := range ad.App.Web.Domains {
			claimDomain(x.Name, d.Name)
		}
		if ad.App.Docker.Registry != "" && !haveReg(ad.App.Docker.Registry) {
			errs = append(errs, x.Name+": o registro Docker "+ad.App.Docker.Registry+" não veio junto nem existe no painel principal")
		}
		if ad.BackupTarget != "" && !haveTgt(ad.BackupTarget) {
			errs = append(errs, x.Name+": o destino de backup "+ad.BackupTarget+" não veio junto nem existe no painel principal")
		}
		out.apps = append(out.apps, ad)
	}
	return out, errs
}

func firstErr(err error, fallback string) string {
	if err != nil {
		return err.Error()
	}
	return fallback
}

func validateAdoptDB(d cluster.AdoptDatabase) error {
	// The name becomes a unit, a container, a folder under <data> and a metrics key, exactly like
	// an app's: "../x" or "a b" from the old server must never reach those.
	if err := validate.Name(d.Name); err != nil {
		return err
	}
	if !adoptDBKinds[d.Kind] {
		return errors.New("tipo de banco inválido")
	}
	if err := validate.Port(d.Port); err != nil {
		return err
	}
	if !dbIdentRe.MatchString(d.Username) || !dbIdentRe.MatchString(d.DBName) {
		return errors.New("usuário ou nome do banco inválido")
	}
	if len(d.Password) > 256 || strings.ContainsAny(d.Password, "\n\r\x00") {
		return errors.New("senha inválida")
	}
	if d.Runtime != "" && d.Runtime != store.RuntimeDocker {
		return errors.New("tipo de execução inválido")
	}
	if d.Runtime == store.RuntimeDocker {
		if err := validate.ImageRef(d.Image, ""); err != nil {
			return err
		}
	} else if d.Image != "" {
		return errors.New("só bancos Docker têm imagem")
	}
	if _, err := validate.BackupSchedule(orOffStr(d.BackupSchedule)); err != nil {
		return err
	}
	if d.BackupTarget != "" && validate.Name(d.BackupTarget) != nil {
		return errors.New("destino de backup inválido")
	}
	return nil
}

func orOffStr(s string) string {
	if s == "" {
		return "off"
	}
	return s
}

// AdoptConflicts implements cluster.Adopter.
func (c clusterReg) AdoptConflicts(b cluster.AdoptBundle) []string {
	if len(b.Apps)+len(b.Databases) == 0 {
		return nil
	}
	_, errs := c.build("x", b)
	return errs
}

// Adopt implements cluster.Adopter: everything is recorded as running on the new server, without
// touching it, in one transaction.
func (c clusterReg) Adopt(name string, b cluster.AdoptBundle) error {
	out, errs := c.build(name, b)
	if len(errs) > 0 {
		return errors.New(strings.Join(errs, "; "))
	}
	if err := c.st.AdoptAll(name, out.apps, out.dbs, out.regs, out.targets); err != nil {
		return err
	}
	for _, d := range out.dbs {
		c.st.AddEvent("database", d.Database.Name, "Banco adotado do servidor "+name)
	}
	for _, a := range out.apps {
		c.st.AddEvent("app", a.App.Name, "Aplicação adotada do servidor "+name)
	}
	return nil
}

func time0(sec int64) time.Time { return time.Unix(sec, 0) }
