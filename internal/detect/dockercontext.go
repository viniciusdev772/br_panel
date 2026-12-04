package detect

import (
	"encoding/json"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// DockerContext guesses the build context of the Dockerfile at dockerfile (slash separated,
// relative to repo, the checkout root): "." for the repository root, or the Dockerfile's own
// folder. A Dockerfile in a sub-folder is written either for that folder (COPY package.json ./)
// or for the whole repository, as monorepos do when the build needs the root lockfile
// (COPY package-lock.json apps/api/package.json ./). The sources of its COPY and ADD lines
// decide: the place where all of them exist wins, the Dockerfile's folder when both or neither
// hold them all (fewer misses first). Nothing is executed and no link is followed out of repo.
func DockerContext(repo, dockerfile string) string {
	dockerfile = path.Clean(dockerfile)
	folder := path.Dir(dockerfile)
	if folder == "." || !safeRel(dockerfile) || strings.HasPrefix(dockerfile, "../") {
		return "."
	}
	if !plainDir(repo, folder) {
		return folder
	}
	var inFolder, inRoot int // sources missing from each candidate
	for _, s := range copySources(readSmall(repo, filepath.FromSlash(dockerfile))) {
		if !sourceIn(repo, folder, s) {
			inFolder++
		}
		if !sourceIn(repo, ".", s) {
			inRoot++
		}
	}
	if inRoot < inFolder {
		return "."
	}
	return folder
}

// copySources lists the local sources of the COPY and ADD lines of a Dockerfile: no stage
// (--from), URL, Git address, variable or heredoc, and only the part before the first wildcard.
func copySources(df string) []string {
	var out []string
	for _, line := range dockerLines(df) {
		word, rest, _ := strings.Cut(line, " ")
		if w := strings.ToUpper(word); w != "COPY" && w != "ADD" {
			continue
		}
		rest = strings.TrimSpace(rest)
		var args []string
		if strings.HasPrefix(rest, "[") {
			if json.Unmarshal([]byte(rest), &args) != nil {
				continue
			}
		} else {
			args = strings.Fields(rest)
		}
		var plain []string
		stage := false
		for _, a := range args {
			if strings.HasPrefix(a, "--") {
				stage = stage || strings.HasPrefix(a, "--from")
				continue
			}
			plain = append(plain, a)
		}
		if stage || len(plain) < 2 {
			continue
		}
		for _, s := range plain[:len(plain)-1] {
			if strings.Contains(s, "://") || strings.Contains(s, "$") || strings.HasPrefix(s, "<<") || strings.HasPrefix(s, "git@") {
				continue
			}
			if i := strings.IndexAny(s, "*?["); i >= 0 {
				s = path.Dir(s[:i] + "x")
			}
			out = append(out, s)
		}
	}
	return out
}

// dockerLines joins the continued lines of a Dockerfile and drops comments and blank lines.
func dockerLines(df string) []string {
	var out []string
	var cur strings.Builder
	for _, l := range strings.Split(strings.ReplaceAll(df, "\r\n", "\n"), "\n") {
		t := strings.TrimSpace(l)
		if strings.HasPrefix(t, "#") || (t == "" && cur.Len() == 0) {
			continue
		}
		if cont, ok := strings.CutSuffix(t, "\\"); ok {
			cur.WriteString(cont + " ")
			continue
		}
		cur.WriteString(t)
		if s := strings.TrimSpace(cur.String()); s != "" {
			out = append(out, s)
		}
		cur.Reset()
	}
	if s := strings.TrimSpace(cur.String()); s != "" {
		out = append(out, s)
	}
	return out
}

// sourceIn reports whether the COPY source s exists below the folder base of repo. A source that
// climbs out of the context is never found, as Docker refuses it too.
func sourceIn(repo, base, s string) bool {
	p := path.Clean(path.Join(base, strings.TrimPrefix(s, "/")))
	if p == ".." || strings.HasPrefix(p, "../") || (base != "." && p != base && !strings.HasPrefix(p, base+"/")) {
		return false
	}
	if p == "." || p == base {
		return true
	}
	dir := path.Dir(p)
	if dir != "." && !plainDir(repo, dir) {
		return false
	}
	_, err := os.Lstat(filepath.Join(repo, filepath.FromSlash(p)))
	return err == nil
}
