package cli

import "time"

// ServerHost mirrors the host usage the panel reports for a server that answers.
type ServerHost struct {
	MemTotal  int64      `json:"mem_total"`
	MemUsed   int64      `json:"mem_used"`
	Load      [3]float64 `json:"load"`
	Uptime    int64      `json:"uptime"`
	DiskTotal int64      `json:"disk_total"`
	DiskUsed  int64      `json:"disk_used"`
	CPUs      int        `json:"cpus"`
}

// ServerInfo is one server in the JSON the panel serves at /api/v1/servers.
type ServerInfo struct {
	Name     string      `json:"name"`
	Local    bool        `json:"local"`
	Online   bool        `json:"online"`
	PublicIP string      `json:"public_ip,omitempty"`
	Hostname string      `json:"hostname,omitempty"`
	OS       string      `json:"os,omitempty"`
	Arch     string      `json:"arch,omitempty"`
	Version  string      `json:"version,omitempty"`
	LastSeen time.Time   `json:"last_seen,omitzero"`
	Host     *ServerHost `json:"host,omitempty"`
}

// ServersInfo is the whole answer of /api/v1/servers: the servers and the invitations not used yet.
type ServersInfo struct {
	Servers []ServerInfo `json:"servers"`
	Pending []string     `json:"pending"`
	Port    int          `json:"port"`
}

// ServerInvite is the answer of POST /servers/invite.
type ServerInvite struct {
	OK      bool   `json:"ok"`
	Name    string `json:"name"`
	Command string `json:"command"`
	Expires string `json:"expires"`
	Error   string `json:"error,omitempty"`
}
