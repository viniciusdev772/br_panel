package deploy

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/viniciusdev772/br_panel/internal/detect"
	"github.com/viniciusdev772/br_panel/internal/githubapp"
	"github.com/viniciusdev772/br_panel/internal/store"
	"github.com/viniciusdev772/br_panel/internal/validate"
)

// ListenHost is where the app should bind: loopback behind Nginx, all interfaces otherwise.
func ListenHost(a store.App) string {
	if a.Domain != "" {
		return "127.0.0.1"
	}
	return "0.0.0.0"
}

const (
	firstAutoPort = 3001
	lastAutoPort  = 3999
)

// portBusy reports whether something on this host already listens on a port. It is a variable so
// tests do not depend on what the machine they run on happens to be serving.
var portBusy = listenBusy

// listenBusy tries to listen on the port: if that fails, someone else has it.
func listenBusy(port int) bool {
	l, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return true
	}
	l.Close()
	return false
}

// PickPort returns a free port not used by another app and not currently listening.
func (d *Deployer) PickPort(except string) int { return d.PickPortRange(except, 1) }

// PickPortRange returns the first port of n consecutive free ports (instance k of an app listens
// on first+k), or 0 when there is no such range. Ports of the other apps' instances and of
// databases count as taken, and so does anything already listening. The server is the one of the
// app called except, this one for a new app (PickPortRangeOn names it).
func (d *Deployer) PickPortRange(except string, n int) int {
	srv := ""
	if self, ok := d.Store.Get(except); ok {
		srv = self.Node
	}
	return d.PickPortRangeOn(srv, except, n)
}

// PickPortRangeOn is PickPortRange on the server called srv ("" = this one). Only apps and
// databases of that server count; what listens is only checked here (another server answers
// through its agent, too slow for a loop over a thousand ports).
func (d *Deployer) PickPortRangeOn(srv, except string, n int) int {
	used := d.Store.UsedPortsOn(srv)
	if self, ok := d.Store.Get(except); ok && self.Node == srv { // its own ports are free to reuse
		for _, r := range self.ReservedRanges() {
			for p := r[0]; p <= r[1]; p++ {
				delete(used, p)
			}
		}
	}
	n = max(n, 1)
	listening := d.remoteListening(srv) // one question to the other server, not one per port
	for p := firstAutoPort; p+n-1 <= lastAutoPort; p++ {
		ok := true
		for k := 0; k < n && ok; k++ {
			if used[p+k] || listening[p+k] {
				ok = false
				continue
			}
			if srv == "" && portBusy(p+k) {
				ok = false
			}
		}
		if ok {
			return p
		}
	}
	return 0
}

// PortConflict explains why the ports an app reserves (Port .. Port+Slots-1, and its live block
// when that lies outside) cannot be used, or returns "" when they are free of other apps and
// databases. Ports already listening are not checked: they may be this app's own running
// instances.
func (d *Deployer) PortConflict(a store.App) string {
	if a.Port == 0 {
		return ""
	}
	last := a.Port + a.Slots() - 1
	if last > 65535 {
		return fmt.Sprintf("as %d instâncias não cabem a partir da porta %d (o limite é 65535)", a.Slots(), a.Port)
	}
	for _, o := range d.Store.List() {
		if o.Name == a.Name || o.Node != a.Node { // ports are per server
			continue
		}
		for _, r := range o.ReservedRanges() {
			if a.Overlaps(r[0], r[1]) {
				return fmt.Sprintf("as portas %d a %d colidem com as da aplicação %q (%d a %d)", a.Port, last, o.Name, r[0], r[1])
			}
		}
	}
	for _, db := range d.Store.ListDatabases() {
		if db.Node == a.Node && a.CoversPort(db.Port) {
			return fmt.Sprintf("a porta %d é do banco %q e cai entre as portas das instâncias (%d a %d)", db.Port, db.Name, a.Port, last)
		}
	}
	return d.publishConflict(a)
}

// autoConfigure fills in missing commands by inspecting the checkout. An empty start
// command means "detect"; the result is saved so it shows up (and can be edited) in the UI.
func (d *Deployer) autoConfigure(ctx context.Context, a store.App, src string, log io.Writer) (store.App, error) {
	if a.IsDocker() {
		// A container carries its own tools and command: only the auto source detects anything,
		// and it needs no program of this server (the image brings them).
		if a.Docker.Source == "auto" {
			return d.autoConfigureDocker(a, src, log)
		}
		return a, nil
	}
	if a.StartCmd != "" {
		return a, nil
	}
	det := detect.DetectApp(src, a.RootDir)
	if det == nil {
		return a, fmt.Errorf("não consegui detectar o tipo do projeto (procurei package.json, go.mod, requirements.txt, Cargo.toml, Gemfile, composer.json, index.html…). Informe o comando de início ou adicione um Procfile")
	}
	fmt.Fprintf(log, "detectado: %s\n", det.Kind)
	for _, n := range det.Notes {
		fmt.Fprintf(log, "  nota: %s\n", n)
	}
	if det.Start == "" {
		return a, fmt.Errorf("projeto %s detectado, mas sem comando de início conhecido; informe-o ou adicione um Procfile", det.Kind)
	}
	missing := detect.MissingRequirements(det, exec.LookPath)
	if len(missing) > 0 && d.Node != nil && needsNode(det.Requires) {
		fmt.Fprintln(log, "Node.js ausente no servidor: instalando com o nvm…")
		if err := d.Node.Ensure(ctx, log); err != nil {
			fmt.Fprintf(log, "AVISO: %v\n", err)
		}
		missing = detect.MissingRequirements(det, exec.LookPath)
	}
	if len(missing) > 0 {
		return a, fmt.Errorf("faltam programas no servidor: %s", strings.Join(missing, ", "))
	}
	return d.applyDetection(a, det, log)
}

// applyDetection fills the app's empty commands and port from det and saves them.
func (d *Deployer) applyDetection(a store.App, det *detect.Detection, log io.Writer) (store.App, error) {
	a.StartCmd = det.Start
	a.Kind = det.Kind
	if a.BuildCmd == "" {
		a.BuildCmd = det.Build
	}
	if a.Port == 0 {
		a.Port = d.PickPortRange(a.Name, a.Slots())
	}
	fmt.Fprintf(log, "  build:  %s\n  início: %s\n  porta:  %d\n", orDash(a.BuildCmd), a.StartCmd, a.Port)
	if err := d.Store.UpdateConfig(a); err != nil {
		return a, err
	}
	d.Store.SetKind(a.Name, a.Kind)
	return a, nil
}

func orDash(s string) string {
	if s == "" {
		return "—"
	}
	return s
}

var nameSlugRe = regexp.MustCompile(`[^a-z0-9]+`)

// needsNode reports whether any required program comes with Node.js (nvm).
func needsNode(requires []string) bool {
	for _, r := range requires {
		switch r {
		case "node", "npm", "npx", "pnpm", "yarn":
			return true
		}
	}
	return false
}

// SuggestNameIn names an app of a monorepo after the repository and its folder (mono + apps/web
// = "mono-web"); without a folder it is SuggestName.
func SuggestNameIn(repo, root string) string {
	base := SuggestName(repo)
	if root == "" {
		return base
	}
	last := root[strings.LastIndex(root, "/")+1:]
	n := strings.Trim(nameSlugRe.ReplaceAllString(strings.ToLower(base+"-"+last), "-"), "-")
	if len(n) > 32 {
		n = strings.Trim(n[:32], "-")
	}
	if validate.Name(n) != nil {
		return base
	}
	return n
}

// SuggestName derives an app name from the repository URL.
func SuggestName(repo string) string {
	base := repo[strings.LastIndexAny(repo, "/:")+1:]
	base = strings.TrimSuffix(base, ".git")
	n := strings.Trim(nameSlugRe.ReplaceAllString(strings.ToLower(base), "-"), "-")
	if len(n) > 32 {
		n = strings.Trim(n[:32], "-")
	}
	if validate.Name(n) != nil {
		return ""
	}
	return n
}

// ErrCloneFailed is returned by DetectRepo when the repository could not be cloned.
type ErrCloneFailed struct{ Detail string }

func (e ErrCloneFailed) Error() string {
	return "não consegui clonar (confira a URL, a branch e o acesso): " + e.Detail
}

var detectMu sync.Mutex // one throw-away clone at a time

// RepoDetection is what DetectRepo finds in a repository.
type RepoDetection struct {
	Det     *detect.Detection  // nil for projects it does not recognise
	Missing []string           // programs the suggested commands need that this server lacks
	Apps    []detect.Candidate // the apps of a monorepo (empty for a single project)
	// Monorepo is true when the repository holds more than one project, even if the root is one too.
	Monorepo bool
	Env      []detect.EnvVar // variables the project reads, to be set once the app exists
	// Snapshot is a text picture of the project folder (file tree and key files) for the AI assisted
	// detection; empty unless DetectRepoSnapshot asked for it.
	Snapshot string
	// Dockerfile and Compose are the files of the project folder that make Docker the natural
	// runtime ("" when absent): the form suggests runtime=docker with source dockerfile or compose.
	// They are relative to the repository ("apps/api/Dockerfile" for a monorepo app), because a
	// Docker app has no project folder of its own: its paths start at the repository root.
	Dockerfile, Compose string
	// DockerContext is the build context the Dockerfile was written for, relative to the
	// repository: "." or the Dockerfile's folder (see detect.DockerContext).
	DockerContext string
}

// DetectRepo makes a shallow, temporary clone of repo@branch and reports what detect finds in
// its folder root ("" = the whole repository; an app of a monorepo otherwise), the programs the
// suggested commands need that are missing on this server, and the apps a monorepo holds.
func (d *Deployer) DetectRepo(ctx context.Context, repo, branch, root string) (RepoDetection, error) {
	return d.detectRepo(ctx, repo, branch, root, false)
}

// DetectRepoSnapshot is DetectRepo plus a Snapshot of the project folder, taken while the temporary
// clone still exists, for the AI assisted detection.
func (d *Deployer) DetectRepoSnapshot(ctx context.Context, repo, branch, root string) (RepoDetection, error) {
	return d.detectRepo(ctx, repo, branch, root, true)
}

func (d *Deployer) detectRepo(ctx context.Context, repo, branch, root string, snapshot bool) (RepoDetection, error) {
	var res RepoDetection
	detectMu.Lock()
	defer detectMu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()

	tmp, err := os.MkdirTemp(filepath.Join(d.DataDir, "tmp"), "detect-")
	if err != nil {
		return res, err
	}
	defer os.RemoveAll(tmp)
	env := []string{"PATH=" + execPath(), "HOME=" + tmp, "GIT_TERMINAL_PROMPT=0", "GIT_ALLOW_PROTOCOL=" + cmp.Or(d.gitProtocols, "https:ssh"),
		"GIT_SSH_COMMAND=ssh -o BatchMode=yes -o StrictHostKeyChecking=accept-new"}
	if u := d.Settings().AppUser; u != "" {
		if err := chownTo(ctx, u, tmp); err != nil {
			return res, err
		}
	}
	gitEnv := githubapp.AuthEnv(ctx, d.GitHub(), repo, env, io.Discard)
	var out strings.Builder
	src := filepath.Join(tmp, "src")
	if err := d.run(ctx, &out, tmp, gitEnv, "git", "clone", "--depth", "1", "--branch", branch, "--", repo, src); err != nil {
		return res, ErrCloneFailed{Detail: lastLine(out.String())}
	}
	// The clone is not trusted and the panel reads it as root: the folder must be a real one.
	if root != "" {
		if err := noSymlinks(src, filepath.Join(src, filepath.FromSlash(root))); err != nil {
			return res, fmt.Errorf("diretório raiz %q: %w", root, err)
		}
		if fi, err := os.Stat(filepath.Join(src, filepath.FromSlash(root))); err != nil || !fi.IsDir() {
			return res, fmt.Errorf("o diretório raiz %q não existe neste repositório (branch %s)", root, branch)
		}
	}
	l := detect.Classify(src)
	res.Apps, res.Monorepo = l.Apps, l.Monorepo
	res.Env = detect.Undefined(detect.EnvVars(filepath.Join(src, filepath.FromSlash(root)), src), nil)
	if res.Det = detect.DetectApp(src, root); res.Det != nil {
		res.Missing = detect.MissingRequirements(res.Det, exec.LookPath)
	}
	df, cf := dockerFiles(filepath.Join(src, filepath.FromSlash(root)))
	if df != "" {
		res.Dockerfile = path.Join(root, df)
		res.DockerContext = detect.DockerContext(src, res.Dockerfile)
	}
	if cf != "" {
		res.Compose = path.Join(root, cf)
	}
	if snapshot {
		res.Snapshot = detect.Snapshot(filepath.Join(src, filepath.FromSlash(root)))
	}
	return res, nil
}
func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return lines[len(lines)-1]
}

// dockerFiles reports the Dockerfile and the Compose file at the top of dir. Symbolic links do not
// count: the checkout is not trusted.
func dockerFiles(dir string) (dockerfile, compose string) {
	regular := func(name string) bool {
		fi, err := os.Lstat(filepath.Join(dir, name))
		return err == nil && fi.Mode().IsRegular()
	}
	if regular("Dockerfile") {
		dockerfile = "Dockerfile"
	}
	for _, n := range []string{"compose.yaml", "compose.yml", "docker-compose.yaml", "docker-compose.yml"} {
		if regular(n) {
			return dockerfile, n
		}
	}
	return dockerfile, ""
}
