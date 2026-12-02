package docker

import (
	"fmt"
	"regexp"
	"strings"
)

// Ids, names and image references end up inside the request path, and url() does not escape
// them: a value holding "?", "#", "%" or "../" would change the endpoint or the query the daemon
// sees. Callers validate too, but this is the last point before a root-privileged request, so
// every segment is checked here.
var (
	// segRe fits container, network and volume names and ids (daemon names: [a-zA-Z0-9][a-zA-Z0-9_.-]).
	segRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,254}$`)
	// imageRefRe allows what a reference may hold: repository path, tag, digest.
	imageRefRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/@-]{0,511}$`)
)

// segPath returns prefix + id + suffix after checking that id is a single safe path segment.
func segPath(kind, prefix, id, suffix string) (string, error) {
	if !segRe.MatchString(id) {
		return "", fmt.Errorf("docker: %s inválido: %q", kind, id)
	}
	return prefix + id + suffix, nil
}

// imagePath is segPath for image references (they legitimately contain "/", ":" and "@").
func imagePath(name, suffix string) (string, error) {
	if !imageRefRe.MatchString(name) || strings.Contains(name, "..") || strings.Contains(name, "//") {
		return "", fmt.Errorf("docker: imagem inválida: %q", name)
	}
	return "/images/" + name + suffix, nil
}

func containerPath(id, suffix string) (string, error) {
	return segPath("contêiner", "/containers/", id, suffix)
}
