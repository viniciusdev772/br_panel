package deploy

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// depStep is an install command that can be skipped when nothing it reads has changed: the manifest
// and the lockfile are byte for byte the ones of the last successful build, and the folder it
// fills (node_modules, vendor) is still there.
type depStep struct {
	cmd      string   // the exact command, as the detection writes it
	manifest string   // file with the dependency list
	locks    []string // at least one must exist: without a lockfile "unchanged" proves nothing
	dir      string   // what the command installs, relative to the project
}

var depSteps = []depStep{
	{"npm ci", "package.json", []string{"package-lock.json", "npm-shrinkwrap.json"}, "node_modules"},
	{"npm install", "package.json", []string{"package-lock.json", "npm-shrinkwrap.json"}, "node_modules"},
	{"pnpm install --frozen-lockfile", "package.json", []string{"pnpm-lock.yaml"}, "node_modules"},
	{"yarn install --frozen-lockfile", "package.json", []string{"yarn.lock"}, "node_modules"},
	{"yarn install --immutable", "package.json", []string{"yarn.lock"}, "node_modules"},
	{"bun install", "package.json", []string{"bun.lockb", "bun.lock"}, "node_modules"},
	{"composer install --no-dev --optimize-autoloader", "composer.json", []string{"composer.lock"}, "vendor"},
}

// depsPlan is what to do with the install step of a build command.
type depsPlan struct {
	step *depStep // nil: the build does not start with a known install command
	rest string   // the build command without the install step
	hash string   // fingerprint of this install ("" when it cannot be computed)
	skip bool     // the last successful build had the same fingerprint and the folder exists
}

// cdUpRe is the "cd ../.. && " a monorepo build starts with to reach the workspace root.
var cdUpRe = regexp.MustCompile(`^cd ((?:\.\./)*\.\.) && `)

// splitInstall finds the known install command at the start of a build command, optionally after
// the "cd ../.. &&" of a monorepo app. Only the literal command followed by "&&" (or alone)
// matches, so nothing the admin wrote is reinterpreted. up is the folder the install runs in,
// relative to the app ("" = the app's own folder), and rest keeps the "cd" so that what is left
// still runs from the workspace root.
func splitInstall(build string) (s *depStep, up, rest string) {
	build = strings.TrimSpace(build)
	prefix := ""
	if m := cdUpRe.FindStringSubmatch(build); m != nil {
		up, prefix = m[1], m[0]
		build = strings.TrimPrefix(build, prefix)
	}
	for i := range depSteps {
		st := &depSteps[i]
		switch {
		case build == st.cmd:
			return st, up, ""
		case strings.HasPrefix(build, st.cmd+" && "):
			return st, up, prefix + strings.TrimSpace(strings.TrimPrefix(build, st.cmd+" && "))
		}
	}
	return nil, "", prefix + build
}

// depsHash fingerprints an install: the command, the manifest, the lockfiles and extra (what else
// changes the result: the Node.js version and the variables the package managers read). It is
// empty when no lockfile exists.
func depsHash(src, app string, s *depStep, extra string) string {
	h := sha256.New()
	fmt.Fprintf(h, "v2\x00%s\x00%s\x00", s.cmd, extra)
	// The checkout is the repository's: a manifest or lockfile committed as a link to /dev/zero
	// would make the panel (root) read until it runs out of memory. Only regular files of a sane
	// size are read; anything else there means no fingerprint, so the install always runs.
	if app != src { // an app inside a workspace: its own dependency list counts too
		b, err := readRegularFile(filepath.Join(app, s.manifest), maxDepFileBytes)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return ""
		}
		fmt.Fprintf(h, "app:%s\x00%d\x00", s.manifest, len(b))
		h.Write(b)
	}
	locked := false
	for _, f := range append([]string{s.manifest}, s.locks...) {
		b, err := readRegularFile(filepath.Join(src, f), maxDepFileBytes)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return ""
		}
		if err != nil {
			fmt.Fprintf(h, "%s\x00absent\x00", f)
			continue
		}
		if f != s.manifest {
			locked = true
		}
		fmt.Fprintf(h, "%s\x00%d\x00", f, len(b))
		h.Write(b)
	}
	if !locked {
		return ""
	}
	return hex.EncodeToString(h.Sum(nil))
}

// planDeps decides whether the install step of build can be skipped. saved is the fingerprint
// stored by the last successful build ("" if none).
func planDeps(build, proj, repo, extra, saved string) depsPlan {
	return planDepsWith(localProbe, build, proj, repo, extra, saved)
}

// depsProbe is what planDeps needs to know about the folder the install runs in: the fingerprint
// of its manifest and lockfiles and whether the folder it fills exists. It is local files for an
// app of this server and a few commands on the server for an app on another one.
type depsProbe struct {
	hash  func(base, app string, s *depStep, extra string) string
	isDir func(path string) bool
}

// localProbe reads the files of this server.
var localProbe = depsProbe{
	hash: depsHash,
	isDir: func(p string) bool {
		fi, err := os.Stat(p)
		return err == nil && fi.IsDir()
	},
}

// planDepsWith is planDeps reading the project through probe.
func planDepsWith(probe depsProbe, build, proj, repo, extra, saved string) depsPlan {
	s, up, rest := splitInstall(build)
	p := depsPlan{step: s, rest: rest}
	if s == nil {
		return p
	}
	base := filepath.Join(proj, filepath.FromSlash(up)) // where the install runs (the workspace root)
	if rel, err := filepath.Rel(repo, base); err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		p.step = nil // a "cd" out of the checkout is not ours to fingerprint
		p.rest = build
		return p
	}
	p.hash = probe.hash(base, proj, s, extra)
	if p.hash != "" && p.hash == saved && probe.isDir(filepath.Join(base, s.dir)) {
		p.skip = true
	}
	return p
}

// depsExtra gathers what besides the files changes an install: the Node.js version and the
// variables that package managers read (NODE_ENV decides whether devDependencies are installed).
func depsExtra(nodeVersion string, env []string) string {
	var b strings.Builder
	b.WriteString("node=" + nodeVersion)
	for _, kv := range env {
		k, _, _ := strings.Cut(kv, "=")
		u := strings.ToUpper(k)
		if u == "NODE_ENV" || strings.HasPrefix(u, "NPM_CONFIG_") || strings.HasPrefix(u, "YARN_") ||
			strings.HasPrefix(u, "PNPM_") || strings.HasPrefix(u, "COMPOSER_") || strings.HasPrefix(u, "BUN_") {
			b.WriteString("\x00" + kv)
		}
	}
	return b.String()
}

func (d *Deployer) depsFile(app string) string {
	return filepath.Join(d.Paths.AppDir(app), "deps.sha256")
}

func (d *Deployer) savedDeps(app string) string {
	b, _ := readRegularFile(d.depsFile(app), maxStateBytes) // the folder is the apps' account's
	return strings.TrimSpace(string(b))
}
