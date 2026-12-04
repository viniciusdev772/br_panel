// Package docker talks to the Docker Engine: the REST API over the daemon's unix socket (stdlib
// net/http only) for everything stateful or streaming, and the `docker` CLI only where no API
// exists (`buildx build`, `compose`). It receives plain values (socket path, registry
// credentials as Auth) and never imports store, settings or deploy, so the layers above decide
// what to run and this package decides how to ask Docker.
package docker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	// TargetAPI is the newest Engine API version the client speaks. A newer daemon is asked to
	// answer in this version, so one code path serves Docker 25 to 29.
	TargetAPI = "1.44"
	// MinAPI is the oldest daemon accepted (Docker 20.10; Ubuntu 22.04's docker.io is 1.43).
	// Nothing the panel uses needs more than this.
	MinAPI = "1.41"
	// DefaultSocket is where Docker listens unless daemon.json says otherwise.
	DefaultSocket = "/var/run/docker.sock"
)

// ErrNoDocker means the daemon cannot be reached (not installed, stopped, wrong socket). It is
// "unknown", never "no containers": callers must not conclude anything from the absence of data.
var ErrNoDocker = errors.New("o Docker não está instalado ou não está rodando")

// ErrNoImage is returned when a container is created from an image that is not present locally;
// the caller pulls it and tries once more.
var ErrNoImage = errors.New("imagem não encontrada no Docker local")

// APIError is an error answered by the daemon as {"message": "..."}.
type APIError struct {
	Status  int
	Message string
	Method  string
	Path    string
}

func (e *APIError) Error() string {
	msg := strings.TrimSpace(e.Message)
	if msg == "" {
		msg = http.StatusText(e.Status)
	}
	return fmt.Sprintf("docker: %s (%s %s: HTTP %d)", msg, e.Method, e.Path, e.Status)
}

// Is makes a 404 about a missing image match ErrNoImage.
func (e *APIError) Is(target error) bool {
	return target == ErrNoImage && e.Status == http.StatusNotFound && strings.Contains(strings.ToLower(e.Message), "no such image")
}

func apiStatus(err error) int {
	var ae *APIError
	if errors.As(err, &ae) {
		return ae.Status
	}
	return 0
}

// IsNotFound reports whether the daemon answered 404 (no such container, image, network, ...).
func IsNotFound(err error) bool { return apiStatus(err) == http.StatusNotFound }

// IsConflict reports whether the daemon answered 409 (name already in use, image in use, ...).
func IsConflict(err error) bool { return apiStatus(err) == http.StatusConflict }

// IsNotModified reports 304 (already started / already stopped).
func IsNotModified(err error) bool { return apiStatus(err) == http.StatusNotModified }

// Client is a handle on one Docker daemon. It is safe for concurrent use.
type Client struct {
	sock    string
	dial    func(ctx context.Context) (net.Conn, error) // non-nil: a daemon reached through an agent tunnel (no local socket)
	label   string                                      // name of the remote server, for messages
	prefix  string                                      // path prefix of the agent's Docker proxy
	hc      *http.Client
	debug   io.Writer
	dataDir string
	bin     string // docker CLI; "" = look up "docker" in PATH

	mu  sync.Mutex
	api string // negotiated version, "" until the first Ping

	dfMu  sync.Mutex
	dfAt  time.Time
	dfVal *DiskUsage
	dfRun *dfCall // the /system/df request in flight, shared by every caller

	buildxMu sync.Mutex
	buildxOK bool // buildx answered once (a negative answer is re-checked: it may be installed later)

	rcliMu sync.RWMutex
	rcli   RemoteCLI // set by UseRemoteCLI on the client of another server
}

// Option tunes New.
type Option func(*Client)

// WithDataDir sets the panel data directory: builds use it as HOME and for the throw-away
// DOCKER_CONFIG directories (<data>/tmp/dockercfg-*). Without it the system temp dir is used.
func WithDataDir(dir string) Option { return func(c *Client) { c.dataDir = dir } }

// WithDebug logs "METHOD /path" of every request (never queries, headers or bodies: registry
// credentials travel in a header).
func WithDebug(w io.Writer) Option { return func(c *Client) { c.debug = w } }

// WithBinary sets the docker CLI used by Build and Compose (tests point it at a script).
func WithBinary(path string) Option { return func(c *Client) { c.bin = path } }

// New returns a client for the daemon listening on the unix socket sock ("" = DefaultSocket).
// Nothing is contacted until the first call.
func New(sock string, opts ...Option) *Client {
	if sock == "" {
		sock = DefaultSocket
	}
	c := &Client{sock: sock}
	c.hc = &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{Timeout: 10 * time.Second}).DialContext(ctx, "unix", sock)
		},
		// Bodies are small JSON or already-framed streams; compression only costs CPU.
		DisableCompression: true,
		MaxIdleConns:       8,
		IdleConnTimeout:    30 * time.Second,
	}}
	for _, o := range opts {
		o(c)
	}
	return c
}

// Factory returns a function that yields a client for the socket get() currently names, reusing
// the previous one while the path does not change (so the negotiated API version and the disk
// usage cache survive, and a settings edit takes effect on the next call).
func Factory(get func() string, opts ...Option) func() *Client {
	var (
		mu  sync.Mutex
		cur *Client
	)
	return func() *Client {
		sock := get()
		if sock == "" {
			sock = DefaultSocket
		}
		mu.Lock()
		defer mu.Unlock()
		if cur == nil || cur.sock != sock {
			cur = New(sock, opts...)
		}
		return cur
	}
}

// Socket returns the unix socket path of the daemon.
func (c *Client) Socket() string { return c.sock }

// DataDir returns the panel data directory given to WithDataDir.
func (c *Client) DataDir() string { return c.dataDir }

// ---- version negotiation ----

// versionLess compares "1.41"-style versions numerically.
func versionLess(a, b string) bool {
	ap, bp := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < len(ap) || i < len(bp); i++ {
		var x, y int
		if i < len(ap) {
			x, _ = strconv.Atoi(ap[i])
		}
		if i < len(bp) {
			y, _ = strconv.Atoi(bp[i])
		}
		if x != y {
			return x < y
		}
	}
	return false
}

// PingInfo is what GET /_ping reports.
type PingInfo struct {
	// DaemonAPI is the newest API version the daemon speaks; API is the version the client uses
	// (min(DaemonAPI, TargetAPI)).
	DaemonAPI, API string
	OSType         string
	BuilderVersion string
	Experimental   bool
}

// Ping contacts the daemon, negotiates the API version and returns what it answered. It returns
// an error wrapping ErrNoDocker when nothing listens on the socket, and a plain error when the
// daemon is older than MinAPI.
func (c *Client) Ping(ctx context.Context) (PingInfo, error) {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://docker"+c.prefix+"/_ping", nil)
	if err != nil {
		return PingInfo{}, err
	}
	c.logReq(req.Method, "/_ping")
	resp, err := c.hc.Do(req)
	if err != nil {
		c.resetAPI()
		return PingInfo{}, c.transportErr(err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<10))
	if resp.StatusCode == http.StatusBadGateway && c.dial != nil {
		return PingInfo{}, fmt.Errorf("%w (%s): o agente não alcançou o socket do Docker", ErrNoDocker, c.where())
	}
	if resp.StatusCode != http.StatusOK {
		return PingInfo{}, fmt.Errorf("docker: /_ping respondeu HTTP %d (%s é mesmo do Docker?)", resp.StatusCode, c.where())
	}
	daemon := resp.Header.Get("API-Version")
	if daemon == "" {
		// A daemon that does not send the header predates API negotiation (< 1.25).
		daemon = "1.24"
	}
	if versionLess(daemon, MinAPI) {
		return PingInfo{}, fmt.Errorf("a versão do Docker é antiga demais (API %s; o mínimo é %s, Docker 20.10): atualize o Docker Engine", daemon, MinAPI)
	}
	api := TargetAPI
	if versionLess(daemon, TargetAPI) {
		api = daemon
	}
	c.mu.Lock()
	c.api = api
	c.mu.Unlock()
	return PingInfo{
		DaemonAPI: daemon, API: api,
		OSType:         resp.Header.Get("OSType"),
		BuilderVersion: resp.Header.Get("Builder-Version"),
		Experimental:   resp.Header.Get("Docker-Experimental") == "true",
	}, nil
}

// APIVersion returns the negotiated version ("" before the first call).
func (c *Client) APIVersion() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.api
}

func (c *Client) resetAPI() {
	c.mu.Lock()
	c.api = ""
	c.mu.Unlock()
}

func (c *Client) ensureAPI(ctx context.Context) (string, error) {
	if v := c.APIVersion(); v != "" {
		return v, nil
	}
	info, err := c.Ping(ctx)
	if err != nil {
		return "", err
	}
	return info.API, nil
}

// transportErr turns "nothing is listening" into ErrNoDocker and leaves other errors alone.
func (c *Client) transportErr(err error) error {
	if err == nil {
		return nil
	}
	if c.dial != nil && !errors.Is(err, context.Canceled) {
		return fmt.Errorf("%w (%s): %v", ErrNoDocker, c.where(), rootCause(err))
	}
	var op *net.OpError
	if errors.Is(err, syscall.ENOENT) || errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.EACCES) ||
		errors.Is(err, syscall.ENOTSOCK) || (errors.As(err, &op) && op.Op == "dial" && !op.Timeout()) {
		return fmt.Errorf("%w (%s): %v", ErrNoDocker, c.where(), rootCause(err))
	}
	return err
}

func rootCause(err error) error {
	for {
		u := errors.Unwrap(err)
		if u == nil {
			return err
		}
		err = u
	}
}

func (c *Client) logReq(method, p string) {
	if c.debug != nil {
		fmt.Fprintf(c.debug, "docker %s %s\n", method, p)
	}
}

// ---- requests ----

// request is one call to the daemon.
type request struct {
	method string
	path   string // without the /vX.YY prefix
	query  url.Values
	body   any         // JSON-encoded when non-nil
	raw    io.Reader   // sent as is (a tar, ...); wins over body
	header http.Header // extra headers
}

func (c *Client) url(api string, r request) string {
	u := "http://docker" + c.prefix + "/v" + api + r.path
	if len(r.query) > 0 {
		u += "?" + r.query.Encode()
	}
	return u
}

// stream sends r and returns the response for any 2xx status. Other statuses are decoded into an
// *APIError (the body is consumed and closed). The caller closes the body.
func (c *Client) stream(ctx context.Context, r request) (*http.Response, error) {
	api, err := c.ensureAPI(ctx)
	if err != nil {
		return nil, err
	}
	var body io.Reader
	switch {
	case r.raw != nil:
		body = r.raw
	case r.body != nil:
		b, err := json.Marshal(r.body)
		if err != nil {
			return nil, fmt.Errorf("docker: codificando a requisição: %w", err)
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, r.method, c.url(api, r), body)
	if err != nil {
		return nil, err
	}
	for k, v := range r.header {
		req.Header[k] = v
	}
	if r.body != nil && r.raw == nil {
		req.Header.Set("Content-Type", "application/json")
	}
	c.logReq(r.method, "/v"+api+r.path)
	resp, err := c.hc.Do(req)
	if err != nil {
		if ctx.Err() == nil {
			c.resetAPI() // the daemon may have been replaced; negotiate again next time
		}
		if ctx.Err() != nil {
			return nil, err
		}
		return nil, c.transportErr(err)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		defer resp.Body.Close()
		return nil, decodeError(resp, r)
	}
	return resp, nil
}

func decodeError(resp *http.Response, r request) error {
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	msg := strings.TrimSpace(string(b))
	var m struct {
		Message string `json:"message"`
	}
	if json.Unmarshal(b, &m) == nil && m.Message != "" {
		msg = m.Message
	}
	return &APIError{Status: resp.StatusCode, Message: msg, Method: r.method, Path: r.path}
}

// maxJSONAnswer bounds a decoded answer; the largest real ones (lists of a busy server) are a few MiB.
const maxJSONAnswer = 64 << 20

// do sends r, optionally decodes a JSON answer into out, and closes the response.
func (c *Client) do(ctx context.Context, r request, out any) error {
	resp, err := c.stream(ctx, r)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if out == nil {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
		return nil
	}
	// The answer may come from the agent of another server: it is bounded, so that server cannot
	// make the panel hold an endless document in memory (a cut one fails to decode).
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxJSONAnswer)).Decode(out); err != nil && !errors.Is(err, io.EOF) {
		return fmt.Errorf("docker: resposta inválida de %s: %w", r.path, err)
	}
	return nil
}

// short bounds a quick call so a hung daemon cannot hang a page.
func short(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, 30*time.Second)
}

func filtersJSON(f map[string][]string) string {
	if len(f) == 0 {
		return ""
	}
	b, _ := json.Marshal(f)
	return string(b)
}

// ---- daemon information ----

// VersionInfo is GET /version.
type VersionInfo struct {
	Version       string `json:"Version"`
	APIVersion    string `json:"ApiVersion"`
	MinAPIVersion string `json:"MinAPIVersion"`
	OS            string `json:"Os"`
	Arch          string `json:"Arch"`
	KernelVersion string `json:"KernelVersion"`
}

// Version returns the daemon's version.
func (c *Client) Version(ctx context.Context) (VersionInfo, error) {
	ctx, cancel := short(ctx)
	defer cancel()
	var v VersionInfo
	err := c.do(ctx, request{method: http.MethodGet, path: "/version"}, &v)
	return v, err
}

// SystemInfo is the part of GET /info the panel uses.
type SystemInfo struct {
	ID                 string   `json:"ID"`
	ServerVersion      string   `json:"ServerVersion"`
	Driver             string   `json:"Driver"`
	DockerRootDir      string   `json:"DockerRootDir"`
	CgroupDriver       string   `json:"CgroupDriver"`
	CgroupVersion      string   `json:"CgroupVersion"`
	LiveRestoreEnabled bool     `json:"LiveRestoreEnabled"`
	NCPU               int      `json:"NCPU"`
	MemTotal           int64    `json:"MemTotal"`
	Containers         int      `json:"Containers"`
	ContainersRunning  int      `json:"ContainersRunning"`
	Images             int      `json:"Images"`
	OperatingSystem    string   `json:"OperatingSystem"`
	KernelVersion      string   `json:"KernelVersion"`
	LoggingDriver      string   `json:"LoggingDriver"`
	SecurityOptions    []string `json:"SecurityOptions"`
	Warnings           []string `json:"Warnings"`
	Swarm              struct {
		LocalNodeState string `json:"LocalNodeState"`
	} `json:"Swarm"`
}

// Info returns GET /info.
func (c *Client) Info(ctx context.Context) (SystemInfo, error) {
	ctx, cancel := short(ctx)
	defer cancel()
	var v SystemInfo
	err := c.do(ctx, request{method: http.MethodGet, path: "/info"}, &v)
	return v, err
}

// SocketExists reports whether a unix socket is present at the client's path (cheap hint for the
// UI: "not installed" versus "stopped"; it does not prove the daemon answers).
func (c *Client) SocketExists() bool {
	if c.dial != nil {
		return true // the daemon on another server answers or not; Ping decides
	}
	fi, err := os.Stat(c.sock)
	return err == nil && fi.Mode()&os.ModeSocket != 0
}
