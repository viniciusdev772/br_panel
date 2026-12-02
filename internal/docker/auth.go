package docker

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// hubServer is how Docker itself names Docker Hub in credentials (config.json, X-Registry-Auth).
const hubServer = "https://index.docker.io/v1/"

// Auth is one registry credential. The password never leaves this package except inside the
// X-Registry-Auth header or a throw-away config.json; nothing here logs it.
type Auth struct {
	// Server is the registry host[:port] ("ghcr.io", "registry.example.com:5000"); any Docker Hub
	// spelling (docker.io, index.docker.io, registry-1.docker.io, the v1 URL) means Docker Hub.
	Server   string
	Username string
	Password string
	// IdentityToken replaces Username/Password for registries that issue one.
	IdentityToken string
}

// Registry is a stored credential as the layers above hold it (name, server, user, password).
type Registry struct {
	Name     string
	Server   string
	Username string
	Password string
}

// Ref is a parsed image reference.
type Ref struct {
	// Host is the registry host[:port]; Docker Hub is "docker.io".
	Host string
	// Repo is the repository path below the host (Docker Hub official images get "library/").
	Repo   string
	Tag    string // empty when a digest is given or none was written
	Digest string // "sha256:..." or empty
}

// ParseRef splits an image reference ([host[:port]/]repo[:tag][@digest]) the way Docker does:
// the first component is a registry only when it looks like a host (has "." or ":" or is
// "localhost"). It does not validate (see validate.ImageRef); an empty repository is an error.
func ParseRef(ref string) (Ref, error) {
	var r Ref
	name := strings.TrimSpace(ref)
	if name == "" {
		return r, errors.New("referência de imagem vazia")
	}
	if i := strings.Index(name, "@"); i >= 0 {
		name, r.Digest = name[:i], name[i+1:]
	}
	if i := strings.LastIndex(name, ":"); i > strings.LastIndex(name, "/") {
		name, r.Tag = name[:i], name[i+1:]
	}
	parts := strings.Split(name, "/")
	r.Host = "docker.io"
	if len(parts) > 1 && (strings.ContainsAny(parts[0], ".:") || parts[0] == "localhost") {
		r.Host, parts = strings.ToLower(parts[0]), parts[1:]
	}
	r.Repo = strings.Join(parts, "/")
	if r.Repo == "" {
		return r, fmt.Errorf("referência de imagem inválida: %q", ref)
	}
	if isHubHost(r.Host) {
		r.Host = "docker.io"
		if !strings.Contains(r.Repo, "/") {
			r.Repo = "library/" + r.Repo
		}
	}
	return r, nil
}

// String returns the canonical reference (host/repo[:tag][@digest]).
func (r Ref) String() string {
	s := r.Host + "/" + r.Repo
	if r.Tag != "" {
		s += ":" + r.Tag
	}
	if r.Digest != "" {
		s += "@" + r.Digest
	}
	return s
}

func isHubHost(h string) bool {
	switch strings.ToLower(h) {
	case "docker.io", "index.docker.io", "registry-1.docker.io":
		return true
	}
	return false
}

// normServer maps every Docker Hub spelling to one value and strips scheme and path from the
// rest, so "https://ghcr.io/" and "ghcr.io" compare equal.
func normServer(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.TrimPrefix(strings.TrimPrefix(s, "https://"), "http://")
	if i := strings.Index(s, "/"); i >= 0 {
		s = s[:i]
	}
	if isHubHost(s) {
		return "docker.io"
	}
	return s
}

// ServerAddress is the serveraddress Docker expects for this credential.
func (a Auth) ServerAddress() string {
	if normServer(a.Server) == "docker.io" {
		return hubServer
	}
	return normServer(a.Server)
}

// Header returns the value of the X-Registry-Auth header (base64url JSON), "" for no credential.
// Treat it as a secret: build it per call and do not log it.
func (a Auth) Header() string {
	if a.Server == "" || (a.Username == "" && a.IdentityToken == "") {
		return ""
	}
	m := map[string]string{"serveraddress": a.ServerAddress()}
	if a.IdentityToken != "" {
		m["identitytoken"] = a.IdentityToken
	} else {
		m["username"], m["password"] = a.Username, a.Password
	}
	b, _ := json.Marshal(m)
	return base64.URLEncoding.EncodeToString(b)
}

// configAuth is the entry of a docker config.json "auths" map.
func (a Auth) configAuth() map[string]string {
	if a.IdentityToken != "" {
		return map[string]string{"identitytoken": a.IdentityToken}
	}
	return map[string]string{"auth": base64.StdEncoding.EncodeToString([]byte(a.Username + ":" + a.Password))}
}

// AuthFor picks the credential for ref: the registry whose server equals the image's registry
// host (Docker Hub spellings normalised). An image never receives the credentials of another
// host. It returns nil when none matches.
func AuthFor(ref string, regs []Registry) *Auth {
	r, err := ParseRef(ref)
	if err != nil {
		return nil
	}
	want := normServer(r.Host)
	for _, g := range regs {
		if normServer(g.Server) == want {
			return &Auth{Server: g.Server, Username: g.Username, Password: g.Password}
		}
	}
	return nil
}
