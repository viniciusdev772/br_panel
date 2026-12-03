package agent

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"os/user"
	"regexp"
	"strings"
	"sync"

	"github.com/viniciusdev772/br_panel/internal/node"
)

// The routes that run programs and create accounts are the broadest the agent has. Repository
// code (git hooks are off, but the build is the admin's own shell command) only ever runs as the
// apps' unprivileged user, in the panel's folders, with an environment free of loader tricks.

// userRe is a system account name (the same shape settings accepts for the apps' user).
var userRe = regexp.MustCompile(`^[a-z_][a-z0-9_-]{0,31}$`)

// userOK accepts an unprivileged account name: never root, nor one that maps to uid 0.
func userOK(name string) error {
	if !userRe.MatchString(name) || name == "root" {
		return fmt.Errorf("usuário inválido: %q", name)
	}
	if u, err := user.Lookup(name); err == nil && u.Uid == "0" {
		return fmt.Errorf("o usuário %q é root", name)
	}
	return nil
}

// progRe is a program: a bare name looked up in PATH or an absolute path.
var progRe = regexp.MustCompile(`^(/[A-Za-z0-9._+/-]+|[A-Za-z0-9._+-]+)$`)

// envKeyRe is a variable name the way validate.ParseEnv accepts them.
var envKeyRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// execOK checks a command before it runs: as the apps' user, inside the panel's folders.
func (p Policy) execOK(c node.Cmd) error {
	if c.User == "" {
		return errors.New("o agente só roda comandos com o usuário das apps (configure-o nas configurações do painel)")
	}
	if err := userOK(c.User); err != nil {
		return err
	}
	if !progRe.MatchString(c.Name) {
		return fmt.Errorf("programa inválido: %q", c.Name)
	}
	if !p.pathOK(c.Dir) && !p.isRoot(c.Dir) {
		return fmt.Errorf("pasta fora das pastas do BR Panel: %q", c.Dir)
	}
	if len(c.Stdin) > node.MaxStdin {
		return errors.New("entrada do comando grande demais")
	}
	if len(c.Args) > 4096 || len(c.Env) > 2048 {
		return errors.New("comando grande demais")
	}
	for _, a := range c.Args {
		if strings.ContainsRune(a, 0) {
			return errors.New("argumento inválido")
		}
	}
	for _, kv := range c.Env {
		k, v, ok := strings.Cut(kv, "=")
		if !ok || !envKeyRe.MatchString(k) || strings.ContainsRune(v, 0) {
			return errors.New("variável de ambiente inválida")
		}
		// runuser itself runs as root with this environment before it drops to the user: a
		// loader variable would run code as root.
		if strings.HasPrefix(k, "LD_") || k == "GCONV_PATH" {
			return fmt.Errorf("a variável %s não é aceita em outro servidor", k)
		}
	}
	return nil
}

// listenHostOK accepts loopback and the private network: the agent is not a port scanner.
func listenHostOK(host string) error {
	if host == "" || host == "127.0.0.1" {
		return nil
	}
	if a, err := netip.ParseAddr(host); err == nil && node.WGNetwork.Contains(a) {
		return nil
	}
	return fmt.Errorf("endereço não permitido: %q", host)
}

// fillEndpoints completes the endpoints sent as ":port" with the host the agent reaches the panel
// at (the panel may not know its own public address).
func (p Policy) fillEndpoints(c *node.WGConfig) error {
	for i, peer := range c.Peers {
		host, port, err := net.SplitHostPort(peer.Endpoint)
		if err != nil || host != "" {
			continue // Validate judges it
		}
		if p.PanelHost == "" {
			return errors.New("o agente não sabe o endereço do painel para a rede privada")
		}
		c.Peers[i].Endpoint = net.JoinHostPort(p.PanelHost, port)
	}
	return nil
}

// flushWriter sends every piece of a command's output as it comes, so the deploy log on the panel
// follows a remote build live.
type flushWriter struct {
	mu sync.Mutex
	w  http.ResponseWriter
	rc *http.ResponseController
}

func (f *flushWriter) Write(b []byte) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	n, err := f.w.Write(b)
	if err == nil {
		_ = f.rc.Flush() // a failed flush shows up as a failed write next time
	}
	return n, err
}
