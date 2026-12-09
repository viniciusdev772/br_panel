package node

import (
	"context"

	"github.com/viniciusdev772/br_panel/internal/nginx"
	"github.com/viniciusdev772/br_panel/internal/systemd"
)

// PathCgroups reads the CPU time and memory of the cgroups of BR Panel units (the panel's monitor
// samples apps that run on another server through it).
const PathCgroups = "/v1/cgroups"

// PathUpdate tells the agent to replace its own program with the one the panel serves, if its
// SHA-256 is the one in the request, and restart. The agent decides where the program comes from
// and where it goes: the request carries only the checksum.
const PathUpdate = "/v1/agent/update"

// UpdateReq is the body of PathUpdate.
type UpdateReq struct {
	SHA256 string `json:"sha256"` // hex, 64 characters
}

// CgroupRoot is where systemd places system services in cgroup v2.
const CgroupRoot = "/sys/fs/cgroup/system.slice"

// CgroupSample is the reading of one unit. OK is false when the unit has no cgroup (stopped): a
// missing reading, never a zero.
type CgroupSample struct {
	Unit     string `json:"unit"`
	CPUUsec  uint64 `json:"cpu_usec"`
	MemBytes uint64 `json:"mem_bytes"`
	OK       bool   `json:"ok"`
}

// CgroupReply is the answer of PathCgroups.
type CgroupReply struct {
	Samples []CgroupSample `json:"samples"`
}

// Sampler is implemented by the nodes that can read cgroups (Local and Remote). It is separate
// from Node so that fakes of Node keep compiling.
type Sampler interface {
	Cgroups(ctx context.Context, units []string) ([]CgroupSample, error)
}

// The agent serves a Node as JSON over HTTP inside the tunnel (docs/adr/0010). These are the
// routes and bodies; Remote is the client and internal/agent the server. Every route is a POST
// with a JSON body, so nothing about a request ends up in a URL or a log line by accident.
const (
	PathSystemctl = "/v1/systemctl"
	PathCtl       = "/v1/ctl"
	PathState     = "/v1/units/state"
	PathInfo      = "/v1/units/info"
	PathJournal   = "/v1/journal"
	PathWrite     = "/v1/file/write"
	PathRemove    = "/v1/file/remove"
	PathExists    = "/v1/file/exists"
	PathListening = "/v1/listening"
	PathHost      = "/v1/host"
	PathHello     = "/v1/hello"

	// PathExec runs a command as the apps' user and streams its output (see Remote.Exec).
	PathExec      = "/v1/exec"
	PathMkdir     = "/v1/file/mkdir"
	PathRemoveAll = "/v1/file/removeall"
	PathUser      = "/v1/user"
	PathProject   = "/v1/project"
	PathWireGuard = "/v1/wireguard"
)

// ExecErrTrailer is the HTTP trailer that carries the result of a command run through PathExec,
// after its output: ExecOK or the error text. A missing trailer means the stream was cut.
const (
	ExecErrTrailer = "X-Exec-Error"
	ExecOK         = "ok"
)

// Mkdir is the body of PathMkdir.
type Mkdir struct {
	Path  string `json:"path"`
	Owner string `json:"owner,omitempty"`
}

// UserReq is the body of PathUser.
type UserReq struct {
	Name string `json:"name"`
}

// ProjectReq is the body of PathProject.
type ProjectReq struct {
	Src  string `json:"src"`
	Root string `json:"root,omitempty"`
}

// WGReply is the answer of PathWireGuard.
type WGReply struct {
	PublicKey string `json:"public_key"`
}

// Args is the body of the systemctl routes.
type Args struct {
	Args []string `json:"args"`
}

// Units is the body of the unit and journal routes.
type Units struct {
	Units []string `json:"units"`
	Lines int      `json:"lines,omitempty"`
}

// File is the body of the file routes; Data and Perm only for writes.
type File struct {
	Path string `json:"path"`
	Data []byte `json:"data,omitempty"`
	Perm uint32 `json:"perm,omitempty"`
}

// Port is the body of the listening route. Host "" means 127.0.0.1.
type Port struct {
	Host      string `json:"host,omitempty"`
	Port      int    `json:"port"`
	TimeoutMS int64  `json:"timeout_ms"`
}

// HostReq is the body of the host route.
type HostReq struct {
	DataDir string `json:"data_dir"`
}

// Reply carries the result of a route that has no richer answer. Err is the error text; NotExist
// says the error was fs.ErrNotExist, which callers test with errors.Is.
type Reply struct {
	Out      string `json:"out,omitempty"`
	Err      string `json:"err,omitempty"`
	NotExist bool   `json:"not_exist,omitempty"`
	OK       bool   `json:"ok,omitempty"`
}

// InfoReply is the answer of PathInfo.
type InfoReply struct {
	Info systemd.ServiceInfo `json:"info"`
}

// Hello is what the agent says about itself when the panel asks (and on every heartbeat).
type Hello struct {
	Name     string `json:"name"`
	Version  string `json:"version"`
	OS       string `json:"os"`
	Arch     string `json:"arch"`
	Hostname string `json:"hostname"`
}

// PathPackages installs database engine and edge packages (see PackagesOK).
const PathPackages = "/v1/packages"

// PackagesReq is the body of PathPackages.
type PackagesReq struct {
	Names []string `json:"names"`
}

// Edge routes manage the Nginx reverse proxy and Let's Encrypt certificates on a server
// (docs/adr/0011).
const (
	PathNginxApply  = "/v1/nginx/apply"
	PathNginxRemove = "/v1/nginx/remove"
	PathNginxCert   = "/v1/nginx/cert"
	PathNginxStatus = "/v1/nginx/status"
)

// NginxApplyReq is the body of PathNginxApply.
type NginxApplyReq struct {
	Site nginx.Site `json:"site"`
}

// NginxRemoveReq is the body of PathNginxRemove.
type NginxRemoveReq struct {
	Key string `json:"key"`
}

// NginxCertReq is the body of PathNginxCert.
type NginxCertReq struct {
	Domain string `json:"domain"`
	Email  string `json:"email"`
}

// NginxStatusReq is the body of PathNginxStatus. Domain is optional: when set, the answer also
// reports whether a certificate exists for that domain.
type NginxStatusReq struct {
	Domain string `json:"domain,omitempty"`
}

// NginxStatus is the answer of PathNginxStatus: which edge binaries are installed on the server,
// and optionally whether a certificate exists for the queried domain.
type NginxStatus struct {
	Nginx   bool `json:"nginx"`
	Certbot bool `json:"certbot"`
	HasCert bool `json:"has_cert,omitempty"`
}
