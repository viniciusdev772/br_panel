// Package dockertest is the test double of the Docker Engine for internal/docker and the packages
// above it: an in-memory fake of the Engine API served on a unix socket in t.TempDir(), plus the
// helpers that run the same tests against a real daemon when one is reachable.
//
// The fake is a contract fake: every docker.Client method has a behaviour here and a twin in
// internal/docker/integration_test.go that runs the same scenario on a real daemon, so drift
// between the two is caught on any machine that has Docker. It does not run processes: a container
// "runs" according to a tiny script interpreter (echo, sleep, exit, cat, printenv) that is
// enough to produce logs, exit codes and exec output.
package dockertest

import (
	"archive/tar"
	"bytes"
	"cmp"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/viniciusdev772/br_panel/internal/docker"
)

// Call is one request the fake received.
type Call struct {
	Method string
	// Path is the request path without the /vX.YY prefix; Version is that prefix ("" when absent).
	Path    string
	Version string
	Query   url.Values
	Header  http.Header
	// Body is the request body (up to 256 KiB), for create calls and similar.
	Body []byte
}

// ImageSpec describes an image known to the fake.
type ImageSpec struct {
	Cmd, Entrypoint []string
	User            string
	Arch            string   // CPU architecture (default: Server.Arch or "amd64")
	ExposedPorts    []string // "80/tcp"
	Volumes         []string
	Healthcheck     []string // Test, e.g. {"CMD-SHELL", "true"}
	Labels          map[string]string
}

// Server is the fake daemon.
type Server struct {
	t    testing.TB
	Sock string
	srv  *http.Server

	// Arch is the CPU architecture reported by /version and as the default of images ("amd64" when empty).
	Arch string

	// ExecHook, when set, may answer an exec before the built-in interpreter does.
	// CreateWarnings are returned in the Warnings of every container create.
	CreateWarnings []string

	// Users maps a user name to {uid, gid} for the fake `id -u|-g NAME` of a one-off container.
	// Set it before the first container starts.
	Users map[string][2]int

	ExecHook func(container string, cmd []string, stdin string) (stdout, stderr string, code int, handled bool)

	mu     sync.Mutex
	api    string
	ctrs   map[string]*ctr
	imgs   map[string]*img
	remote map[string]ImageSpec
	nets   map[string]*netw
	vols   map[string]*vol
	execs  map[string]*exe
	fails  []*failRule
	slow   map[string]time.Duration
	calls  []Call
	events []event
	evCh   chan struct{}
	dropCh chan struct{} // closed by DropEventStreams: open /events streams end
	subnet int
}

type failRule struct {
	method, path string
	status       int
	msg          string
}

type img struct {
	id    string
	tags  []string
	spec  ImageSpec
	size  int64
	built time.Time
}

type logEntry struct {
	stream byte
	ts     time.Time
	text   string
}

type endpoint struct {
	ip, gw  string
	aliases []string
	netID   string
}

type ctr struct {
	id, name  string
	image     string
	imageID   string
	body      map[string]any
	labels    map[string]string
	env       []string
	cmd       []string
	status    string // created | running | exited
	exit      int
	pid       int
	started   time.Time
	finished  time.Time
	restarts  int
	nets      map[string]*endpoint
	logs      []logEntry
	done      chan struct{} // closed when the container stops
	created   time.Time
	memory    int64
	nanoCPUs  int64
	pidsLimit *int64
	restart   string
	health    string // overrides the always-healthy default (SetHealth)
}

type netw struct {
	id, name, subnet, gw string
	labels               map[string]string
	internal             bool
	members              map[string]string // container id -> ip
}

type vol struct {
	name   string
	labels map[string]string
	at     time.Time
}

type exe struct {
	id, ctr string
	cmd     []string
	env     []string
	stdin   bool
	running bool
	exit    *int
	pid     int
}

type event struct {
	typ, action, id string
	attrs           map[string]string
	at              time.Time
}

var verRe = regexp.MustCompile(`^/v(\d+\.\d+)`)

// New starts the fake on a unix socket in t.TempDir() and stops it when the test ends. The
// default advertised API version is 1.56 (Docker 29.9).
func New(t testing.TB) *Server {
	t.Helper()
	// Unix socket paths are limited to ~104 bytes: t.TempDir() of a long test name can exceed it.
	dir, err := os.MkdirTemp("", "dkt")
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{
		t: t, Sock: filepath.Join(dir, "d.sock"), api: "1.56",
		ctrs: map[string]*ctr{}, imgs: map[string]*img{}, remote: map[string]ImageSpec{},
		nets: map[string]*netw{}, vols: map[string]*vol{}, execs: map[string]*exe{},
		evCh: make(chan struct{}), dropCh: make(chan struct{}),
	}
	ln, err := net.Listen("unix", s.Sock)
	if err != nil {
		t.Fatal(err)
	}
	s.srv = &http.Server{Handler: s}
	go s.srv.Serve(ln)
	t.Cleanup(func() {
		s.srv.Close()
		os.RemoveAll(dir)
	})
	s.nets["bridge"] = &netw{id: randID(), name: "bridge", subnet: "172.17.0.0/16", gw: "172.17.0.1", members: map[string]string{}}
	return s
}

// Client returns a docker.Client wired to the fake.
func (s *Server) Client(opts ...docker.Option) *docker.Client { return docker.New(s.Sock, opts...) }

// SetAPIVersion changes the API-Version the fake advertises (negotiation tests).
func (s *Server) SetAPIVersion(v string) {
	s.mu.Lock()
	s.api = v
	s.mu.Unlock()
}

// AddImage makes ref present locally.
func (s *Server) AddImage(ref string, spec ImageSpec) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.addImage(ref, spec)
}

func (s *Server) addImage(ref string, spec ImageSpec) string {
	ref = canonical(ref)
	for _, i := range s.imgs {
		for _, t := range i.tags {
			if t == ref {
				return i.id
			}
		}
	}
	i := &img{id: "sha256:" + randID(), tags: []string{ref}, spec: spec, size: 5 << 20, built: time.Now()}
	s.imgs[i.id] = i
	return i.id
}

// AddRemoteImage makes ref downloadable by a pull.
func (s *Server) AddRemoteImage(ref string, spec ImageSpec) {
	s.mu.Lock()
	s.remote[canonical(ref)] = spec
	s.mu.Unlock()
}

// FailNext makes the next request whose "METHOD /path" (version prefix removed) starts with
// pattern answer status with {"message": msg}. A pattern without a method matches any method.
func (s *Server) FailNext(pattern string, status int, msg string) {
	method, path := "", pattern
	if m, p, ok := strings.Cut(pattern, " "); ok {
		method, path = m, p
	}
	s.mu.Lock()
	s.fails = append(s.fails, &failRule{method: method, path: path, status: status, msg: msg})
	s.mu.Unlock()
}

// Slow makes every request whose path (version prefix removed) starts with pathPrefix wait d
// before it is handled, or until the client goes away (a hung daemon call).
func (s *Server) Slow(pathPrefix string, d time.Duration) {
	s.mu.Lock()
	if s.slow == nil {
		s.slow = map[string]time.Duration{}
	}
	s.slow[pathPrefix] = d
	s.mu.Unlock()
}

// Calls returns a copy of every request received so far.
func (s *Server) Calls() []Call {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Call(nil), s.calls...)
}

// CallsTo returns the calls whose "METHOD /path" starts with pattern.
func (s *Server) CallsTo(pattern string) []Call {
	var out []Call
	for _, c := range s.Calls() {
		if strings.HasPrefix(c.Method+" "+c.Path, pattern) {
			out = append(out, c)
		}
	}
	return out
}

// ContainerNames lists the existing containers' names (sorted).
func (s *Server) ContainerNames() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for _, c := range s.ctrs {
		out = append(out, c.name)
	}
	sort.Strings(out)
	return out
}

// Emit publishes a daemon event (type "container", action "oom" or "health_status: unhealthy",
// ...) with the container's name and labels as attributes, like the real daemon.
func (s *Server) Emit(typ, action, container string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	attrs := map[string]string{"name": container}
	id := container
	if c := s.find(container); c != nil {
		attrs, id = s.ctrAttrs(c), c.id
	}
	s.emit(typ, action, id, attrs)
}

// SetHealth sets what the container's inspect reports as Health.Status ("unhealthy", "healthy",
// "starting"); the daemon event is not emitted (use Emit).
func (s *Server) SetHealth(container, status string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c := s.find(container); c != nil {
		c.health = status
	}
}

// SetRestarts sets the RestartCount the container's inspect reports (restarts done by the
// daemon's restart policy before the test looks at it).
func (s *Server) SetRestarts(container string, n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c := s.find(container); c != nil {
		c.restarts = n
	}
}

// DropEventStreams ends every open /events stream (a daemon restart or a network drop).
func (s *Server) DropEventStreams() {
	s.mu.Lock()
	defer s.mu.Unlock()
	close(s.dropCh)
	s.dropCh = make(chan struct{})
}

// Crash makes a running container exit by itself with code (what an app crash looks like).
func (s *Server) Crash(name string, code int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c := s.find(name); c != nil && c.status == "running" {
		s.stop(c, code, "die")
	}
}

func randID() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// canonical gives refs a tag ("alpine" -> "alpine:latest") so lookups agree.
func canonical(ref string) string {
	if strings.Contains(ref, "@") {
		return ref
	}
	if i := strings.LastIndex(ref, ":"); i > strings.LastIndex(ref, "/") {
		return ref
	}
	return ref + ":latest"
}

// ---- HTTP ----

func (s *Server) writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (s *Server) fail(w http.ResponseWriter, status int, format string, a ...any) {
	s.writeJSON(w, status, map[string]string{"message": fmt.Sprintf(format, a...)})
}

// ServeHTTP implements http.Handler.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path, ver := r.URL.Path, ""
	if m := verRe.FindStringSubmatch(path); m != nil {
		ver, path = m[1], path[len(m[0]):]
	}
	var body []byte
	if r.Body != nil && path != "/images/load" {
		body, _ = io.ReadAll(io.LimitReader(r.Body, 256<<10))
		r.Body = io.NopCloser(bytes.NewReader(body))
	}
	s.mu.Lock()
	s.calls = append(s.calls, Call{Method: r.Method, Path: path, Version: ver, Query: r.URL.Query(), Header: r.Header.Clone(), Body: body})
	api := s.api
	var wait time.Duration
	for p, d := range s.slow {
		if strings.HasPrefix(path, p) {
			wait = d
		}
	}
	for i, f := range s.fails {
		if strings.HasPrefix(path, f.path) && (f.method == "" || f.method == r.Method) {
			s.fails = append(s.fails[:i], s.fails[i+1:]...)
			s.mu.Unlock()
			s.fail(w, f.status, "%s", f.msg)
			return
		}
	}
	s.mu.Unlock()
	if wait > 0 {
		select {
		case <-time.After(wait):
		case <-r.Context().Done():
			return
		}
	}

	if path == "/_ping" {
		w.Header().Set("API-Version", api)
		w.Header().Set("OSType", "linux")
		w.Header().Set("Docker-Experimental", "false")
		w.Header().Set("Builder-Version", "2")
		w.WriteHeader(http.StatusOK)
		if r.Method != http.MethodHead {
			io.WriteString(w, "OK")
		}
		return
	}
	// A real daemon refuses versions it does not speak.
	if ver != "" && versionGreater(ver, api) {
		s.fail(w, http.StatusBadRequest, "client version %s is too new. Maximum supported API version is %s", ver, api)
		return
	}
	switch {
	case path == "/version" && r.Method == http.MethodGet:
		s.writeJSON(w, 200, map[string]any{"Version": "29.9.3", "ApiVersion": api, "MinAPIVersion": "1.40", "Os": "linux", "Arch": cmp.Or(s.Arch, "amd64"), "KernelVersion": "6.0"})
	case path == "/info" && r.Method == http.MethodGet:
		s.info(w)
	case strings.HasPrefix(path, "/containers/"):
		s.containers(w, r, strings.TrimPrefix(path, "/containers/"))
	case strings.HasPrefix(path, "/exec/"):
		s.execAPI(w, r, strings.TrimPrefix(path, "/exec/"))
	case strings.HasPrefix(path, "/images/"):
		s.images(w, r, strings.TrimPrefix(path, "/images/"))
	case strings.HasPrefix(path, "/networks"):
		s.networks(w, r, strings.Trim(strings.TrimPrefix(path, "/networks"), "/"))
	case strings.HasPrefix(path, "/volumes"):
		s.volumes(w, r, strings.Trim(strings.TrimPrefix(path, "/volumes"), "/"))
	case path == "/events" && r.Method == http.MethodGet:
		s.eventsAPI(w, r)
	case path == "/system/df" && r.Method == http.MethodGet:
		s.df(w)
	case path == "/build/prune" && r.Method == http.MethodPost:
		s.writeJSON(w, 200, map[string]any{"CachesDeleted": []string{"bc1"}, "SpaceReclaimed": 2048})
	default:
		s.fail(w, http.StatusNotFound, "page not found: %s %s", r.Method, path)
	}
}

func versionGreater(a, b string) bool {
	ap, bp := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < len(ap) && i < len(bp); i++ {
		x, _ := strconv.Atoi(ap[i])
		y, _ := strconv.Atoi(bp[i])
		if x != y {
			return x > y
		}
	}
	return false
}

func (s *Server) info(w http.ResponseWriter) {
	s.mu.Lock()
	defer s.mu.Unlock()
	running := 0
	for _, c := range s.ctrs {
		if c.status == "running" {
			running++
		}
	}
	s.writeJSON(w, 200, map[string]any{
		"ID": "FAKE", "ServerVersion": "29.9.3", "Driver": "overlayfs", "DockerRootDir": "/var/lib/docker",
		"CgroupDriver": "systemd", "CgroupVersion": "2", "LiveRestoreEnabled": true, "NCPU": 4, "MemTotal": 8 << 30,
		"Containers": len(s.ctrs), "ContainersRunning": running, "Images": len(s.imgs),
		"OperatingSystem": "Fake Linux", "KernelVersion": "6.0", "LoggingDriver": "local",
		"Swarm": map[string]any{"LocalNodeState": "inactive"},
	})
}

func (s *Server) df(w http.ResponseWriter) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var images []map[string]any
	var layers int64
	for _, i := range s.imgs {
		layers += i.size
		images = append(images, map[string]any{"Id": i.id, "RepoTags": i.tags, "Size": i.size, "SharedSize": 0, "Containers": 0})
	}
	var vols []map[string]any
	for _, v := range s.vols {
		vols = append(vols, map[string]any{"Name": v.name, "UsageData": map[string]any{"Size": 1024, "RefCount": 0}})
	}
	s.writeJSON(w, 200, map[string]any{"LayersSize": layers, "Images": images, "Containers": []any{}, "Volumes": vols,
		"BuildCache": []map[string]any{{"ID": "bc1", "Type": "regular", "Size": 2048, "InUse": false}}})
}

// ---- filters ----

func parseFilters(r *http.Request) map[string][]string {
	out := map[string][]string{}
	raw := r.URL.Query().Get("filters")
	if raw == "" {
		return out
	}
	// The API has two encodings: {"label":["a=b"]} and {"label":{"a=b":true}}.
	var m map[string]json.RawMessage
	if json.Unmarshal([]byte(raw), &m) != nil {
		return out
	}
	for k, v := range m {
		var l []string
		if json.Unmarshal(v, &l) == nil {
			out[k] = l
			continue
		}
		var mm map[string]bool
		if json.Unmarshal(v, &mm) == nil {
			for kk, on := range mm {
				if on {
					out[k] = append(out[k], kk)
				}
			}
		}
	}
	return out
}

func labelsMatch(labels map[string]string, want []string) bool {
	for _, w := range want {
		k, v, hasV := strings.Cut(w, "=")
		got, ok := labels[k]
		if !ok || (hasV && got != v) {
			return false
		}
	}
	return true
}

// ---- containers ----

func (s *Server) find(id string) *ctr {
	if c, ok := s.ctrs[id]; ok {
		return c
	}
	for _, c := range s.ctrs {
		if c.name == strings.TrimPrefix(id, "/") || (len(id) >= 4 && strings.HasPrefix(c.id, id)) {
			return c
		}
	}
	return nil
}

func (s *Server) emit(typ, action, id string, attrs map[string]string) {
	s.events = append(s.events, event{typ: typ, action: action, id: id, attrs: attrs, at: time.Now()})
	close(s.evCh)
	s.evCh = make(chan struct{})
}

func (s *Server) ctrAttrs(c *ctr) map[string]string {
	a := map[string]string{"name": c.name, "image": c.image}
	for k, v := range c.labels {
		a[k] = v
	}
	return a
}

func (s *Server) containers(w http.ResponseWriter, r *http.Request, rest string) {
	switch {
	case rest == "create" && r.Method == http.MethodPost:
		s.createContainer(w, r)
		return
	case rest == "json" && r.Method == http.MethodGet:
		s.listContainers(w, r)
		return
	}
	idPart, action, _ := strings.Cut(rest, "/")
	s.mu.Lock()
	c := s.find(idPart)
	if c == nil {
		s.mu.Unlock()
		s.fail(w, http.StatusNotFound, "No such container: %s", idPart)
		return
	}
	switch {
	case action == "json" && r.Method == http.MethodGet:
		out := s.inspect(c)
		s.mu.Unlock()
		s.writeJSON(w, 200, out)
	case action == "start" && r.Method == http.MethodPost:
		code := s.start(c)
		s.mu.Unlock()
		w.WriteHeader(code)
	case action == "stop" && r.Method == http.MethodPost:
		if c.status != "running" {
			s.mu.Unlock()
			w.WriteHeader(http.StatusNotModified)
			return
		}
		s.stop(c, 143, "stop")
		s.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	case action == "restart" && r.Method == http.MethodPost:
		if c.status == "running" {
			s.stop(c, 143, "stop")
		}
		s.start(c)
		s.emit("container", "restart", c.id, s.ctrAttrs(c))
		s.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	case action == "kill" && r.Method == http.MethodPost:
		if c.status != "running" {
			s.mu.Unlock()
			s.fail(w, http.StatusConflict, "Container %s is not running", c.id)
			return
		}
		s.emit("container", "kill", c.id, s.ctrAttrs(c))
		if sig := strings.ToUpper(strings.TrimPrefix(strings.ToUpper(r.URL.Query().Get("signal")), "SIG")); sig == "HUP" || sig == "USR1" || sig == "USR2" {
			// A reload signal: the process keeps running (the call stays in Calls() for tests).
			s.mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
			return
		}
		s.stop(c, 137, "die")
		s.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	case action == "" && r.Method == http.MethodDelete:
		force := r.URL.Query().Get("force") == "1" || r.URL.Query().Get("force") == "true"
		if c.status == "running" && !force {
			s.mu.Unlock()
			s.fail(w, http.StatusConflict, "cannot remove container %q: container is running: stop the container before removing or force remove", c.name)
			return
		}
		if c.status == "running" {
			s.stop(c, 137, "die")
		}
		for _, n := range s.nets {
			delete(n.members, c.id)
		}
		delete(s.ctrs, c.id)
		s.emit("container", "destroy", c.id, s.ctrAttrs(c))
		s.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	case action == "wait" && r.Method == http.MethodPost:
		done := c.done
		running := c.status == "running"
		s.mu.Unlock()
		if running {
			select {
			case <-done:
			case <-r.Context().Done():
				return
			}
		}
		s.mu.Lock()
		code := c.exit
		s.mu.Unlock()
		s.writeJSON(w, 200, map[string]any{"StatusCode": code})
	case action == "update" && r.Method == http.MethodPost:
		var b struct {
			Memory        int64
			NanoCpus      int64
			PidsLimit     *int64
			RestartPolicy struct{ Name string }
		}
		_ = json.NewDecoder(r.Body).Decode(&b)
		if b.Memory > 0 {
			c.memory = b.Memory
		}
		if b.NanoCpus > 0 {
			c.nanoCPUs = b.NanoCpus
		}
		if b.PidsLimit != nil {
			c.pidsLimit = b.PidsLimit
		}
		if b.RestartPolicy.Name != "" {
			c.restart = b.RestartPolicy.Name
		}
		s.mu.Unlock()
		s.writeJSON(w, 200, map[string]any{"Warnings": []string{}})
	case action == "rename" && r.Method == http.MethodPost:
		nn := r.URL.Query().Get("name")
		if o := s.find(nn); o != nil && o != c {
			s.mu.Unlock()
			s.fail(w, http.StatusConflict, "Conflict. The container name %q is already in use", "/"+nn)
			return
		}
		c.name = nn
		s.emit("container", "rename", c.id, s.ctrAttrs(c))
		s.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	case action == "logs" && r.Method == http.MethodGet:
		s.mu.Unlock()
		s.logs(w, r, c)
	case action == "stats" && r.Method == http.MethodGet:
		out := s.stats(c)
		s.mu.Unlock()
		s.writeJSON(w, 200, out)
	case action == "exec" && r.Method == http.MethodPost:
		s.createExec(w, r, c)
	default:
		s.mu.Unlock()
		s.fail(w, http.StatusNotFound, "page not found: %s /containers/%s", r.Method, rest)
	}
}

func (s *Server) createContainer(w http.ResponseWriter, r *http.Request) {
	var body map[string]any
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		s.fail(w, http.StatusBadRequest, "invalid body: %v", err)
		return
	}
	name := r.URL.Query().Get("name")
	s.mu.Lock()
	defer s.mu.Unlock()
	image, _ := body["Image"].(string)
	im := s.lookupImage(image)
	if im == nil {
		s.fail(w, http.StatusNotFound, "No such image: %s", image)
		return
	}
	if name != "" && s.find(name) != nil {
		s.fail(w, http.StatusConflict, "Conflict. The container name %q is already in use by container", "/"+name)
		return
	}
	hc, _ := body["HostConfig"].(map[string]any)
	// A mapping without a matching ExposedPorts entry is silently dropped by the real daemon's
	// CLI-side validation in some versions: the fake is strict so the client cannot regress.
	if pb, ok := hc["PortBindings"].(map[string]any); ok {
		exp, _ := body["ExposedPorts"].(map[string]any)
		for k := range pb {
			if _, ok := exp[k]; !ok {
				s.fail(w, http.StatusBadRequest, "port binding %s has no matching ExposedPorts entry", k)
				return
			}
		}
	}
	if ms, ok := hc["Mounts"].([]any); ok {
		for _, m := range ms {
			mm, _ := m.(map[string]any)
			if mm["Type"] == "bind" {
				src, _ := mm["Source"].(string)
				if _, err := os.Stat(src); err != nil {
					s.fail(w, http.StatusBadRequest, "invalid mount config for type \"bind\": bind source path does not exist: %s", src)
					return
				}
			}
		}
	}
	c := &ctr{
		id: randID(), name: name, image: image, imageID: im.id, body: body, status: "created",
		nets: map[string]*endpoint{}, done: make(chan struct{}), created: time.Now(),
		labels: map[string]string{},
	}
	if c.name == "" {
		c.name = "fake_" + c.id[:8]
	}
	if l, ok := body["Labels"].(map[string]any); ok {
		for k, v := range l {
			c.labels[k], _ = v.(string)
		}
	}
	for k, v := range im.spec.Labels {
		if _, ok := c.labels[k]; !ok {
			c.labels[k] = v
		}
	}
	for _, e := range anyStrings(body["Env"]) {
		c.env = append(c.env, e)
	}
	c.cmd = effectiveCmd(im.spec, body)
	if v, ok := hc["Memory"].(float64); ok {
		c.memory = int64(v)
	}
	if v, ok := hc["NanoCpus"].(float64); ok {
		c.nanoCPUs = int64(v)
	}
	if v, ok := hc["PidsLimit"].(float64); ok {
		p := int64(v)
		c.pidsLimit = &p
	}
	if rp, ok := hc["RestartPolicy"].(map[string]any); ok {
		c.restart, _ = rp["Name"].(string)
	}
	netName, _ := hc["NetworkMode"].(string)
	if netName == "" || netName == "default" {
		netName = "bridge"
	}
	warnings := append([]string{}, s.CreateWarnings...)
	if netName != "none" {
		n := s.nets[netName]
		if n == nil {
			delete(s.ctrs, c.id)
			s.fail(w, http.StatusNotFound, "network %s not found", netName)
			return
		}
		var aliases []string
		if nc, ok := body["NetworkingConfig"].(map[string]any); ok {
			if ec, ok := nc["EndpointsConfig"].(map[string]any); ok {
				if e, ok := ec[netName].(map[string]any); ok {
					aliases = anyStrings(e["Aliases"])
				}
			}
		}
		s.attach(c, n, aliases)
	}
	s.ctrs[c.id] = c
	s.emit("container", "create", c.id, s.ctrAttrs(c))
	s.writeJSON(w, http.StatusCreated, map[string]any{"Id": c.id, "Warnings": warnings})
}

func anyStrings(v any) []string {
	l, _ := v.([]any)
	var out []string
	for _, x := range l {
		if s, ok := x.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func effectiveCmd(spec ImageSpec, body map[string]any) []string {
	cmd := spec.Cmd
	if c, ok := body["Cmd"]; ok && c != nil {
		cmd = anyStrings(c)
	}
	ep := spec.Entrypoint
	if e, ok := body["Entrypoint"]; ok {
		ep = anyStrings(e)
	}
	return append(append([]string(nil), ep...), cmd...)
}

func (s *Server) attach(c *ctr, n *netw, aliases []string) {
	ip := fmt.Sprintf("%s.%d", strings.TrimSuffix(n.gw, ".1"), 2+len(n.members))
	n.members[c.id] = ip
	c.nets[n.name] = &endpoint{ip: ip, gw: n.gw, aliases: aliases, netID: n.id}
}

// hubShort drops the docker.io spelling, which the real daemon treats as the same reference.
func hubShort(ref string) string {
	return strings.TrimPrefix(strings.TrimPrefix(ref, "docker.io/"), "library/")
}

func (s *Server) lookupImage(ref string) *img {
	if i, ok := s.imgs[ref]; ok {
		return i
	}
	if i, ok := s.imgs["sha256:"+strings.TrimPrefix(ref, "sha256:")]; ok {
		return i
	}
	ref = canonical(ref)
	for _, i := range s.imgs {
		for _, t := range i.tags {
			if t == ref || hubShort(t) == hubShort(ref) {
				return i
			}
		}
	}
	for id, i := range s.imgs { // short ID
		if len(ref) >= 6 && strings.HasPrefix(strings.TrimPrefix(id, "sha256:"), strings.TrimSuffix(ref, ":latest")) {
			return i
		}
	}
	return nil
}

func (s *Server) stateJSON(c *ctr) map[string]any {
	st := map[string]any{
		"Status": c.status, "Running": c.status == "running", "Paused": false, "Restarting": false,
		"OOMKilled": false, "Dead": false, "Pid": c.pid, "ExitCode": c.exit, "Error": "",
		"StartedAt": "0001-01-01T00:00:00Z", "FinishedAt": "0001-01-01T00:00:00Z",
	}
	if !c.started.IsZero() {
		st["StartedAt"] = c.started.UTC().Format(time.RFC3339Nano)
	}
	if !c.finished.IsZero() {
		st["FinishedAt"] = c.finished.UTC().Format(time.RFC3339Nano)
	}
	if hc := s.imgSpec(c).Healthcheck; (len(hc) > 0 || c.health != "") && c.status == "running" {
		status := "healthy"
		if c.health != "" {
			status = c.health
		}
		st["Health"] = map[string]any{"Status": status, "FailingStreak": 0, "Log": []any{}}
	}
	return st
}

func (s *Server) portsOf(c *ctr) map[string]any {
	out := map[string]any{}
	hc, _ := c.body["HostConfig"].(map[string]any)
	if pb, ok := hc["PortBindings"].(map[string]any); ok && c.status == "running" {
		for k, v := range pb {
			out[k] = v
		}
	}
	return out
}

func (s *Server) inspect(c *ctr) map[string]any {
	nets := map[string]any{}
	for name, e := range c.nets {
		nets[name] = map[string]any{"IPAddress": e.ip, "Gateway": e.gw, "Aliases": e.aliases, "NetworkID": e.netID}
	}
	hc, _ := c.body["HostConfig"].(map[string]any)
	pb := hc["PortBindings"]
	if pb == nil {
		pb = map[string]any{}
	}
	netMode, _ := hc["NetworkMode"].(string)
	if netMode == "" {
		netMode = "default"
	}
	user, _ := c.body["User"].(string)
	if user == "" {
		user = s.imgSpec(c).User
	}
	labels := map[string]string{}
	for k, v := range c.labels {
		labels[k] = v
	}
	return map[string]any{
		"Id": c.id, "Name": "/" + c.name, "Image": c.imageID, "Created": c.created.UTC().Format(time.RFC3339Nano),
		"RestartCount": c.restarts, "State": s.stateJSON(c),
		"Config": map[string]any{"Image": c.image, "User": user, "Tty": false, "Labels": labels, "Env": c.env, "Cmd": c.cmd},
		"HostConfig": map[string]any{
			"Memory": c.memory, "NanoCpus": c.nanoCPUs, "NetworkMode": netMode,
			"RestartPolicy": map[string]any{"Name": c.restart}, "PortBindings": pb,
		},
		"NetworkSettings": map[string]any{"Networks": nets, "Ports": s.portsOf(c)},
	}
}

func (s *Server) listContainers(w http.ResponseWriter, r *http.Request) {
	all := r.URL.Query().Get("all") == "1" || r.URL.Query().Get("all") == "true"
	f := parseFilters(r)
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []map[string]any{}
	ids := make([]string, 0, len(s.ctrs))
	for id := range s.ctrs {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		c := s.ctrs[id]
		if !all && c.status != "running" {
			continue
		}
		if st := f["status"]; len(st) > 0 && !contains(st, c.status) {
			continue
		}
		if !labelsMatch(c.labels, f["label"]) {
			continue
		}
		if nm := f["name"]; len(nm) > 0 && !anyContains(c.name, nm) {
			continue
		}
		var ports []map[string]any
		hc, _ := c.body["HostConfig"].(map[string]any)
		if pbm, ok := hc["PortBindings"].(map[string]any); ok && c.status == "running" {
			for k, v := range pbm {
				portNum, proto, _ := strings.Cut(k, "/")
				pn, _ := strconv.Atoi(portNum)
				for _, b := range v.([]any) {
					bm := b.(map[string]any)
					pub, _ := strconv.Atoi(fmt.Sprint(bm["HostPort"]))
					ports = append(ports, map[string]any{"IP": bm["HostIp"], "PrivatePort": pn, "PublicPort": pub, "Type": proto})
				}
			}
		}
		nets := map[string]any{}
		for name, e := range c.nets {
			nets[name] = map[string]any{"IPAddress": e.ip, "Gateway": e.gw, "NetworkID": e.netID}
		}
		out = append(out, map[string]any{
			"Id": c.id, "Names": []string{"/" + c.name}, "Image": c.image, "ImageID": c.imageID,
			"Command": strings.Join(c.cmd, " "), "Created": c.created.Unix(), "State": c.status,
			"Status": humanStatus(c), "Labels": c.labels, "Ports": ports,
			"NetworkSettings": map[string]any{"Networks": nets}, "Mounts": []any{},
		})
	}
	s.writeJSON(w, 200, out)
}

// humanStatus is the Status text of a list row, in the daemon's shape ("Up 3 minutes",
// "Exited (143) 2 minutes ago").
func humanStatus(c *ctr) string {
	switch c.status {
	case "running":
		return "Up a few seconds"
	case "exited":
		return fmt.Sprintf("Exited (%d) a few seconds ago", c.exit)
	}
	return strings.ToUpper(c.status[:1]) + c.status[1:]
}

func contains(l []string, v string) bool {
	for _, x := range l {
		if x == v {
			return true
		}
	}
	return false
}

func anyContains(v string, subs []string) bool {
	for _, s := range subs {
		if strings.Contains(v, s) {
			return true
		}
	}
	return false
}

// start must hold s.mu. It returns the HTTP status.
func (s *Server) start(c *ctr) int {
	if c.status == "running" {
		return http.StatusNotModified
	}
	c.done = make(chan struct{})
	c.status, c.exit = "running", 0
	c.started, c.finished = time.Now(), time.Time{}
	c.pid = 2_000_000_000 + len(s.ctrs) // never a real process: Kill on it is harmless
	s.emit("container", "start", c.id, s.ctrAttrs(c))
	out, errOut, code, sleeps := interpret(c.cmd, "", c.env, nil)
	if len(c.cmd) == 3 && c.cmd[0] == "id" {
		// `id -u NAME` / `id -g NAME`, used to resolve the numeric owner of an image user.
		out, errOut, code, sleeps = "", "", 0, false
		if ids, ok := s.Users[c.cmd[2]]; ok && c.cmd[1] == "-u" {
			out = strconv.Itoa(ids[0]) + "\n"
		} else if ok && c.cmd[1] == "-g" {
			out = strconv.Itoa(ids[1]) + "\n"
		} else {
			errOut, code = "id: '"+c.cmd[2]+"': no such user\n", 1
		}
	}
	now := time.Now()
	for _, l := range splitLines(out) {
		c.logs = append(c.logs, logEntry{1, now, l})
	}
	for _, l := range splitLines(errOut) {
		c.logs = append(c.logs, logEntry{2, now, l})
	}
	if !sleeps {
		s.stop(c, code, "die")
	}
	return http.StatusNoContent
}

// stop must hold s.mu.
func (s *Server) stop(c *ctr, code int, action string) {
	if c.status != "running" {
		return
	}
	c.status, c.exit, c.finished, c.pid = "exited", code, time.Now(), 0
	close(c.done)
	attrs := s.ctrAttrs(c)
	attrs["exitCode"] = strconv.Itoa(code)
	s.emit("container", "die", c.id, attrs)
	if action == "stop" {
		s.emit("container", "stop", c.id, s.ctrAttrs(c))
	}
}

func splitLines(s string) []string {
	s = strings.TrimSuffix(s, "\n")
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}

// ---- the script interpreter ----

// interpret runs what a container or exec would run. It returns stdout, stderr, the exit code and
// whether the process keeps running (sleep, or a daemon-like command).
func interpret(cmd []string, stdin string, env, execEnv []string) (stdout, stderr string, code int, sleeps bool) {
	if len(cmd) == 0 {
		return "", "", 0, true
	}
	switch cmd[0] {
	case "sh", "bash", "/bin/sh", "/bin/bash":
		if len(cmd) >= 3 && cmd[1] == "-c" {
			return script(cmd[2], stdin, env, execEnv)
		}
		return "", "", 0, true
	case "echo":
		return strings.Join(cmd[1:], " ") + "\n", "", 0, false
	case "cat":
		return stdin, "", 0, false
	case "printenv":
		if len(cmd) > 1 {
			if v, ok := lookupEnv(cmd[1], execEnv, env); ok {
				return v + "\n", "", 0, false
			}
			return "", "", 1, false
		}
		return strings.Join(append(append([]string(nil), env...), execEnv...), "\n") + "\n", "", 0, false
	case "sleep":
		return "", "", 0, true
	case "true":
		return "", "", 0, false
	case "false":
		return "", "", 1, false
	}
	// Anything else (nginx, redis-server, an app) is a long-running service.
	return "", "", 0, true
}

func lookupEnv(name string, lists ...[]string) (string, bool) {
	for _, l := range lists {
		for _, e := range l {
			if k, v, ok := strings.Cut(e, "="); ok && k == name {
				return v, true
			}
		}
	}
	return "", false
}

func script(src, stdin string, env, execEnv []string) (stdout, stderr string, code int, sleeps bool) {
	var o, e strings.Builder
	for _, stmt := range strings.Split(src, ";") {
		f := strings.Fields(stmt)
		if len(f) == 0 {
			continue
		}
		switch f[0] {
		case "echo":
			toErr := false
			args := f[1:]
			if n := len(args); n >= 1 && (args[n-1] == "2" || strings.HasSuffix(args[n-1], ">&2")) {
				toErr = true
				if args[n-1] == "2" && n >= 2 && strings.HasSuffix(args[n-2], ">&") {
					args = args[:n-2]
				} else {
					args = args[:n-1]
				}
				if n := len(args); n >= 1 && (args[n-1] == ">&2" || args[n-1] == "1>&2") {
					args = args[:n-1]
				}
			}
			text := strings.Trim(strings.Join(args, " "), `"'`)
			if toErr {
				e.WriteString(text + "\n")
			} else {
				o.WriteString(text + "\n")
			}
		case "exit":
			c := 0
			if len(f) > 1 {
				c, _ = strconv.Atoi(f[1])
			}
			return o.String(), e.String(), c, false
		case "sleep":
			return o.String(), e.String(), 0, true
		case "cat":
			o.WriteString(stdin)
		case "printenv":
			if len(f) > 1 {
				if v, ok := lookupEnv(f[1], execEnv, env); ok {
					o.WriteString(v + "\n")
				}
			}
		}
	}
	return o.String(), e.String(), 0, false
}

// ---- logs ----

func (s *Server) logs(w http.ResponseWriter, r *http.Request, c *ctr) {
	q := r.URL.Query()
	ts := q.Get("timestamps") == "1" || q.Get("timestamps") == "true"
	follow := q.Get("follow") == "1" || q.Get("follow") == "true"
	wantOut := q.Get("stdout") == "1" || q.Get("stdout") == "true"
	wantErr := q.Get("stderr") == "1" || q.Get("stderr") == "true"
	w.Header().Set("Content-Type", "application/vnd.docker.multiplexed-stream")
	w.WriteHeader(http.StatusOK)
	flush := func() {
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
	}
	sent := 0
	first := true
	for {
		s.mu.Lock()
		entries := append([]logEntry(nil), c.logs...)
		running := c.status == "running"
		s.mu.Unlock()
		batch := entries[sent:]
		if first {
			if t := q.Get("tail"); t != "" && t != "all" {
				n, _ := strconv.Atoi(t)
				if n < len(batch) {
					batch = batch[len(batch)-n:]
				}
			}
			first = false
		}
		for _, e := range batch {
			if (e.stream == 1 && !wantOut) || (e.stream == 2 && !wantErr) {
				continue
			}
			writeFrames(w, e, ts)
		}
		sent = len(entries)
		flush()
		if !follow || !running {
			return
		}
		select {
		case <-r.Context().Done():
			return
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// writeFrames emits one entry as the daemon does: a long line is split into 16 KiB messages, each
// its own frame with its own timestamp, and only the last one ends in a newline.
func writeFrames(w io.Writer, e logEntry, ts bool) {
	const chunk = 16 << 10
	text := e.text
	for {
		part := text
		last := true
		if len(part) > chunk {
			part, last = text[:chunk], false
		}
		var payload []byte
		if ts {
			payload = append(payload, e.ts.UTC().Format("2006-01-02T15:04:05.000000000Z")+" "...)
		}
		payload = append(payload, part...)
		if last {
			payload = append(payload, '\n')
		}
		frame(w, e.stream, payload)
		if last {
			return
		}
		text = text[chunk:]
	}
}

func frame(w io.Writer, stream byte, payload []byte) {
	var h [8]byte
	h[0] = stream
	binary.BigEndian.PutUint32(h[4:], uint32(len(payload)))
	_, _ = w.Write(h[:])
	_, _ = w.Write(payload)
}

// ---- stats ----

func (s *Server) stats(c *ctr) map[string]any {
	n := uint64(len(c.logs)+1) * 1_000_000
	lim := uint64(8 << 30)
	if c.memory > 0 {
		lim = uint64(c.memory)
	}
	return map[string]any{
		"read":      time.Now().UTC().Format(time.RFC3339Nano),
		"cpu_stats": map[string]any{"cpu_usage": map[string]any{"total_usage": n}},
		"memory_stats": map[string]any{"usage": uint64(10 << 20), "limit": lim,
			"stats": map[string]any{"inactive_file": uint64(2 << 20)}},
		"pids_stats": map[string]any{"current": 3},
		"networks":   map[string]any{"eth0": map[string]any{"rx_bytes": 100, "tx_bytes": 200}},
	}
}

// ---- exec ----

func (s *Server) createExec(w http.ResponseWriter, r *http.Request, c *ctr) {
	if c.status != "running" {
		s.mu.Unlock()
		s.fail(w, http.StatusConflict, "container %s is not running", c.id)
		return
	}
	var b struct {
		Cmd         []string
		Env         []string
		AttachStdin bool
	}
	_ = json.NewDecoder(r.Body).Decode(&b)
	e := &exe{id: randID(), ctr: c.id, cmd: b.Cmd, env: b.Env, stdin: b.AttachStdin}
	s.execs[e.id] = e
	s.mu.Unlock()
	s.writeJSON(w, http.StatusCreated, map[string]any{"Id": e.id})
}

func (s *Server) execAPI(w http.ResponseWriter, r *http.Request, rest string) {
	id, action, _ := strings.Cut(rest, "/")
	s.mu.Lock()
	e := s.execs[id]
	if e == nil {
		s.mu.Unlock()
		s.fail(w, http.StatusNotFound, "No such exec instance: %s", id)
		return
	}
	switch {
	case action == "json" && r.Method == http.MethodGet:
		out := map[string]any{"ID": e.id, "Running": e.running, "ExitCode": nil, "Pid": e.pid, "ContainerID": e.ctr}
		if e.exit != nil {
			out["ExitCode"] = *e.exit
		}
		s.mu.Unlock()
		s.writeJSON(w, 200, out)
	case action == "start" && r.Method == http.MethodPost:
		s.mu.Unlock()
		s.startExec(w, r, e)
	default:
		s.mu.Unlock()
		s.fail(w, http.StatusNotFound, "page not found")
	}
}

func (s *Server) startExec(w http.ResponseWriter, r *http.Request, e *exe) {
	stdin := ""
	var conn net.Conn
	var buf io.ReadWriter
	if r.Header.Get("Upgrade") != "" {
		hj, ok := w.(http.Hijacker)
		if !ok {
			s.fail(w, 500, "no hijack")
			return
		}
		c, rw, err := hj.Hijack()
		if err != nil {
			return
		}
		conn, buf = c, rw
		defer conn.Close()
		io.WriteString(conn, "HTTP/1.1 101 UPGRADED\r\nContent-Type: application/vnd.docker.raw-stream\r\nConnection: Upgrade\r\nUpgrade: tcp\r\n\r\n")
		_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
		b, _ := io.ReadAll(buf)
		stdin = string(b)
	}
	s.mu.Lock()
	c := s.ctrs[e.ctr]
	var env []string
	if c != nil {
		env = c.env
	}
	name := ""
	if c != nil {
		name = c.name
	}
	hook := s.ExecHook
	s.mu.Unlock()

	var out, errOut string
	var code int
	sleeps := false
	handled := false
	if hook != nil {
		out, errOut, code, handled = hook(name, e.cmd, stdin)
	}
	if !handled {
		out, errOut, code, sleeps = interpret(e.cmd, stdin, env, e.env)
	}

	var dst io.Writer = w
	if conn != nil {
		dst = conn
	} else {
		w.Header().Set("Content-Type", "application/vnd.docker.multiplexed-stream")
		w.WriteHeader(http.StatusOK)
	}
	s.mu.Lock()
	e.running = true
	e.pid = 2_100_000_000 + len(s.execs)
	s.mu.Unlock()
	if out != "" {
		frame(dst, 1, []byte(out))
	}
	if errOut != "" {
		frame(dst, 2, []byte(errOut))
	}
	if f, ok := w.(http.Flusher); ok && conn == nil {
		f.Flush()
	}
	if sleeps {
		// The process keeps running until the panel kills it by PID (which does nothing here):
		// the stream stays open until the client goes away.
		if conn != nil {
			_ = conn.SetReadDeadline(time.Time{})
			_, _ = io.Copy(io.Discard, conn)
		} else {
			<-r.Context().Done()
		}
		return
	}
	s.mu.Lock()
	e.running = false
	e.exit = &code
	s.mu.Unlock()
}

// ---- images ----

func (s *Server) images(w http.ResponseWriter, r *http.Request, rest string) {
	switch {
	case rest == "create" && r.Method == http.MethodPost:
		s.pull(w, r)
	case rest == "load" && r.Method == http.MethodPost:
		s.loadImage(w, r)
	case rest == "json" && r.Method == http.MethodGet:
		s.listImages(w, r)
	case strings.HasSuffix(rest, "/get") && r.Method == http.MethodGet:
		s.getImage(w, r, strings.TrimSuffix(rest, "/get"))
	case strings.HasSuffix(rest, "/json") && r.Method == http.MethodGet:
		name := strings.TrimSuffix(rest, "/json")
		s.mu.Lock()
		i := s.lookupImage(name)
		s.mu.Unlock()
		if i == nil {
			s.fail(w, http.StatusNotFound, "No such image: %s", name)
			return
		}
		s.writeJSON(w, 200, s.imageJSON(i))
	case strings.HasSuffix(rest, "/tag") && r.Method == http.MethodPost:
		name := strings.TrimSuffix(rest, "/tag")
		s.mu.Lock()
		i := s.lookupImage(name)
		if i == nil {
			s.mu.Unlock()
			s.fail(w, http.StatusNotFound, "No such image: %s", name)
			return
		}
		tag := r.URL.Query().Get("repo") + ":" + r.URL.Query().Get("tag")
		if r.URL.Query().Get("tag") == "" {
			tag = r.URL.Query().Get("repo") + ":latest"
		}
		for _, o := range s.imgs { // a tag points at one image
			o.tags = removeStr(o.tags, tag)
		}
		i.tags = append(i.tags, tag)
		s.mu.Unlock()
		w.WriteHeader(http.StatusCreated)
	case r.Method == http.MethodDelete:
		s.removeImage(w, r, rest)
	default:
		s.fail(w, http.StatusNotFound, "page not found: %s /images/%s", r.Method, rest)
	}
}

func removeStr(l []string, v string) []string {
	var out []string
	for _, x := range l {
		if x != v {
			out = append(out, x)
		}
	}
	return out
}

func (s *Server) imageJSON(i *img) map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	cfg := map[string]any{"User": i.spec.User, "Cmd": i.spec.Cmd, "Entrypoint": i.spec.Entrypoint, "Labels": i.spec.Labels}
	if len(i.spec.ExposedPorts) > 0 {
		m := map[string]any{}
		for _, p := range i.spec.ExposedPorts {
			m[p] = map[string]any{}
		}
		cfg["ExposedPorts"] = m
	}
	if len(i.spec.Volumes) > 0 {
		m := map[string]any{}
		for _, p := range i.spec.Volumes {
			m[p] = map[string]any{}
		}
		cfg["Volumes"] = m
	}
	if len(i.spec.Healthcheck) > 0 {
		cfg["Healthcheck"] = map[string]any{"Test": i.spec.Healthcheck}
	}
	return map[string]any{"Id": i.id, "RepoTags": i.tags, "RepoDigests": []string{}, "Size": i.size,
		"Architecture": cmp.Or(i.spec.Arch, s.Arch, "amd64"), "Os": "linux",
		"Created": i.built.UTC().Format(time.RFC3339Nano), "Config": cfg}
}

type fakeManifestItem struct {
	Config   string   `json:"Config"`
	RepoTags []string `json:"RepoTags"`
	Layers   []string `json:"Layers"`
}

type fakeImageConfigFile struct {
	ID   string    `json:"id"`
	Arch string    `json:"architecture"`
	Spec ImageSpec `json:"spec"`
	Size int64     `json:"size"`
}

// getImage serves GET /images/{name}/get as a valid docker-save tar stream.
func (s *Server) getImage(w http.ResponseWriter, _ *http.Request, name string) {
	s.mu.Lock()
	i := s.lookupImage(name)
	var copyImg img
	arch := cmp.Or(s.Arch, "amd64")
	if i != nil {
		copyImg = *i
		copyImg.tags = append([]string(nil), i.tags...)
		if copyImg.spec.Arch == "" {
			copyImg.spec.Arch = arch
		}
	}
	s.mu.Unlock()
	if i == nil {
		s.fail(w, http.StatusNotFound, "No such image: %s", name)
		return
	}
	cfgName := strings.TrimPrefix(copyImg.id, "sha256:") + ".json"
	cfgBytes, _ := json.Marshal(fakeImageConfigFile{ID: copyImg.id, Arch: copyImg.spec.Arch, Spec: copyImg.spec, Size: copyImg.size})
	tags := copyImg.tags
	if c := canonical(name); strings.Contains(name, ":") {
		for _, t := range copyImg.tags {
			if t == c {
				tags = []string{t}
				break
			}
		}
	}
	manBytes, _ := json.Marshal([]fakeManifestItem{{Config: cfgName, RepoTags: tags, Layers: []string{"layer.tar"}}})
	layerBytes := []byte("fake-layer-data")

	w.Header().Set("Content-Type", "application/x-tar")
	w.WriteHeader(http.StatusOK)
	tw := tar.NewWriter(w)
	for _, entry := range []struct {
		name string
		data []byte
	}{
		{cfgName, cfgBytes},
		{"manifest.json", manBytes},
		{"layer.tar", layerBytes},
	} {
		_ = tw.WriteHeader(&tar.Header{Name: entry.name, Mode: 0o644, Size: int64(len(entry.data))})
		_, _ = tw.Write(entry.data)
	}
	_ = tw.Close()
}

// loadImage serves POST /images/load, parsing manifest.json from the tar stream and reporting
// malformed archives as in-band JSON errors like the real daemon.
func (s *Server) loadImage(w http.ResponseWriter, r *http.Request) {
	tr := tar.NewReader(r.Body)
	files := map[string][]byte{}
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error":       "invalid tar archive: " + err.Error(),
				"errorDetail": map[string]string{"message": "invalid tar archive: " + err.Error()},
			})
			return
		}
		if hdr.Typeflag == tar.TypeReg || hdr.Typeflag == tar.TypeRegA {
			if hdr.Name == "manifest.json" || strings.HasSuffix(hdr.Name, ".json") {
				b, rerr := io.ReadAll(io.LimitReader(tr, 4<<20))
				if rerr != nil {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusOK)
					_ = json.NewEncoder(w).Encode(map[string]any{
						"error":       "truncated tar entry: " + rerr.Error(),
						"errorDetail": map[string]string{"message": "truncated tar entry: " + rerr.Error()},
					})
					return
				}
				files[hdr.Name] = b
			} else {
				if _, rerr := io.Copy(io.Discard, tr); rerr != nil {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusOK)
					_ = json.NewEncoder(w).Encode(map[string]any{
						"error":       "truncated tar layer: " + rerr.Error(),
						"errorDetail": map[string]string{"message": "truncated tar layer: " + rerr.Error()},
					})
					return
				}
			}
		}
	}
	rawMan, ok := files["manifest.json"]
	if !ok {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"error":       "open manifest.json: no such file or directory",
			"errorDetail": map[string]string{"message": "open manifest.json: no such file or directory"},
		})
		return
	}
	var man []fakeManifestItem
	if err := json.Unmarshal(rawMan, &man); err != nil || len(man) == 0 {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"error":       "invalid manifest.json",
			"errorDetail": map[string]string{"message": "invalid manifest.json"},
		})
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	enc := json.NewEncoder(w)
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, m := range man {
		var cfg fakeImageConfigFile
		if rawCfg, ok := files[m.Config]; ok {
			_ = json.Unmarshal(rawCfg, &cfg)
		}
		id := cfg.ID
		if id == "" {
			sum := sha256.Sum256(append([]byte(m.Config), rawMan...))
			id = "sha256:" + hex.EncodeToString(sum[:])
		}
		if cfg.Spec.Arch == "" {
			cfg.Spec.Arch = cmp.Or(cfg.Arch, s.Arch, "amd64")
		}
		size := cfg.Size
		if size == 0 {
			size = 5 << 20
		}
		im := s.imgs[id]
		if im == nil {
			im = &img{id: id, spec: cfg.Spec, size: size, built: time.Now()}
			s.imgs[id] = im
		}
		for _, tag := range m.RepoTags {
			for _, o := range s.imgs {
				o.tags = removeStr(o.tags, tag)
			}
			im.tags = append(im.tags, tag)
			_ = enc.Encode(map[string]string{"stream": "Loaded image: " + tag + "\n"})
		}
		if len(m.RepoTags) == 0 {
			_ = enc.Encode(map[string]string{"stream": "Loaded image ID: " + id + "\n"})
		}
	}
}

func (s *Server) listImages(w http.ResponseWriter, r *http.Request) {
	f := parseFilters(r)
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []map[string]any{}
	for _, i := range s.imgs {
		if refs := f["reference"]; len(refs) > 0 {
			ok := false
			for _, t := range i.tags {
				for _, p := range refs {
					if m, _ := filepath.Match(p, t); m || strings.HasPrefix(t, strings.TrimSuffix(p, "*")) {
						ok = true
					}
				}
			}
			if !ok {
				continue
			}
		}
		if !labelsMatch(i.spec.Labels, f["label"]) {
			continue
		}
		// Like the real daemon: the listing does not count containers (-1 = not calculated).
		out = append(out, map[string]any{"Id": i.id, "RepoTags": i.tags, "RepoDigests": []string{}, "Created": i.built.Unix(),
			"Size": i.size, "Containers": -1, "Labels": i.spec.Labels})
	}
	s.writeJSON(w, 200, out)
}

func (s *Server) removeImage(w http.ResponseWriter, r *http.Request, name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.lookupImage(name)
	if i == nil {
		s.fail(w, http.StatusNotFound, "No such image: %s", name)
		return
	}
	force := r.URL.Query().Get("force") == "1" || r.URL.Query().Get("force") == "true"
	byID := name == i.id || strings.HasPrefix(i.id, "sha256:"+name)
	var res []map[string]string
	if !byID && len(i.tags) > 1 {
		t := canonical(name)
		i.tags = removeStr(i.tags, t)
		s.writeJSON(w, 200, []map[string]string{{"Untagged": t}})
		return
	}
	for _, c := range s.ctrs {
		if c.imageID == i.id && !force {
			s.fail(w, http.StatusConflict, "conflict: unable to delete %s (cannot be forced) - image is being used by container %s", name, c.id[:12])
			return
		}
	}
	for _, t := range i.tags {
		res = append(res, map[string]string{"Untagged": t})
	}
	res = append(res, map[string]string{"Deleted": i.id})
	delete(s.imgs, i.id)
	s.writeJSON(w, 200, res)
}

func (s *Server) pull(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	from, tag := q.Get("fromImage"), q.Get("tag")
	ref := from
	if strings.Contains(from, "@") {
		// digest reference: no tag parameter allowed
		if tag != "" {
			s.fail(w, http.StatusBadRequest, "tag and digest cannot both be set")
			return
		}
	} else {
		if tag == "" {
			tag = "latest"
		}
		ref = from + ":" + tag
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	enc := json.NewEncoder(w)
	s.mu.Lock()
	if strings.Contains(from, "ratelimited") {
		s.mu.Unlock()
		_ = enc.Encode(map[string]any{"errorDetail": map[string]string{"message": "toomanyrequests: You have reached your unauthenticated pull rate limit."}, "error": "toomanyrequests: You have reached your unauthenticated pull rate limit."})
		return
	}
	spec, ok := s.remote[ref]
	if !ok {
		// Allow the docker.io spelling of a registered short reference.
		for k, v := range s.remote {
			if "docker.io/library/"+k == ref || "docker.io/"+k == ref {
				spec, ok = v, true
			}
		}
	}
	if !ok {
		s.mu.Unlock()
		msg := fmt.Sprintf("pull access denied for %s, repository does not exist or may require 'docker login'", from)
		_ = enc.Encode(map[string]any{"errorDetail": map[string]string{"message": msg}, "error": msg})
		return
	}
	s.mu.Unlock()
	_ = enc.Encode(map[string]any{"status": "Pulling from " + from, "id": tag})
	for _, l := range []string{"aaaaaaaaaaaa", "bbbbbbbbbbbb"} {
		_ = enc.Encode(map[string]any{"status": "Pulling fs layer", "id": l, "progressDetail": map[string]any{}})
		_ = enc.Encode(map[string]any{"status": "Downloading", "id": l, "progressDetail": map[string]any{"current": 10, "total": 100}, "progress": "[=>]"})
		_ = enc.Encode(map[string]any{"status": "Pull complete", "id": l, "progressDetail": map[string]any{}})
	}
	s.mu.Lock()
	s.addImage(ref, spec)
	s.mu.Unlock()
	_ = enc.Encode(map[string]any{"status": "Digest: sha256:" + randID()})
	_ = enc.Encode(map[string]any{"status": "Status: Downloaded newer image for " + ref})
}

// ---- networks ----

func (s *Server) netJSON(n *netw) map[string]any {
	conts := map[string]any{}
	for id, ip := range n.members {
		name := ""
		if c := s.ctrs[id]; c != nil {
			name = c.name
		}
		conts[id] = map[string]any{"Name": name, "IPv4Address": ip + "/16"}
	}
	return map[string]any{"Id": n.id, "Name": n.name, "Driver": "bridge", "Internal": n.internal, "Labels": n.labels,
		"IPAM":       map[string]any{"Config": []map[string]string{{"Subnet": n.subnet, "Gateway": n.gw}}},
		"Containers": conts}
}

func (s *Server) findNet(name string) *netw {
	if n, ok := s.nets[name]; ok {
		return n
	}
	for _, n := range s.nets {
		if n.id == name || (len(name) >= 4 && strings.HasPrefix(n.id, name)) {
			return n
		}
	}
	return nil
}

func (s *Server) networks(w http.ResponseWriter, r *http.Request, rest string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case rest == "" && r.Method == http.MethodGet:
		f := parseFilters(r)
		out := []map[string]any{}
		for _, n := range s.nets {
			if labelsMatch(n.labels, f["label"]) {
				out = append(out, s.netJSON(n))
			}
		}
		s.writeJSON(w, 200, out)
	case rest == "create" && r.Method == http.MethodPost:
		var b struct {
			Name     string
			Internal bool
			Labels   map[string]string
			IPAM     struct {
				Config []struct{ Subnet, Gateway string }
			}
		}
		_ = json.NewDecoder(r.Body).Decode(&b)
		if _, dup := s.nets[b.Name]; dup {
			s.fail(w, http.StatusConflict, "network with name %s already exists", b.Name)
			return
		}
		s.subnet++
		n := &netw{id: randID(), name: b.Name, labels: b.Labels, internal: b.Internal, members: map[string]string{},
			subnet: fmt.Sprintf("172.30.%d.0/24", s.subnet), gw: fmt.Sprintf("172.30.%d.1", s.subnet)}
		if len(b.IPAM.Config) > 0 && b.IPAM.Config[0].Subnet != "" {
			n.subnet = b.IPAM.Config[0].Subnet
			n.gw = b.IPAM.Config[0].Gateway
			if n.gw == "" {
				if ip, _, err := net.ParseCIDR(n.subnet); err == nil {
					v4 := ip.To4()
					n.gw = net.IPv4(v4[0], v4[1], v4[2], v4[3]|1).String()
				}
			}
		}
		s.nets[n.name] = n
		s.emit("network", "create", n.id, map[string]string{"name": n.name})
		s.writeJSON(w, http.StatusCreated, map[string]any{"Id": n.id, "Warning": ""})
	default:
		name, action, _ := strings.Cut(rest, "/")
		n := s.findNet(name)
		if n == nil {
			s.fail(w, http.StatusNotFound, "network %s not found", name)
			return
		}
		switch {
		case action == "" && r.Method == http.MethodGet:
			s.writeJSON(w, 200, s.netJSON(n))
		case action == "" && r.Method == http.MethodDelete:
			if len(n.members) > 0 {
				s.fail(w, http.StatusForbidden, "error while removing network: network %s has active endpoints", n.name)
				return
			}
			delete(s.nets, n.name)
			w.WriteHeader(http.StatusNoContent)
		case action == "connect" && r.Method == http.MethodPost:
			var b struct {
				Container      string
				EndpointConfig struct{ Aliases []string }
			}
			_ = json.NewDecoder(r.Body).Decode(&b)
			c := s.find(b.Container)
			if c == nil {
				s.fail(w, http.StatusNotFound, "No such container: %s", b.Container)
				return
			}
			if _, ok := c.nets[n.name]; ok {
				s.fail(w, http.StatusForbidden, "endpoint with name %s already exists in network %s", c.name, n.name)
				return
			}
			s.attach(c, n, b.EndpointConfig.Aliases)
			w.WriteHeader(http.StatusOK)
		case action == "disconnect" && r.Method == http.MethodPost:
			var b struct{ Container string }
			_ = json.NewDecoder(r.Body).Decode(&b)
			c := s.find(b.Container)
			if c == nil {
				s.fail(w, http.StatusNotFound, "No such container: %s", b.Container)
				return
			}
			if _, ok := c.nets[n.name]; !ok {
				s.fail(w, http.StatusBadRequest, "container %s is not connected to network %s", c.name, n.name)
				return
			}
			delete(c.nets, n.name)
			delete(n.members, c.id)
			w.WriteHeader(http.StatusOK)
		default:
			s.fail(w, http.StatusNotFound, "page not found")
		}
	}
}

// ---- volumes ----

func (s *Server) volumes(w http.ResponseWriter, r *http.Request, rest string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case rest == "" && r.Method == http.MethodGet:
		f := parseFilters(r)
		out := []map[string]any{}
		names := make([]string, 0, len(s.vols))
		for n := range s.vols {
			names = append(names, n)
		}
		sort.Strings(names)
		for _, n := range names {
			v := s.vols[n]
			if labelsMatch(v.labels, f["label"]) {
				out = append(out, volJSON(v))
			}
		}
		s.writeJSON(w, 200, map[string]any{"Volumes": out, "Warnings": nil})
	case rest == "create" && r.Method == http.MethodPost:
		var b struct {
			Name   string
			Labels map[string]string
		}
		_ = json.NewDecoder(r.Body).Decode(&b)
		if b.Name == "" {
			b.Name = randID()
		}
		v, ok := s.vols[b.Name]
		if !ok {
			v = &vol{name: b.Name, labels: b.Labels, at: time.Now()}
			s.vols[b.Name] = v
		}
		s.writeJSON(w, http.StatusCreated, volJSON(v))
	default:
		v := s.vols[rest]
		if v == nil {
			s.fail(w, http.StatusNotFound, "get %s: no such volume", rest)
			return
		}
		switch r.Method {
		case http.MethodGet:
			s.writeJSON(w, 200, volJSON(v))
		case http.MethodDelete:
			delete(s.vols, rest)
			w.WriteHeader(http.StatusNoContent)
		default:
			s.fail(w, http.StatusNotFound, "page not found")
		}
	}
}

func volJSON(v *vol) map[string]any {
	return map[string]any{"Name": v.name, "Driver": "local", "Mountpoint": "/var/lib/docker/volumes/" + v.name + "/_data",
		"CreatedAt": v.at.UTC().Format(time.RFC3339), "Labels": v.labels}
}

// ---- events ----

func (s *Server) eventsAPI(w http.ResponseWriter, r *http.Request) {
	f := parseFilters(r)
	var since time.Time
	if v := r.URL.Query().Get("since"); v != "" {
		// "seconds" or "seconds.fraction" like the daemon (the fraction is read as decimal digits so
		// no precision is lost).
		sec, frac, _ := strings.Cut(v, ".")
		if n, err := strconv.ParseInt(sec, 10, 64); err == nil {
			var ns int64
			if frac != "" {
				frac = (frac + "000000000")[:9]
				ns, _ = strconv.ParseInt(frac, 10, 64)
			}
			since = time.Unix(n, ns)
		}
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	if fl, ok := w.(http.Flusher); ok {
		fl.Flush()
	}
	enc := json.NewEncoder(w)
	idx := 0
	s.mu.Lock()
	drop := s.dropCh
	if since.IsZero() {
		idx = len(s.events) // only new events
	}
	s.mu.Unlock()
	for {
		s.mu.Lock()
		batch := append([]event(nil), s.events[idx:]...)
		idx = len(s.events)
		ch := s.evCh
		s.mu.Unlock()
		for _, e := range batch {
			if !since.IsZero() && e.at.Before(since) {
				continue
			}
			if t := f["type"]; len(t) > 0 && !contains(t, e.typ) {
				continue
			}
			if a := f["event"]; len(a) > 0 && !contains(a, e.action) {
				continue
			}
			if !labelsMatch(e.attrs, f["label"]) {
				continue
			}
			_ = enc.Encode(map[string]any{"Type": e.typ, "Action": e.action, "Actor": map[string]any{"ID": e.id, "Attributes": e.attrs},
				"time": e.at.Unix(), "timeNano": e.at.UnixNano()})
		}
		if fl, ok := w.(http.Flusher); ok {
			fl.Flush()
		}
		select {
		case <-r.Context().Done():
			return
		case <-drop:
			return
		case <-ch:
		}
	}
}

// imgSpec returns the spec of the container's image (empty when the image was force-removed).
func (s *Server) imgSpec(c *ctr) ImageSpec {
	if i := s.imgs[c.imageID]; i != nil {
		return i.spec
	}
	return ImageSpec{}
}
