package docker

import (
	"context"
	"errors"
	"net"
	"net/http"
	"sync"
	"time"
)

// ProxyPrefix is where the agent of another server serves the Docker Engine API (docs/adr/0010):
// the client of a remote daemon sends "/docker/v1.44/containers/json" and the agent forwards
// "/v1.44/containers/json" to its own socket, after its policy approved the request.
const ProxyPrefix = "/docker"

// ErrRemoteCLI is the answer to a build or compose request for a daemon on another server: those
// run the docker CLI, which only exists on the panel's own machine for now.
var ErrRemoteCLI = errors.New("construir imagens (Dockerfile, automático, compose) ainda só funciona neste servidor; em outro servidor use a origem \"imagem\"")

// NewWithDialer returns a client for a daemon on another server. dial opens one connection to
// that server's agent (a stream of the tunnel); the API is reached under ProxyPrefix and the exec
// hijack uses the same dialer. label names the server in error messages. Build and Compose are
// refused (ErrRemoteCLI): the CLI would need DOCKER_HOST on the panel's machine.
func NewWithDialer(label string, dial func(ctx context.Context) (net.Conn, error), opts ...Option) *Client {
	c := &Client{dial: dial, label: label, prefix: ProxyPrefix}
	c.hc = &http.Client{Transport: &http.Transport{
		DialContext:        func(ctx context.Context, _, _ string) (net.Conn, error) { return dial(ctx) },
		DisableCompression: true,
		MaxIdleConns:       8,
		IdleConnTimeout:    30 * time.Second,
	}}
	for _, o := range opts {
		o(c)
	}
	return c
}

// Remote reports whether the client talks to a daemon on another server.
func (c *Client) Remote() bool { return c.dial != nil }

// where names the daemon in a message.
func (c *Client) where() string {
	if c.dial != nil {
		return "servidor " + c.label
	}
	return "socket " + c.sock
}

// needLocalCLI refuses CLI-based operations on a remote daemon.
func (c *Client) needLocalCLI() error {
	if c.dial != nil {
		return ErrRemoteCLI
	}
	return nil
}

// connect opens a raw connection to the daemon (used by the exec hijack).
func (c *Client) connect(ctx context.Context) (net.Conn, error) {
	if c.dial != nil {
		return c.dial(ctx)
	}
	return (&net.Dialer{Timeout: 10 * time.Second}).DialContext(ctx, "unix", c.sock)
}

// Pool hands out one client per server, so the negotiated API version and the disk usage cache
// survive between calls. Get returns nil for a server whose dialer is unknown.
type Pool struct {
	mu      sync.Mutex
	clients map[string]*Client
	// Dialer returns the dial function of the server called name, or nil when it is unknown.
	Dialer func(name string) func(ctx context.Context) (net.Conn, error)
	// Opts are given to every client.
	Opts []Option
}

// Get returns the client of the server called name (nil when there is none).
func (p *Pool) Get(name string) *Client {
	if p == nil || p.Dialer == nil || name == "" {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if c := p.clients[name]; c != nil {
		return c
	}
	dial := p.Dialer(name)
	if dial == nil {
		return nil
	}
	if p.clients == nil {
		p.clients = map[string]*Client{}
	}
	c := NewWithDialer(name, dial, p.Opts...)
	p.clients[name] = c
	return c
}
