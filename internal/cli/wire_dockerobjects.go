package cli

// The JSON of the Docker object lists (/api/docker/containers, /images, /volumes, /networks, /df,
// /exposure). They are whitelisted DTOs: no environment, command line, labels or mount sources of
// a container are ever part of them, because those may hold secrets.

// DockerPort is one published port.
type DockerPort struct {
	HostIP        string `json:"host_ip"`
	HostPort      int    `json:"host_port"`
	ContainerPort int    `json:"container_port"`
	Proto         string `json:"proto"`
	// Public is true when the port listens on every interface (0.0.0.0 or ::): reachable from the
	// internet, and Docker's rules bypass the host firewall for it.
	Public bool `json:"public"`
}

// DockerContainer is one container.
type DockerContainer struct {
	ID      string       `json:"id"`
	Name    string       `json:"name"`
	Image   string       `json:"image"`
	State   string       `json:"state"`
	Status  string       `json:"status"`
	Created int64        `json:"created"`
	Managed bool         `json:"managed"` // belongs to an app or database of the panel
	Kind    string       `json:"kind"`    // app, db, job or "" (not the panel's)
	Owner   string       `json:"owner"`   // app or database name
	Ports   []DockerPort `json:"ports"`
}

// DockerImage is one image.
type DockerImage struct {
	ID         string   `json:"id"`
	Tags       []string `json:"tags"`
	Size       int64    `json:"size"`
	Created    int64    `json:"created"`
	Containers int      `json:"containers"`
	Dangling   bool     `json:"dangling"`
	Protected  bool     `json:"protected"` // a release image (brpanel/…): removed only from its app
}

// DockerVolume is one Docker volume.
type DockerVolume struct {
	Name    string `json:"name"`
	Driver  string `json:"driver"`
	Size    int64  `json:"size"` // -1 when unknown
	Created string `json:"created"`
	Owner   string `json:"owner"` // app of the panel that owns it, or ""
	InUse   bool   `json:"in_use"`
}

// DockerNetwork is one network.
type DockerNetwork struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Driver     string `json:"driver"`
	Subnet     string `json:"subnet"`
	Internal   bool   `json:"internal"`
	Containers int    `json:"containers"`
	Managed    bool   `json:"managed"`
}

// DockerDF is the disk usage of Docker (cached for a minute on the panel).
type DockerDF struct {
	Images           int64  `json:"images_bytes"`
	ImagesCount      int    `json:"images"`
	Volumes          int64  `json:"volumes_bytes"`
	VolumesCount     int    `json:"volumes"`
	BuildCache       int64  `json:"build_cache_bytes"`
	BuildCacheCount  int    `json:"build_cache_entries"`
	Layers           int64  `json:"layers_bytes"`
	DiskFree         uint64 `json:"disk_free_bytes"`
	DiskTotal        uint64 `json:"disk_total_bytes"`
	PruneMode        string `json:"prune_mode"`
	PruneHours       int    `json:"prune_hours"`
	LastPrune        int64  `json:"last_prune"` // unix time, 0 = never
	LastPruneMessage string `json:"last_prune_message"`
}

// DockerExposed is a published port that listens on every interface.
type DockerExposed struct {
	Container string     `json:"container"`
	Source    string     `json:"source"` // "painel" (app or database) or "outro"
	Owner     string     `json:"owner"`
	Port      DockerPort `json:"port"`
}

// DockerExposure answers "which ports are open to the world".
type DockerExposure struct {
	Ports   []DockerExposed `json:"ports"`
	UFW     string          `json:"ufw"` // ativo, inativo, ausente or desconhecido
	Warning string          `json:"warning"`
}
