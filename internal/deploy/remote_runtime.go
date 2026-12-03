package deploy

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/viniciusdev772/br_panel/internal/buildcache"
	"github.com/viniciusdev772/br_panel/internal/node"
	"github.com/viniciusdev772/br_panel/internal/store"
	"github.com/viniciusdev772/br_panel/internal/templates"
)

// What an app on another server needs besides its checkout (docs/adr/0010): the files of a
// template, the programs its build uses, and the build cache. All of it happens through the
// server's agent, as the apps' account, in the same folders as on the panel's own server.

// cacheEnv is the variables that point the build tools at the shared cache of the app's server:
// the same folder layout everywhere (<data>/cache), so only the server differs.
func (d *Deployer) cacheEnv(a store.App) []string {
	if a.Remote() || d.Cache == nil {
		return buildcache.New(d.Paths.Data).Env()
	}
	return d.Cache.Env()
}

// prepareRemoteCache creates the cache folders on the app's server, owned by the apps' account. A
// server whose agent cannot do it (an old one) simply builds without the shared cache.
func (d *Deployer) prepareRemoteCache(ctx context.Context, srv node.Node, user string, log io.Writer) bool {
	cm, ok := srv.(node.CacheManager)
	if !ok {
		fmt.Fprintf(log, "AVISO: o agente do servidor %s não guarda cache de build (atualize-o); as ferramentas usarão o cache do próprio app\n", srv.Name())
		return false
	}
	if _, err := cm.CacheOp(ctx, node.CacheReq{Op: node.CacheEnsure, DataDir: d.Paths.Data, Owner: user}); err != nil {
		fmt.Fprintf(log, "AVISO: não consegui preparar o cache de build do servidor %s (%v); as ferramentas usarão o cache do próprio app\n", srv.Name(), err)
		return false
	}
	return true
}

// checkTemplateVersion refuses a template version that could not have come from the install form:
// $TPL_VERSION ends up inside a shell command (the template's build line).
func checkTemplateVersion(env []string) error {
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, templates.VersionVar+"="); ok && !templates.ValidVersion(v) {
			return fmt.Errorf("versão do template inválida: %q (use letras, números, ponto, hífen e sublinhado)", v)
		}
	}
	return nil
}

// writeTemplateFilesOn is writeTemplateFiles on the app's server: the files go through the agent
// and the folders are handed to the apps' account, so the build can install next to them.
func (d *Deployer) writeTemplateFilesOn(srv node.Node, t templates.Template, src, user string, log io.Writer) error {
	fmt.Fprintf(log, "template %s: gravando %d arquivo(s) no servidor %s\n", t.Name, len(t.Files), srv.Name())
	if err := srv.MkdirAll(src, user); err != nil {
		return err
	}
	names := make([]string, 0, len(t.Files))
	for n := range t.Files {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, name := range names {
		if name == "" || path.IsAbs(name) || path.Clean(name) != name || name == ".." || strings.HasPrefix(name, "../") {
			return fmt.Errorf("arquivo de template inválido: %q", name)
		}
		dir := src
		for _, part := range strings.Split(path.Dir(name), "/") {
			if part == "." {
				continue
			}
			dir = filepath.Join(dir, part)
			if err := srv.MkdirAll(dir, user); err != nil {
				return err
			}
		}
		if err := srv.WriteFile(filepath.Join(src, filepath.FromSlash(name)), []byte(t.Files[name]), 0o644); err != nil {
			return err
		}
	}
	return nil
}

// runtimeOfProgram maps a missing program to the runtime that provides it ("" = nothing the panel
// installs by itself).
func runtimeOfProgram(prog string) string {
	switch prog {
	case "node", "npm", "npx", "pnpm", "yarn", "corepack":
		return node.RuntimeNode
	case "python3", "python", "pip", "pip3":
		return node.RuntimePython
	case "go":
		return node.RuntimeGo
	}
	return ""
}

// programOf is the program name at the start of a "name (hint)" entry of ProjectInfo.Missing.
func programOf(missing string) string {
	f, _, _ := strings.Cut(missing, " ")
	return f
}

// installRuntimes installs, on the app's server, the runtimes that provide the missing programs
// (from the closed list of node.RuntimeReq) and returns the programs it could not provide.
func (d *Deployer) installRuntimes(ctx context.Context, srv node.Node, progs []string, log io.Writer) (unresolved []string, err error) {
	var want []string
	for _, p := range progs {
		rt := runtimeOfProgram(p)
		if rt == "" {
			unresolved = append(unresolved, p)
			continue
		}
		if !slices.Contains(want, rt) {
			want = append(want, rt)
		}
	}
	if len(want) == 0 {
		return unresolved, nil
	}
	rtm, ok := srv.(node.Runtimer)
	if !ok {
		return progs, fmt.Errorf("o agente do servidor %s não instala runtimes: atualize-o ou instale os programas lá (%s)", srv.Name(), strings.Join(progs, ", "))
	}
	user, err := d.remoteUser()
	if err != nil {
		return progs, err
	}
	for _, rt := range want {
		q := node.RuntimeReq{Name: rt}
		if rt == node.RuntimeNode {
			q.Version, q.DataDir, q.User = d.Settings().NodeVersion, d.Paths.Data, user
			fmt.Fprintf(log, "Node.js ausente no servidor %s: instalando com o nvm (versão %s)…\n", srv.Name(), q.Version)
		} else {
			fmt.Fprintf(log, "%s ausente no servidor %s: instalando o pacote da distribuição…\n", rt, srv.Name())
		}
		if err := rtm.InstallRuntime(ctx, log, q); err != nil {
			return progs, fmt.Errorf("instalar %s no servidor %s: %w", rt, srv.Name(), err)
		}
	}
	return unresolved, nil
}

// hasProgram reports whether the apps' account finds prog on the PATH of the app's server.
func (d *Deployer) hasProgram(ctx context.Context, srv node.Node, dir, prog string) bool {
	_, err := d.captureOn(ctx, srv, dir, []string{"PATH=" + execPath()}, "/bin/sh", "-c", `command -v -- "$1" >/dev/null`, "sh", prog)
	return err == nil
}

// ensureRequiresOn is ensureRequires on the app's server: what is missing is installed from the
// closed list of runtimes, and the rest is reported.
func (d *Deployer) ensureRequiresOn(ctx context.Context, srv node.Node, a store.App, requires []string, log io.Writer) error {
	dir := d.Paths.AppDir(a.Name)
	missing := func() (m []string) {
		for _, r := range requires {
			if !d.hasProgram(ctx, srv, dir, r) {
				m = append(m, r)
			}
		}
		return m
	}
	m := missing()
	if len(m) == 0 {
		return nil
	}
	if _, err := d.installRuntimes(ctx, srv, m, log); err != nil {
		return err
	}
	if m = missing(); len(m) > 0 {
		return fmt.Errorf("faltam programas no servidor %s: %s. Instale-os lá", srv.Name(), strings.Join(m, ", "))
	}
	return nil
}

// remoteProbe reads the dependency files of a checkout on the app's server with a fixed
// shell loop (sha256sum of each file) and compares the folder it fills with Exists. Any failure
// reads as "unknown", which never skips an install.
func (d *Deployer) remoteProbe(ctx context.Context, srv node.Node) depsProbe {
	const script = `for f in "$@"; do if [ -f "$f" ]; then sha256sum -- "$f"; else echo "absent $f"; fi; done`
	env := []string{"PATH=" + execPath()}
	sums := func(dir string, files []string) (string, bool) {
		args := append([]string{"-c", script, "sh"}, files...)
		out, err := d.captureOn(ctx, srv, dir, env, "/bin/sh", args...)
		if err != nil {
			return "", false
		}
		return out, true
	}
	return depsProbe{
		hash: func(base, app string, s *depStep, extra string) string {
			h := sha256.New()
			fmt.Fprintf(h, "v2r\x00%s\x00%s\x00", s.cmd, extra)
			if app != base {
				out, ok := sums(app, []string{s.manifest})
				if !ok {
					return ""
				}
				fmt.Fprintf(h, "app:%s\x00", out)
			}
			out, ok := sums(base, append([]string{s.manifest}, s.locks...))
			if !ok {
				return ""
			}
			locked := false
			for _, l := range s.locks {
				if !strings.Contains(out, "absent "+l) {
					locked = true
				}
			}
			if !locked {
				return ""
			}
			fmt.Fprintf(h, "%s\x00", out)
			return hex.EncodeToString(h.Sum(nil))
		},
		isDir: srv.Exists,
	}
}

// savedDepsOn reads the fingerprint of the last good install, kept on the app's own server.
func (d *Deployer) savedDepsOn(ctx context.Context, srv node.Node, app string) string {
	out, err := d.captureOn(ctx, srv, d.Paths.AppDir(app), []string{"PATH=" + execPath()}, "cat", "--", d.depsFile(app))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

// buildRemote is the build step of a systemd app on another server: the same shortcut over the
// install step as on this server, with the fingerprint stored on that server.
func (b systemdBackend) buildRemote(ctx context.Context, rc *runCtx) error {
	d, a, log := b.d, rc.app, rc.log
	srv := d.serverFor(a)
	build := a.BuildCmd
	if build == "" {
		return nil
	}
	plan := planDepsWith(d.remoteProbe(ctx, srv), build, rc.proj, rc.src, depsExtra(d.Settings().NodeVersion, rc.env), d.savedDepsOn(ctx, srv, a.Name))
	switch {
	case plan.skip:
		fmt.Fprintf(log, "dependências iguais às do último deploy: pulando \"%s\"\n", plan.step.cmd)
		build = plan.rest
	case plan.step != nil:
		if err := srv.Remove(d.depsFile(a.Name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err // a stale fingerprint after a build that fails halfway must not survive
		}
	}
	if build != "" {
		if err := d.runOn(ctx, srv, log, rc.proj, rc.env, "/bin/sh", "-c", build); err != nil {
			return err
		}
	}
	if plan.step != nil && !plan.skip && plan.hash != "" {
		if err := srv.WriteFile(d.depsFile(a.Name), []byte(plan.hash+"\n"), 0o644); err != nil {
			fmt.Fprintf(log, "AVISO: não consegui guardar o fingerprint das dependências no servidor %s: %v\n", a.Node, err)
		}
	}
	return nil
}

// ServerCache is the build cache of one other server, as the cache screens show it.
type ServerCache struct {
	Node  string            `json:"node"`
	Dir   string            `json:"dir,omitempty"`
	Total int64             `json:"total"`
	Items []buildcache.Item `json:"items,omitempty"`
	Files int               `json:"files,omitempty"` // removed by a prune
	Freed int64             `json:"freed,omitempty"`
	Err   string            `json:"error,omitempty"` // why this server did not answer, in Portuguese
}

// RemoteCaches runs op (node.CacheInfo, CachePrune, CacheClear) on the build cache of every other
// server, one answer per server. A server that is down or has an old agent answers with Err; it
// never stops the others.
func (d *Deployer) RemoteCaches(ctx context.Context, op string, days int) []ServerCache {
	var out []ServerCache
	for _, n := range d.Store.ListNodes() {
		sc := ServerCache{Node: n.Name}
		var srv node.Node
		if d.Servers != nil {
			srv = d.Servers(n.Name)
		}
		cm, ok := srv.(node.CacheManager)
		switch {
		case srv == nil:
			sc.Err = "servidor sem contato"
		case !ok:
			sc.Err = "o agente deste servidor não guarda cache de build: atualize-o"
		default:
			rep, err := cm.CacheOp(ctx, node.CacheReq{Op: op, DataDir: d.Paths.Data, Days: days})
			sc.Dir, sc.Total, sc.Items, sc.Files, sc.Freed = rep.Dir, rep.Total, rep.Items, rep.Files, rep.Freed
			if err != nil {
				sc.Err = err.Error()
			}
		}
		out = append(out, sc)
	}
	return out
}
