package docker

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

// ---- specs ----

// PortBinding publishes a container port on the host.
type PortBinding struct {
	// HostIP must be explicit ("127.0.0.1"): an empty address means every interface, and Docker
	// ignores the firewall for published ports.
	HostIP string
	// Public is the explicit opt-in for 0.0.0.0 or ::, which exposes the port to the whole world.
	Public        bool
	HostPort      int
	ContainerPort int
	Proto         string // "tcp" (default) or "udp"
}

// Mount is a bind, volume or tmpfs mount. Bind sources must already exist (the API refuses to
// create them), so a typo never silently creates a root-owned folder.
type Mount struct {
	Type     string // "bind" (default), "volume", "tmpfs"
	Source   string
	Target   string
	ReadOnly bool
}

// Ulimit is one resource limit.
type Ulimit struct {
	Name       string
	Soft, Hard int64
}

// Healthcheck mirrors the image HEALTHCHECK. Durations are real durations here and nanoseconds
// on the wire.
type Healthcheck struct {
	Test        []string
	Interval    time.Duration
	Timeout     time.Duration
	StartPeriod time.Duration
	Retries     int
}

// ContainerSpec is what CreateContainer needs. It is deliberately flat: the wire format splits it
// over Config, HostConfig and NetworkingConfig, and ExposedPorts must match PortBindings or the
// daemon silently drops the mapping; body() keeps them in step.
type ContainerSpec struct {
	Name       string
	Image      string
	Cmd        []string
	Entrypoint []string // nil keeps the image's
	Env        []string
	User       string
	WorkingDir string
	Labels     map[string]string
	Platform   string

	Healthcheck *Healthcheck
	StopSignal  string
	// StopTimeout is Config.StopTimeout (seconds the daemon waits after SIGTERM); nil keeps 10.
	StopTimeout *int

	Publish []PortBinding
	// Restart is the policy name: "no", "always", "unless-stopped", "on-failure".
	Restart string

	// Memory in bytes (0 = unlimited). MemorySwap 0 with a Memory limit means no swap (it is sent
	// equal to Memory); -1 allows unlimited swap.
	Memory, MemorySwap int64
	NanoCPUs           int64
	// PidsLimit is a pointer because 0 means unlimited: nil leaves the daemon default.
	PidsLimit *int64

	CapAdd, CapDrop []string
	SecurityOpt     []string
	Init            bool
	// Devices are host device nodes given to the container at the same path, read-write
	// (validate.AllowedDevices: /dev/kvm only).
	Devices []string
	// ShmSize is the size of /dev/shm in bytes; 0 keeps the daemon default (64 MiB).
	ShmSize int64
	// GroupAdd are numeric groups the container user also belongs to (the host's kvm group, so a
	// non-root emulator opens /dev/kvm).
	GroupAdd   []string
	ReadOnly   bool
	Tmpfs      map[string]string
	Mounts     []Mount
	Ulimits    []Ulimit
	ExtraHosts []string
	Sysctls    map[string]string
	AutoRemove bool

	// LogType/LogOpts select the logging driver ("local", max-size, max-file).
	LogType string
	LogOpts map[string]string

	// Network is the primary network (name or "none"); Aliases are DNS aliases on it.
	Network string
	Aliases []string
}

// swapFor returns the MemorySwap to send with a memory limit. The daemon reads 0 as "unset" and
// then allows swap up to twice the memory, which silently doubles the cap, so an unset value
// becomes the memory itself (no swap). -1 (unlimited swap) is kept as the caller's explicit choice.
func swapFor(memory, swap int64) int64 {
	if swap == 0 {
		return memory
	}
	return swap
}

// validate refuses a spec that would publish a port by accident.
func (s ContainerSpec) validate() error {
	for _, p := range s.Publish {
		ip := net.ParseIP(p.HostIP)
		switch {
		case p.HostIP == "":
			return fmt.Errorf("docker: porta %d sem endereço do host (vazio publicaria em todas as interfaces)", p.ContainerPort)
		case ip == nil:
			return fmt.Errorf("docker: endereço do host inválido: %q", p.HostIP)
		case ip.IsUnspecified() && !p.Public:
			return fmt.Errorf("docker: porta %d em %s exige Public explícito (o Docker ignora o firewall)", p.ContainerPort, p.HostIP)
		}
	}
	return nil
}

func portKey(p PortBinding) string {
	proto := p.Proto
	if proto == "" {
		proto = "tcp"
	}
	return strconv.Itoa(p.ContainerPort) + "/" + proto
}

func (s ContainerSpec) body() map[string]any {
	cfg := map[string]any{"Image": s.Image}
	if s.Cmd != nil {
		cfg["Cmd"] = s.Cmd
	}
	if s.Entrypoint != nil {
		cfg["Entrypoint"] = s.Entrypoint
	}
	if len(s.Env) > 0 {
		cfg["Env"] = s.Env
	}
	if s.User != "" {
		cfg["User"] = s.User
	}
	if s.WorkingDir != "" {
		cfg["WorkingDir"] = s.WorkingDir
	}
	if len(s.Labels) > 0 {
		cfg["Labels"] = s.Labels
	}
	if s.StopSignal != "" {
		cfg["StopSignal"] = s.StopSignal
	}
	if s.StopTimeout != nil {
		cfg["StopTimeout"] = *s.StopTimeout
	}
	if h := s.Healthcheck; h != nil {
		cfg["Healthcheck"] = h.wire()
	}

	hc := map[string]any{}
	exposed := map[string]struct{}{}
	bindings := map[string][]map[string]string{}
	for _, p := range s.Publish {
		k := portKey(p)
		exposed[k] = struct{}{}
		bindings[k] = append(bindings[k], map[string]string{"HostIp": p.HostIP, "HostPort": strconv.Itoa(p.HostPort)})
	}
	if len(exposed) > 0 {
		cfg["ExposedPorts"] = exposed
		hc["PortBindings"] = bindings
	}
	if s.Restart != "" {
		hc["RestartPolicy"] = map[string]any{"Name": s.Restart}
	}
	if s.Memory > 0 {
		hc["Memory"] = s.Memory
		hc["MemorySwap"] = swapFor(s.Memory, s.MemorySwap)
	}
	if s.NanoCPUs > 0 {
		hc["NanoCpus"] = s.NanoCPUs
	}
	if s.PidsLimit != nil {
		hc["PidsLimit"] = *s.PidsLimit
	}
	if len(s.CapAdd) > 0 {
		hc["CapAdd"] = s.CapAdd
	}
	if len(s.CapDrop) > 0 {
		hc["CapDrop"] = s.CapDrop
	}
	if len(s.SecurityOpt) > 0 {
		hc["SecurityOpt"] = s.SecurityOpt
	}
	if s.Init {
		hc["Init"] = true
	}
	if len(s.Devices) > 0 {
		var ds []map[string]any
		for _, d := range s.Devices {
			ds = append(ds, map[string]any{"PathOnHost": d, "PathInContainer": d, "CgroupPermissions": "rwm"})
		}
		hc["Devices"] = ds
	}
	if s.ShmSize > 0 {
		hc["ShmSize"] = s.ShmSize
	}
	if len(s.GroupAdd) > 0 {
		hc["GroupAdd"] = s.GroupAdd
	}
	if s.ReadOnly {
		hc["ReadonlyRootfs"] = true
	}
	if len(s.Tmpfs) > 0 {
		hc["Tmpfs"] = s.Tmpfs
	}
	if len(s.Mounts) > 0 {
		var ms []map[string]any
		for _, m := range s.Mounts {
			typ := m.Type
			if typ == "" {
				typ = "bind"
			}
			e := map[string]any{"Type": typ, "Source": m.Source, "Target": m.Target, "ReadOnly": m.ReadOnly}
			if typ == "bind" {
				e["BindOptions"] = map[string]any{"CreateMountpoint": false}
			}
			ms = append(ms, e)
		}
		hc["Mounts"] = ms
	}
	if len(s.Ulimits) > 0 {
		var us []map[string]any
		for _, u := range s.Ulimits {
			us = append(us, map[string]any{"Name": u.Name, "Soft": u.Soft, "Hard": u.Hard})
		}
		hc["Ulimits"] = us
	}
	if len(s.ExtraHosts) > 0 {
		hc["ExtraHosts"] = s.ExtraHosts
	}
	if len(s.Sysctls) > 0 {
		hc["Sysctls"] = s.Sysctls
	}
	if s.AutoRemove {
		hc["AutoRemove"] = true
	}
	if s.LogType != "" {
		hc["LogConfig"] = map[string]any{"Type": s.LogType, "Config": s.LogOpts}
	}
	if s.Network != "" {
		hc["NetworkMode"] = s.Network
	}

	out := cfg
	out["HostConfig"] = hc
	if s.Network != "" && len(s.Aliases) > 0 {
		out["NetworkingConfig"] = map[string]any{"EndpointsConfig": map[string]any{
			s.Network: map[string]any{"Aliases": s.Aliases},
		}}
	}
	return out
}

func (h Healthcheck) wire() map[string]any {
	m := map[string]any{"Test": h.Test}
	if h.Interval > 0 {
		m["Interval"] = int64(h.Interval)
	}
	if h.Timeout > 0 {
		m["Timeout"] = int64(h.Timeout)
	}
	if h.StartPeriod > 0 {
		m["StartPeriod"] = int64(h.StartPeriod)
	}
	if h.Retries > 0 {
		m["Retries"] = h.Retries
	}
	return m
}

// ---- results ----

// Created is the answer of CreateContainer.
type Created struct {
	ID string
	// Warnings are the daemon's notes (for instance "swap limit capabilities not supported"); the
	// caller writes them to the deploy log.
	Warnings []string
}

// Health is the container healthcheck state.
type Health struct {
	Status        string `json:"Status"` // starting | healthy | unhealthy
	FailingStreak int    `json:"FailingStreak"`
	Log           []struct {
		ExitCode int    `json:"ExitCode"`
		Output   string `json:"Output"`
	} `json:"Log"`
}

// ContainerState is State of an inspect.
type ContainerState struct {
	Status     string  `json:"Status"`
	Running    bool    `json:"Running"`
	Paused     bool    `json:"Paused"`
	Restarting bool    `json:"Restarting"`
	OOMKilled  bool    `json:"OOMKilled"`
	Dead       bool    `json:"Dead"`
	Pid        int     `json:"Pid"`
	ExitCode   int     `json:"ExitCode"`
	Error      string  `json:"Error"`
	StartedAt  string  `json:"StartedAt"`
	FinishedAt string  `json:"FinishedAt"`
	Health     *Health `json:"Health"`
}

// Started parses StartedAt (zero time when the container never started).
func (s ContainerState) Started() time.Time { return parseDockerTime(s.StartedAt) }

// Finished parses FinishedAt.
func (s ContainerState) Finished() time.Time { return parseDockerTime(s.FinishedAt) }

func parseDockerTime(v string) time.Time {
	t, err := time.Parse(time.RFC3339Nano, v)
	if err != nil || t.Year() <= 1 {
		return time.Time{}
	}
	return t
}

// Endpoint is a container's attachment to one network.
type Endpoint struct {
	IPAddress string   `json:"IPAddress"`
	Gateway   string   `json:"Gateway"`
	Aliases   []string `json:"Aliases"`
	NetworkID string   `json:"NetworkID"`
}

// HostPort is a published port as inspect reports it.
type HostPort struct {
	HostIP   string `json:"HostIp"`
	HostPort string `json:"HostPort"`
}

// ContainerInfo is the typed subset of GET /containers/{id}/json. Env, Cmd and labels of values
// are left out on purpose: the panel never renders them (they may hold secrets).
type ContainerInfo struct {
	ID           string         `json:"Id"`
	Name         string         `json:"Name"`
	Image        string         `json:"Image"` // image ID
	Created      string         `json:"Created"`
	RestartCount int            `json:"RestartCount"`
	State        ContainerState `json:"State"`
	Config       struct {
		Image  string            `json:"Image"`
		User   string            `json:"User"`
		Tty    bool              `json:"Tty"`
		Labels map[string]string `json:"Labels"`
	} `json:"Config"`
	HostConfig struct {
		Memory        int64  `json:"Memory"`
		NanoCPUs      int64  `json:"NanoCpus"`
		NetworkMode   string `json:"NetworkMode"`
		RestartPolicy struct {
			Name string `json:"Name"`
		} `json:"RestartPolicy"`
		PortBindings map[string][]HostPort `json:"PortBindings"`
	} `json:"HostConfig"`
	NetworkSettings struct {
		Networks map[string]Endpoint   `json:"Networks"`
		Ports    map[string][]HostPort `json:"Ports"`
	} `json:"NetworkSettings"`
}

// ContainerName is the name without the leading slash.
func (i ContainerInfo) ContainerName() string { return strings.TrimPrefix(i.Name, "/") }

// IP returns the container's address on the named network ("" when not attached).
func (i ContainerInfo) IP(network string) string {
	return i.NetworkSettings.Networks[network].IPAddress
}

// PortSummary is one entry of a list's Ports.
type PortSummary struct {
	IP          string `json:"IP"`
	PrivatePort int    `json:"PrivatePort"`
	PublicPort  int    `json:"PublicPort"`
	Type        string `json:"Type"`
}

// ContainerSummary is one row of GET /containers/json.
type ContainerSummary struct {
	ID      string            `json:"Id"`
	Names   []string          `json:"Names"`
	Image   string            `json:"Image"`
	ImageID string            `json:"ImageID"`
	Command string            `json:"Command"`
	Created int64             `json:"Created"`
	State   string            `json:"State"`
	Status  string            `json:"Status"`
	Labels  map[string]string `json:"Labels"`
	Ports   []PortSummary     `json:"Ports"`
	Mounts  []struct {
		Type        string `json:"Type"`
		Name        string `json:"Name"`
		Source      string `json:"Source"`
		Destination string `json:"Destination"`
	} `json:"Mounts"`
	NetworkSettings struct {
		Networks map[string]Endpoint `json:"Networks"`
	} `json:"NetworkSettings"`
}

// Name returns the first name without the leading slash.
func (s ContainerSummary) Name() string {
	if len(s.Names) == 0 {
		return ""
	}
	return strings.TrimPrefix(s.Names[0], "/")
}

// ---- calls ----

// CreateContainer creates (does not start) a container. A 404 about a missing image is reported
// as ErrNoImage so the caller can pull and retry once; a 409 (name in use) is an *APIError.
func (c *Client) CreateContainer(ctx context.Context, spec ContainerSpec) (Created, error) {
	if err := spec.validate(); err != nil {
		return Created{}, err
	}
	if spec.Name != "" && !segRe.MatchString(spec.Name) {
		return Created{}, fmt.Errorf("docker: nome de contêiner inválido: %q", spec.Name)
	}
	ctx, cancel := short(ctx)
	defer cancel()
	q := url.Values{}
	if spec.Name != "" {
		q.Set("name", spec.Name)
	}
	if spec.Platform != "" {
		q.Set("platform", spec.Platform)
	}
	var out struct {
		ID       string   `json:"Id"`
		Warnings []string `json:"Warnings"`
	}
	err := c.do(ctx, request{method: http.MethodPost, path: "/containers/create", query: q, body: spec.body()}, &out)
	if err != nil {
		if IsNotFound(err) && isNoImage(err) {
			return Created{}, fmt.Errorf("%w: %s", ErrNoImage, spec.Image)
		}
		return Created{}, err
	}
	return Created{ID: out.ID, Warnings: out.Warnings}, nil
}

func isNoImage(err error) bool {
	ae, ok := err.(*APIError)
	return ok && ae.Is(ErrNoImage)
}

func ignore304(err error) error {
	if IsNotModified(err) {
		return nil
	}
	return err
}

// StartContainer starts a container; starting a running one is not an error.
func (c *Client) StartContainer(ctx context.Context, id string) error {
	p, err := containerPath(id, "/start")
	if err != nil {
		return err
	}
	ctx, cancel := short(ctx)
	defer cancel()
	return ignore304(c.do(ctx, request{method: http.MethodPost, path: p}, nil))
}

// StopContainer stops a container: SIGTERM, then SIGKILL after timeoutSec seconds (-1 keeps the
// container's own StopTimeout). Stopping a stopped container is not an error.
func (c *Client) StopContainer(ctx context.Context, id string, timeoutSec int) error {
	p, err := containerPath(id, "/stop")
	if err != nil {
		return err
	}
	q := url.Values{}
	wait := 30 * time.Second
	if timeoutSec >= 0 {
		q.Set("t", strconv.Itoa(timeoutSec))
		wait += time.Duration(timeoutSec) * time.Second
	} else {
		wait += 5 * time.Minute
	}
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	return ignore304(c.do(ctx, request{method: http.MethodPost, path: p, query: q}, nil))
}

// RestartContainer restarts a container in place (timeoutSec as in StopContainer).
func (c *Client) RestartContainer(ctx context.Context, id string, timeoutSec int) error {
	p, err := containerPath(id, "/restart")
	if err != nil {
		return err
	}
	q := url.Values{}
	wait := 60 * time.Second
	if timeoutSec >= 0 {
		q.Set("t", strconv.Itoa(timeoutSec))
		wait += time.Duration(timeoutSec) * time.Second
	} else {
		wait += 5 * time.Minute
	}
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	return c.do(ctx, request{method: http.MethodPost, path: p, query: q}, nil)
}

// KillContainer sends a signal ("" = SIGKILL).
func (c *Client) KillContainer(ctx context.Context, id, signal string) error {
	p, err := containerPath(id, "/kill")
	if err != nil {
		return err
	}
	ctx, cancel := short(ctx)
	defer cancel()
	q := url.Values{}
	if signal != "" {
		q.Set("signal", signal)
	}
	return c.do(ctx, request{method: http.MethodPost, path: p, query: q}, nil)
}

// RemoveContainer deletes a container. force kills a running one; volumes also removes its
// anonymous volumes.
func (c *Client) RemoveContainer(ctx context.Context, id string, force, volumes bool) error {
	p, err := containerPath(id, "")
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	q := url.Values{}
	if force {
		q.Set("force", "1")
	}
	if volumes {
		q.Set("v", "1")
	}
	return c.do(ctx, request{method: http.MethodDelete, path: p, query: q}, nil)
}

// InspectContainer returns the container's state and configuration (see ContainerInfo).
func (c *Client) InspectContainer(ctx context.Context, id string) (ContainerInfo, error) {
	p, err := containerPath(id, "/json")
	if err != nil {
		return ContainerInfo{}, err
	}
	ctx, cancel := short(ctx)
	defer cancel()
	var v ContainerInfo
	err = c.do(ctx, request{method: http.MethodGet, path: p}, &v)
	return v, err
}

// ListOpts filters ListContainers.
type ListOpts struct {
	// All includes stopped containers.
	All bool
	// Filters is the daemon's filter map, e.g. {"label": {"brpanel.app=x"}, "status": {"running"}}.
	Filters map[string][]string
}

// ListContainers lists containers. Labels are the ownership truth: select with a label filter.
func (c *Client) ListContainers(ctx context.Context, o ListOpts) ([]ContainerSummary, error) {
	ctx, cancel := short(ctx)
	defer cancel()
	q := url.Values{}
	if o.All {
		q.Set("all", "1")
	}
	if f := filtersJSON(o.Filters); f != "" {
		q.Set("filters", f)
	}
	var out []ContainerSummary
	err := c.do(ctx, request{method: http.MethodGet, path: "/containers/json", query: q}, &out)
	return out, err
}

// WaitContainer blocks until the container leaves the given condition ("not-running" (default),
// "next-exit", "removed") and returns its exit code. It ends with ctx.
func (c *Client) WaitContainer(ctx context.Context, id, condition string) (int64, error) {
	p, err := containerPath(id, "/wait")
	if err != nil {
		return 0, err
	}
	if condition == "" {
		condition = "not-running"
	}
	var out struct {
		StatusCode int64 `json:"StatusCode"`
		Error      *struct {
			Message string `json:"Message"`
		} `json:"Error"`
	}
	err = c.do(ctx, request{method: http.MethodPost, path: p, query: url.Values{"condition": {condition}}}, &out)
	if err != nil {
		return 0, err
	}
	if out.Error != nil && out.Error.Message != "" {
		return out.StatusCode, fmt.Errorf("docker: %s", out.Error.Message)
	}
	return out.StatusCode, nil
}

// UpdateSpec changes limits of a live container; nil/zero fields are left alone.
type UpdateSpec struct {
	Memory, MemorySwap int64
	NanoCPUs           int64
	PidsLimit          *int64
	Restart            string
}

// UpdateContainer changes memory, CPU, pids or the restart policy without recreating it.
func (c *Client) UpdateContainer(ctx context.Context, id string, u UpdateSpec) ([]string, error) {
	p, err := containerPath(id, "/update")
	if err != nil {
		return nil, err
	}
	ctx, cancel := short(ctx)
	defer cancel()
	b := map[string]any{}
	if u.Memory > 0 {
		b["Memory"] = u.Memory
		b["MemorySwap"] = swapFor(u.Memory, u.MemorySwap)
	}
	if u.NanoCPUs > 0 {
		b["NanoCpus"] = u.NanoCPUs
	}
	if u.PidsLimit != nil {
		b["PidsLimit"] = *u.PidsLimit
	}
	if u.Restart != "" {
		b["RestartPolicy"] = map[string]any{"Name": u.Restart}
	}
	var out struct {
		Warnings []string `json:"Warnings"`
	}
	err = c.do(ctx, request{method: http.MethodPost, path: p, body: b}, &out)
	return out.Warnings, err
}

// RenameContainer renames a container.
func (c *Client) RenameContainer(ctx context.Context, id, name string) error {
	p, err := containerPath(id, "/rename")
	if err != nil {
		return err
	}
	if !segRe.MatchString(name) {
		return fmt.Errorf("docker: nome de contêiner inválido: %q", name)
	}
	ctx, cancel := short(ctx)
	defer cancel()
	return c.do(ctx, request{method: http.MethodPost, path: p, query: url.Values{"name": {name}}}, nil)
}

// SortByName orders a listing by container name (stable output for pages and tests).
func SortByName(l []ContainerSummary) {
	sort.Slice(l, func(i, j int) bool { return l[i].Name() < l[j].Name() })
}
