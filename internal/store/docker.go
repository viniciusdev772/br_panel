package store

import "encoding/json"

// Runtimes: how an app runs. The zero value is systemd, so every app created before Docker
// support keeps working unchanged.
const (
	RuntimeSystemd = ""
	RuntimeDocker  = "docker"
)

// IsDocker reports whether the app runs in containers. The runtime never changes after creation.
func (a App) IsDocker() bool { return a.Runtime == RuntimeDocker }

// Docker sources and strategies (validated by internal/validate; listed here for the store's own
// logic).
const (
	DockerStrategyBlueGreen = "bluegreen"
	DockerStrategyRecreate  = "recreate"
)

// DockerSpec is everything a docker app needs beyond the common app fields. It is stored as JSON
// in apps.docker ("" when zero); a damaged value is ignored, like AutoScale.
type DockerSpec struct {
	Source           string          `json:"source"`                      // dockerfile | auto | image | compose
	Image            string          `json:"image,omitempty"`             // source=image: [registry/]repo[:tag|@sha256:...]
	Registry         string          `json:"registry,omitempty"`          // registries.name used to pull/build
	Dockerfile       string          `json:"dockerfile,omitempty"`        // relative to the project dir; default "Dockerfile"
	DockerfileInline string          `json:"dockerfile_inline,omitempty"` // alternative to a repo file (<= 64 KiB)
	Context          string          `json:"context,omitempty"`           // relative to the project dir; default "."
	Target           string          `json:"target,omitempty"`
	BuildArgs        string          `json:"build_args,omitempty"`    // KEY=VALUE lines (visible in `docker history`)
	BuildSecrets     []string        `json:"build_secrets,omitempty"` // names of app env vars exposed as BuildKit secrets
	Platform         string          `json:"platform,omitempty"`
	Pull             bool            `json:"pull,omitempty"`           // `--pull` on builds
	ContainerPort    int             `json:"port,omitempty"`           // port the app listens on INSIDE the container; 0 = none
	Command          string          `json:"cmd,omitempty"`            // overrides CMD; shell-words, exec form
	User             string          `json:"user,omitempty"`           // uid[:gid]; "" = image default
	HealthPath       string          `json:"health_path,omitempty"`    // "" = TCP connect; "/up" = HTTP
	HealthHost       string          `json:"health_host,omitempty"`    // Host header of the HTTP probe
	HealthAny        bool            `json:"health_any,omitempty"`     // accept any status < 500
	HealthTimeout    int             `json:"health_timeout,omitempty"` // seconds, 0 = setting
	Strategy         string          `json:"strategy,omitempty"`       // bluegreen (default) | recreate
	Stride           int             `json:"stride,omitempty"`         // port block size, fixed at creation
	Hardening        string          `json:"hardening,omitempty"`      // standard (default) | strict | permissive
	CapAdd           []string        `json:"cap_add,omitempty"`
	ReadOnly         bool            `json:"read_only,omitempty"`
	PidsLimit        int             `json:"pids,omitempty"`         // 0 = setting
	StopTimeout      int             `json:"stop_timeout,omitempty"` // seconds, default 30
	DrainSeconds     int             `json:"drain,omitempty"`        // old block kept after the nginx switch; 0 = setting
	Keep             int             `json:"keep,omitempty"`         // releases kept, 0 = setting
	ComposeFile      string          `json:"compose_file,omitempty"`
	ComposeInline    string          `json:"compose_inline,omitempty"`
	ComposeService   string          `json:"compose_service,omitempty"`
	ComposePort      int             `json:"compose_port,omitempty"`
	Publish          []PublishedPort `json:"publish,omitempty"` // opt-in raw TCP/UDP ports
	// Devices and ShmMB are set by templates only (emulators and remote desktops), never by the
	// form: /dev/kvm for hardware virtualization (validate.AllowedDevices) and a /dev/shm big enough
	// for a browser.
	Devices []string `json:"devices,omitempty"`
	ShmMB   int      `json:"shm_mb,omitempty"`
	// TLSDir is a folder inside the container where the panel keeps fullchain.pem and privkey.pem
	// of the app's domain (read-only there); TLSReload says how the app learns of a renewal ("hup").
	// Set by templates (a mail server terminates TLS itself); never edited by the form.
	TLSDir    string `json:"tls_dir,omitempty"`
	TLSReload string `json:"tls_reload,omitempty"`
}

// PublishedPort is a raw TCP/UDP port a docker app asked to publish on the host.
type PublishedPort struct {
	Host      int    `json:"host"`
	Container int    `json:"container"`
	Proto     string `json:"proto,omitempty"`   // tcp (default) | udp
	HostIP    string `json:"host_ip,omitempty"` // 127.0.0.1 (default) | 0.0.0.0 (the whole world, UFW does not apply)
}

// IP is the bind address: loopback unless the port was explicitly made public.
func (p PublishedPort) IP() string {
	if p.HostIP == "" {
		return "127.0.0.1"
	}
	return p.HostIP
}

// Protocol is tcp unless the port is udp.
func (p PublishedPort) Protocol() string {
	if p.Proto == "udp" {
		return "udp"
	}
	return "tcp"
}

// Public reports whether the port listens on every interface.
func (p PublishedPort) Public() bool { return p.IP() == "0.0.0.0" }

// NeedsRepo reports whether deploying needs the Git checkout: sources dockerfile and auto, and a
// compose file from the repository. An image source and an inline Dockerfile or compose file do not.
func (s DockerSpec) NeedsRepo() bool {
	switch s.Source {
	case "dockerfile":
		return s.DockerfileInline == ""
	case "auto":
		return true
	case "compose":
		return s.ComposeInline == ""
	}
	return false
}

// IsBlueGreen reports whether deploys start the new containers beside the old ones (the default)
// instead of replacing them.
func (s DockerSpec) IsBlueGreen() bool { return s.Strategy != DockerStrategyRecreate }

// dockerJSON is the column value: "" when the spec holds nothing (every systemd app).
func (s DockerSpec) dockerJSON() string {
	b, _ := json.Marshal(s)
	if string(b) == `{"source":""}` {
		return ""
	}
	return string(b)
}

func (a App) dockerJSON() string { return a.Docker.dockerJSON() }

// Port math. Systemd apps have PortOff == 0 and a zero DockerSpec, so for them every function
// below is what it was before Docker support: instance k listens on Port+k and the app reserves
// the larger of its replica count and its autoscale maximum.

// ColorSlots is how many consecutive ports one running set of instances needs: the instance
// count, or the autoscale maximum when that is larger, so growing never runs into another app's
// port.
func (a App) ColorSlots() int {
	n := max(a.Replicas, 1)
	if a.AutoScale.Enabled {
		n = max(n, a.AutoScale.Max)
	}
	return n
}

// Stride is the size of one port block. For a docker app it is fixed at creation
// (Docker.Stride) so that the two blue/green blocks never overlap after the replica count is
// edited; before that it follows ColorSlots.
func (a App) Stride() int {
	if a.IsDocker() && a.Docker.Stride > 0 {
		return a.Docker.Stride
	}
	return a.ColorSlots()
}

// Slots is how many consecutive ports the app reserves from Port: two blocks for a blue/green
// docker app, one for everything else.
func (a App) Slots() int {
	if a.IsDocker() && a.Docker.IsBlueGreen() {
		return 2 * a.Stride()
	}
	return a.Stride()
}

// InstancePort is the host port instance k of the live block listens on.
func (a App) InstancePort(k int) int { return a.Port + a.PortOff + k }

// ReservedRanges lists the inclusive port ranges the app holds: its reservation, plus the live
// block when it lies (partly) outside it, which happens after the stride or the strategy was
// edited and stays until a deploy moves the app.
func (a App) ReservedRanges() [][2]int {
	if a.Port <= 0 {
		return nil
	}
	own := [2]int{a.Port, a.Port + a.Slots() - 1}
	out := [][2]int{own}
	if a.ActiveN > 0 {
		live := [2]int{a.InstancePort(0), a.InstancePort(a.ActiveN - 1)}
		if live[0] < own[0] || live[1] > own[1] {
			out = append(out, live)
		}
	}
	return out
}

// LastPort is the port of the last instance (Port when there is a single one).
func (a App) LastPort() int {
	if a.IsDocker() {
		return a.InstancePort(max(a.ActiveN, a.Replicas, 1) - 1)
	}
	return a.Port + max(a.Replicas, 1) - 1
}

// Overlaps reports whether the inclusive range [lo, hi] touches any range the app reserves.
func (a App) Overlaps(lo, hi int) bool {
	for _, r := range a.ReservedRanges() {
		if r[0] <= hi && lo <= r[1] {
			return true
		}
	}
	return false
}

// CoversPort reports whether port is inside a range the app reserves.
func (a App) CoversPort(port int) bool { return a.Overlaps(port, port) }

// PortEnd is the last port the app reserves.
func (a App) PortEnd() int { return a.Port + max(a.Slots(), 1) - 1 }
