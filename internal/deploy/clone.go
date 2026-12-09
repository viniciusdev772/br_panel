package deploy

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/viniciusdev772/br_panel/internal/docker"
	"github.com/viniciusdev772/br_panel/internal/node"
	"github.com/viniciusdev772/br_panel/internal/store"
	"github.com/viniciusdev772/br_panel/internal/validate"
)

// CloneSpec describes the target of Deployer.Clone: the new app name (empty picks "<src>-<to>")
// and the destination server ("" or node.LocalName = this panel server).
type CloneSpec struct {
	Name string
	Node string
}

// suggestCloneName builds a valid default app name for a clone of src on toNode.
func suggestCloneName(src, toNode string) string {
	suffix := toNode
	if suffix == "" {
		suffix = node.LocalName
	}
	name := src + "-" + suffix
	if len(name) > 32 {
		name = strings.TrimRight(name[:32], "-")
	}
	return name
}

// Clone creates a new Docker app on another server using the ready image of src's active release
// via ShipImage, without cloning the repository or rebuilding (docs/adr/0011). The clone starts
// without a domain and without Git auto-deploy so it can be tested privately (TestClone) and
// later promoted (PromoteClone) or discarded (Remove).
//
// Database references (${{banco.VAR}}) keep working on the destination server through the same
// remote exposure path (exposeRefs / remoteDBContext). Compose apps and apps with mounts
// (volumes, binds or mounted files) are refused with a clear reason.
func (d *Deployer) Clone(ctx context.Context, src string, dst CloneSpec) (store.App, error) {
	to := strings.TrimSpace(dst.Node)
	if to == node.LocalName {
		to = ""
	}
	orig, ok := d.Store.Get(src)
	if !ok {
		return store.App{}, errors.New("aplicação de origem não encontrada")
	}
	if !orig.IsDocker() {
		return store.App{}, errors.New("clonar com imagem pronta vale apenas para aplicações Docker")
	}
	if orig.Docker.Source == "compose" {
		return store.App{}, errors.New("aplicações Docker Compose não podem ser clonadas com imagem pronta; crie a aplicação de novo no servidor desejado")
	}
	if mounts := d.Store.ListMounts(orig.Name); len(mounts) > 0 {
		return store.App{}, errors.New("aplicações com pastas guardadas (volumes), binds ou arquivos montados não podem ser clonadas com imagem pronta (os dados locais não são duplicados); use Mover ou crie uma nova aplicação")
	}
	if to == orig.Node {
		return store.App{}, errors.New("o servidor de destino precisa ser diferente do servidor atual da aplicação")
	}
	if to != "" {
		if validate.Name(to) != nil {
			return store.App{}, errors.New("servidor de destino inválido")
		}
		if _, ok := d.Store.GetNode(to); !ok {
			return store.App{}, fmt.Errorf("o servidor %q não existe; veja a lista em Servidores", to)
		}
	}

	name := strings.TrimSpace(dst.Name)
	if name == "" {
		name = suggestCloneName(orig.Name, to)
	}
	if err := validate.Name(name); err != nil {
		return store.App{}, err
	}
	if _, exists := d.Store.Get(name); exists {
		return store.App{}, fmt.Errorf("já existe uma aplicação chamada %q", name)
	}
	if _, exists := d.Store.GetDatabase(name); exists {
		return store.App{}, fmt.Errorf("já existe um banco chamado %q", name)
	}

	oldRel, ok := d.Store.ActiveRelease(orig.Name)
	if !ok || oldRel.Image == "" || !strings.HasPrefix(oldRel.Image, docker.ReservedRepo) {
		return store.App{}, errors.New("a aplicação de origem não tem uma versão Docker ativa com imagem pronta; faça um deploy dela primeiro")
	}

	clone := store.App{
		Name:       name,
		Repo:       orig.Repo,
		Branch:     orig.Branch,
		BuildCmd:   orig.BuildCmd,
		StartCmd:   orig.StartCmd,
		Domain:     "", // tested privately first; PromoteClone transfers the domain later
		AutoDeploy: false,
		Env:        orig.Env,
		Replicas:   max(orig.Replicas, 1),
		MemoryMB:   orig.MemoryMB,
		CPUPercent: orig.CPUPercent,
		RateLimit:  orig.RateLimit,
		RootDir:    orig.RootDir,
		WatchPaths: orig.WatchPaths,
		AutoScale:  orig.AutoScale,
		Kind:       orig.Kind,
		Runtime:    store.RuntimeDocker,
		Docker:     orig.Docker,
		Node:       to,
		Edge:       orig.Edge,
		ClonedFrom: orig.Name,
		Project:    orig.Project,
	}
	if to == "" {
		clone.Edge = "" // local panel server cannot use EdgeNode
	}

	// Verify destination agent/Docker reachability and remote DB/WireGuard requirements before shipping.
	if err := d.remoteDockerOK(clone); err != nil {
		return store.App{}, err
	}
	if clone.Remote() && !clone.EdgeOnNode() {
		if _, err := d.wgIP(clone); err != nil {
			return store.App{}, err
		}
	}
	dstDK, err := d.clientAt(ctx, to)
	if err != nil {
		return store.App{}, fmt.Errorf("servidor de destino (%s) indisponível: %w", serverLabel(to), err)
	}

	if orig.Port > 0 || orig.Docker.ContainerPort > 0 {
		clone.Port = d.PickPortRangeOn(to, "", clone.Slots())
		if clone.Port == 0 {
			return store.App{}, fmt.Errorf("não há portas livres suficientes em %s", serverLabel(to))
		}
	}

	var shipLog bytes.Buffer
	fmt.Fprintf(&shipLog, "== clone de %s (%s) em %s (%s) iniciado em %s ==\n",
		orig.Name, serverLabel(orig.Node), clone.Name, serverLabel(to), time.Now().Format(time.RFC3339))

	// Never silently rebuild on failure: the whole point of Clone is shipping the ready image.
	if err := d.ShipImage(ctx, &shipLog, orig.Node, to, oldRel.Image); err != nil {
		return store.App{}, fmt.Errorf("não foi possível enviar a imagem pronta %s de %s para %s (%w); para publicar construindo do zero no destino, crie uma app lá e rode brpanel apps deploy",
			oldRel.Image, serverLabel(orig.Node), serverLabel(to), err)
	}

	if err := d.Store.Create(clone); err != nil {
		// Clean up the shipped tag on destination if creating the row failed.
		_, _ = dstDK.RemoveImage(ctx, oldRel.Image, false)
		return store.App{}, fmt.Errorf("salvar clone no banco: %w", err)
	}

	cleanupFailedClone := func() {
		cctx, cancel := detached(time.Minute)
		defer cancel()
		_ = dockerBackend{d}.remove(cctx, clone, io.Discard)
		_, _ = dstDK.RemoveImage(cctx, oldRel.Image, false)
		_ = d.Store.Delete(clone.Name)
	}

	if _, ok := d.Store.BeginDeploy(clone.Name); !ok {
		cleanupFailedClone()
		return store.App{}, errors.New("não foi possível iniciar o deploy do clone")
	}

	var logWriter io.Writer = &shipLog
	if lf, err := os.OpenFile(d.Paths.LogFile(clone.Name), os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o640); err == nil {
		_, _ = lf.Write(shipLog.Bytes())
		defer lf.Close()
		logWriter = lf
	}

	env, err := d.buildEnv(clone, false)
	if err != nil {
		d.Store.FinishDeploy(clone.Name, false)
		cleanupFailedClone()
		return store.App{}, err
	}
	if clone.Remote() {
		d.ensureRemoteGuard(ctx, clone, logWriter)
	}

	rel, err := d.Store.BeginRelease(clone.Name, "clone de "+orig.Name, oldRel.Commit, oldRel.CommitMsg, snapshotOf(clone))
	if err != nil {
		d.Store.FinishDeploy(clone.Name, false)
		cleanupFailedClone()
		return store.App{}, fmt.Errorf("registrar versão do clone: %w", err)
	}

	repo, tag := releaseImage(clone.Name, rel.Seq)
	if err := dstDK.TagImage(ctx, oldRel.Image, repo, tag); err != nil {
		_ = d.Store.FinishRelease(rel.ID, store.ReleaseFailed, "", "", err.Error())
		d.Store.FinishDeploy(clone.Name, false)
		cleanupFailedClone()
		return store.App{}, fmt.Errorf("etiquetar imagem no destino: %w", err)
	}
	// Drop the temporary brpanel/<src>:rN tag on the destination so deleting the clone removes
	// the shipped image cleanly with its own brpanel/<clone>:* tags.
	_, _ = dstDK.RemoveImage(ctx, oldRel.Image, false)

	rc := &runCtx{
		app:          clone,
		env:          env,
		log:          logWriter,
		release:      rel,
		shippedImage: repo + ":" + tag,
		publish:      func(context.Context) error { return nil }, // clone stays off the internet until promoted
	}

	be := dockerBackend{d}
	art, err := be.artifactOf(ctx, dstDK, clone, repo+":"+tag, logWriter)
	if err != nil {
		_ = d.failRelease(rc, art, err)
		d.Store.FinishDeploy(clone.Name, false)
		cleanupFailedClone()
		return store.App{}, err
	}
	if clone.Docker.ContainerPort == 0 && art.ExposedPort > 0 {
		clone.Docker.ContainerPort = art.ExposedPort
		rc.app = clone
		_ = d.Store.UpdateConfig(clone)
	}

	unlock, err := d.lockApp(ctx, clone.Name)
	if err != nil {
		_ = d.failRelease(rc, art, err)
		d.Store.FinishDeploy(clone.Name, false)
		cleanupFailedClone()
		return store.App{}, err
	}
	actErr := be.activate(ctx, rc, art)
	unlock()
	if actErr != nil {
		_ = d.failRelease(rc, art, actErr)
		d.Store.FinishDeploy(clone.Name, false)
		cleanupFailedClone()
		return store.App{}, fmt.Errorf("ativar clone em %s: %w", serverLabel(to), actErr)
	}

	fmt.Fprintln(logWriter, "== clone pronto para teste (sem domínio público) ==")
	d.Store.FinishDeploy(clone.Name, true)
	d.Store.AddEvent("app", clone.Name, fmt.Sprintf("Clone criado a partir de %s em %s (imagem pronta)", orig.Name, serverLabel(to)))
	if saved, ok := d.Store.Get(clone.Name); ok {
		return saved, nil
	}
	return clone, nil
}

// CloneTestResult is the private HTTP probe answer of Deployer.TestClone: status code, latency
// and at most node.MaxProbeSnippet (4 KiB) bytes of the body, without response headers.
type CloneTestResult struct {
	OK         bool   `json:"ok"`
	Status     int    `json:"status"`
	DurationMS int64  `json:"duration_ms"`
	Path       string `json:"path"`
	Snippet    string `json:"snippet,omitempty"`
	Error      string `json:"error,omitempty"`
}

// TestClone probes a clone privately on its own server using node.Prober (/v1/docker/probe for
// remote servers, ProbeDetail locally) at the app's health path or "/". Nothing is exposed to
// the internet and response headers are never returned.
func (d *Deployer) TestClone(ctx context.Context, cloneName string) (CloneTestResult, error) {
	a, ok := d.Store.Get(cloneName)
	if !ok {
		return CloneTestResult{}, errors.New("aplicação não encontrada")
	}
	if a.Port == 0 {
		return CloneTestResult{}, errors.New("a aplicação não publica porta HTTP para testar")
	}
	path := a.Docker.HealthPath
	if path == "" {
		path = "/"
	}
	host := a.Docker.HealthHost
	if host == "" && a.Domain != "" {
		host = a.Domain
	}
	if host == "" && a.ClonedFrom != "" {
		if orig, ok := d.Store.Get(a.ClonedFrom); ok && orig.Domain != "" {
			host = orig.Domain
		}
	}
	if host == "" {
		host = "127.0.0.1"
	}
	addr := net.JoinHostPort(cmp.Or(d.instanceHost(a), "127.0.0.1"), strconv.Itoa(a.InstancePort(0)))
	req := node.ProbeReq{Addr: addr, Path: path, Host: host, Any: a.Docker.HealthAny}
	if err := req.Validate(); err != nil {
		return CloneTestResult{}, err
	}
	pctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	var rep node.ProbeReply
	if a.Remote() {
		if dp, ok := d.serverFor(a).(node.DetailProber); ok {
			rep = dp.ProbeHTTPDetail(pctx, req)
		} else {
			ok, why := d.prober(a).ProbeHTTP(pctx, req)
			rep = node.ProbeReply{OK: ok, Why: why}
		}
	} else {
		rep = node.ProbeDetail(pctx, d.dialer(), req)
	}
	return CloneTestResult{
		OK:         rep.OK,
		Status:     rep.Status,
		DurationMS: rep.DurationMS,
		Path:       path,
		Snippet:    rep.Snippet,
		Error:      rep.Why,
	}, nil
}

// PromoteClone safely transfers the main domain and extra domains from the origin app to a
// healthy clone (docs/adr/0011). It probes the clone first, publishes the clone's Nginx vhost
// (and updates DNS when Edge == "node" or Cloudflare is configured), atomically transfers the
// domain in SQLite, and only then removes the origin's vhost. A failure before the switch leaves
// the origin untouched; the origin app keeps running without a domain and is never deleted.
func (d *Deployer) PromoteClone(ctx context.Context, cloneName string) error {
	clone, ok := d.Store.Get(cloneName)
	if !ok {
		return errors.New("aplicação não encontrada")
	}
	if clone.ClonedFrom == "" {
		return errors.New("esta aplicação não é um clone; só clones podem ser promovidos")
	}
	orig, ok := d.Store.Get(clone.ClonedFrom)
	if !ok {
		return fmt.Errorf("a aplicação de origem %q não existe mais", clone.ClonedFrom)
	}
	if orig.Domain == "" {
		return fmt.Errorf("a aplicação de origem %q não tem domínio para transferir", orig.Name)
	}

	if st := d.State(clone); st != "active" {
		return fmt.Errorf("o clone %s não está rodando (estado: %s); verifique os logs antes de promover", clone.Name, cmp.Or(st, "desconhecido"))
	}
	if clone.Port > 0 {
		res, err := d.TestClone(ctx, clone.Name)
		if err != nil {
			return fmt.Errorf("não foi possível testar o clone antes de promover: %w", err)
		}
		if !res.OK {
			why := cmp.Or(res.Error, fmt.Sprintf("HTTP %d", res.Status))
			return fmt.Errorf("o clone %s não está saudável (%s); corrija antes de promover", clone.Name, why)
		}
	}

	// Lock both apps in deterministic order to avoid deadlock.
	first, second := orig.Name, clone.Name
	if first > second {
		first, second = second, first
	}
	u1, err := d.lockApp(ctx, first)
	if err != nil {
		return err
	}
	defer u1()
	u2, err := d.lockApp(ctx, second)
	if err != nil {
		return err
	}
	defer u2()

	// Re-read after locking in case another action changed either app.
	clone, ok = d.Store.Get(cloneName)
	if !ok {
		return errors.New("aplicação não encontrada")
	}
	orig, ok = d.Store.Get(clone.ClonedFrom)
	if !ok || orig.Domain == "" {
		return errors.New("a aplicação de origem não tem mais domínio para transferir")
	}

	log := io.Writer(io.Discard)
	if lf, err := os.OpenFile(d.Paths.LogFile(clone.Name), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o640); err == nil {
		defer lf.Close()
		log = lf
	}
	fmt.Fprintf(log, "\n== promovendo clone %s (recebendo %s de %s) em %s ==\n",
		clone.Name, orig.Domain, orig.Name, time.Now().Format(time.RFC3339))

	promoted := clone
	promoted.Domain = orig.Domain
	promoted.Web.Domains = append([]store.WebDomain(nil), orig.Web.Domains...)

	if err := d.publishSite(ctx, log, promoted); err != nil {
		// Roll back any partial vhost created for the clone; origin stays untouched.
		cctx, cancel := detached(time.Minute)
		defer cancel()
		if promoted.EdgeOnNode() {
			d.removeRemoteEdge(cctx, log, promoted)
		} else {
			_ = d.nginx().Remove(cctx, log, promoted.Name)
		}
		fmt.Fprintf(log, "FALHOU ao publicar o clone: %v (a origem %s continua no ar sem alterações)\n", err, orig.Name)
		return fmt.Errorf("publicar o clone antes de trocar o domínio: %w", err)
	}

	if err := d.Store.TransferDomain(orig.Name, clone.Name); err != nil {
		cctx, cancel := detached(time.Minute)
		defer cancel()
		if promoted.EdgeOnNode() {
			d.removeRemoteEdge(cctx, log, promoted)
		} else {
			_ = d.nginx().Remove(cctx, log, promoted.Name)
		}
		_ = d.publishSite(cctx, log, orig)
		return fmt.Errorf("transferir o domínio no banco: %w", err)
	}

	// Only after the clone is serving and owns the domain in SQLite, drop the origin's vhost.
	// The origin's containers stay running without a domain and are never deleted.
	if orig.EdgeOnNode() {
		d.removeRemoteEdge(ctx, log, orig)
	} else if err := d.nginx().Remove(ctx, log, orig.Name); err != nil {
		fmt.Fprintf(log, "AVISO: domínio promovido, mas não consegui remover o vhost antigo de %s: %v\n", orig.Name, err)
	}

	fmt.Fprintf(log, "== promoção concluída: %s agora atende %s (origem %s segue rodando sem domínio) ==\n",
		clone.Name, orig.Domain, orig.Name)
	d.Store.AddEvent("app", clone.Name, fmt.Sprintf("Clone promovido: passou a atender %s (vindo de %s)", orig.Domain, orig.Name))
	d.Store.AddEvent("app", orig.Name, fmt.Sprintf("Domínio %s transferido para o clone %s (esta aplicação segue rodando sem domínio)", orig.Domain, clone.Name))
	return nil
}
