package node

import "github.com/viniciusdev772/br_panel/internal/systemd"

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
)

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

// Port is the body of the listening route.
type Port struct {
	Port      int   `json:"port"`
	TimeoutMS int64 `json:"timeout_ms"`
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
