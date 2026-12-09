package node

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"regexp"
	"strings"
	"time"
)

// Docker on another server (docs/adr/0010, 0008). The agent serves the Docker Engine API of its
// machine under /docker/ (filtered by its policy, internal/agent/dockerproxy.go) and a probe that
// lets the panel judge a container whose address only exists there.
const (
	// PathDockerProbe is the probe route (a POST with a ProbeReq body).
	PathDockerProbe = "/v1/docker/probe"

	// ProxyPrefix is where the agent serves the filtered Docker Engine API.
	ProxyPrefix      = "/docker"
	ProxyPrefixSlash = "/docker/"
)

// DockerDialer is implemented by a Node that can open a raw connection to its agent's HTTP
// server: the transport of docker.NewWithDialer.
type DockerDialer interface {
	DialAgent(ctx context.Context) (net.Conn, error)
}

// Prober is implemented by a Node that can probe an address inside its own machine.
type Prober interface {
	ProbeHTTP(ctx context.Context, req ProbeReq) (ok bool, why string)
}

// DetailProber is implemented by a Node that returns HTTP status, latency and a bounded body
// preview from PathDockerProbe (no response headers).
type DetailProber interface {
	ProbeHTTPDetail(ctx context.Context, req ProbeReq) ProbeReply
}

// MaxProbeSnippet bounds the body preview returned by ProbeDetail (4 KiB).
const MaxProbeSnippet = 4 << 10

// ProbeReq asks the server to connect to Addr (TCP) or, with Path, to GET it with Host as the
// Host header. Any accepts every status below 500.
type ProbeReq struct {
	Addr string `json:"addr"`
	Path string `json:"path,omitempty"`
	Host string `json:"host,omitempty"`
	Any  bool   `json:"any,omitempty"`
}

// ProbeReply is the answer of PathDockerProbe. Status, DurationMS and Snippet are populated on
// HTTP probes; response headers are never returned.
type ProbeReply struct {
	OK         bool   `json:"ok"`
	Why        string `json:"why,omitempty"`
	Status     int    `json:"status,omitempty"`
	DurationMS int64  `json:"duration_ms,omitempty"`
	Snippet    string `json:"snippet,omitempty"`
}

var (
	probePathRe = regexp.MustCompile(`^/[A-Za-z0-9._~!$&'()*+,;=:@%/-]{0,255}$`)
	probeHostRe = regexp.MustCompile(`^[A-Za-z0-9.-]{1,253}(:[0-9]{1,5})?$`)
)

// Validate accepts only what an agent may probe: a private or loopback address (a container, the
// published port, the private network), never a public one, and plain path and host values.
func (r ProbeReq) Validate() error {
	host, port, err := net.SplitHostPort(r.Addr)
	if err != nil {
		return fmt.Errorf("endereço inválido: %q", r.Addr)
	}
	ip, err := netip.ParseAddr(host)
	if err != nil || !(ip.IsPrivate() || ip.IsLoopback()) {
		return fmt.Errorf("a sonda só alcança endereços privados: %q", r.Addr)
	}
	if n := parsePort(port); n < 1 || n > 65535 {
		return fmt.Errorf("porta inválida: %q", r.Addr)
	}
	if r.Path != "" && !probePathRe.MatchString(r.Path) {
		return fmt.Errorf("caminho inválido: %q", r.Path)
	}
	if r.Host != "" && !probeHostRe.MatchString(r.Host) {
		return fmt.Errorf("host inválido: %q", r.Host)
	}
	return nil
}

func parsePort(s string) int {
	n := 0
	for _, c := range s {
		if c < '0' || c > '9' || n > 99999 {
			return 0
		}
		n = n*10 + int(c-'0')
	}
	return n
}

// Probe is the check the deploy gate makes on a container: a TCP connect (no Path) or an HTTP GET
// (3 s, redirects not followed). dial opens the connection (net.Dialer.DialContext in production).
// It runs on the machine that owns the address: here for this server, on the agent for another.
func Probe(ctx context.Context, dial func(ctx context.Context, network, addr string) (net.Conn, error), r ProbeReq) (bool, string) {
	rep := ProbeDetail(ctx, dial, r)
	return rep.OK, rep.Why
}

// ProbeDetail runs Probe and also returns the HTTP status code, latency in milliseconds and at
// most MaxProbeSnippet bytes of the response body (never response headers).
func ProbeDetail(ctx context.Context, dial func(ctx context.Context, network, addr string) (net.Conn, error), r ProbeReq) ProbeReply {
	if err := r.Validate(); err != nil {
		return ProbeReply{OK: false, Why: err.Error()}
	}
	start := time.Now()
	pctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if r.Path == "" {
		c, err := dial(pctx, "tcp", r.Addr)
		ms := time.Since(start).Milliseconds()
		if err != nil {
			return ProbeReply{OK: false, Why: "sem resposta em " + r.Addr, DurationMS: ms}
		}
		_ = c.Close()
		return ProbeReply{OK: true, DurationMS: ms}
	}
	cl := &http.Client{
		Timeout:       3 * time.Second,
		Transport:     &http.Transport{DialContext: dial, DisableKeepAlives: true},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	req, err := http.NewRequestWithContext(pctx, http.MethodGet, "http://"+r.Addr+r.Path, nil)
	if err != nil {
		return ProbeReply{OK: false, Why: err.Error(), DurationMS: time.Since(start).Milliseconds()}
	}
	if r.Host != "" {
		req.Host = r.Host
	}
	resp, err := cl.Do(req)
	ms := time.Since(start).Milliseconds()
	if err != nil {
		return ProbeReply{OK: false, Why: "sem resposta em " + r.Addr + r.Path, DurationMS: ms}
	}
	defer resp.Body.Close()
	snipBytes, _ := io.ReadAll(io.LimitReader(resp.Body, MaxProbeSnippet))
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
	snippet := strings.ReplaceAll(string(snipBytes), "\x00", "")
	ok := resp.StatusCode >= 200 && resp.StatusCode < 400
	if r.Any {
		ok = resp.StatusCode < 500
	}
	rep := ProbeReply{OK: ok, Status: resp.StatusCode, DurationMS: ms, Snippet: snippet}
	if !ok {
		rep.Why = fmt.Sprintf("%s respondeu %d", r.Path, resp.StatusCode)
	}
	return rep
}

// DialAgent implements DockerDialer: one stream of the tunnel, served by the agent's HTTP server.
func (r *Remote) DialAgent(ctx context.Context) (net.Conn, error) {
	c, err := r.dial(ctx)
	if err != nil {
		return nil, fmt.Errorf("%w (%s): %v", ErrUnreachable, r.name, err)
	}
	return halfCloser{c}, nil
}

// halfCloser gives a tunnel stream the CloseWrite a duplex exec session needs: closing a yamux
// stream only ends the writing side.
type halfCloser struct{ net.Conn }

func (h halfCloser) CloseWrite() error { return h.Conn.Close() }

// ProbeHTTP implements Prober. A server that cannot be reached is "not ready" with the reason.
func (r *Remote) ProbeHTTP(ctx context.Context, req ProbeReq) (bool, string) {
	rep := r.ProbeHTTPDetail(ctx, req)
	return rep.OK, rep.Why
}

// ProbeHTTPDetail implements DetailProber against PathDockerProbe.
func (r *Remote) ProbeHTTPDetail(ctx context.Context, req ProbeReq) ProbeReply {
	var rep ProbeReply
	if err := r.call(ctx, PathDockerProbe, req, &rep); err != nil {
		return ProbeReply{OK: false, Why: strings.TrimSpace(err.Error())}
	}
	return rep
}

// ProbeHTTPDetail implements DetailProber on this machine.
func (Local) ProbeHTTPDetail(ctx context.Context, req ProbeReq) ProbeReply {
	var nd net.Dialer
	return ProbeDetail(ctx, nd.DialContext, req)
}
