package cli

// AppInfo is the JSON the panel serves at /api/apps/{name}. The server fills it, the CLI reads it.
type AppInfo struct {
	Name       string `json:"name"`
	Repo       string `json:"repo"`
	Branch     string `json:"branch"`
	RootDir    string `json:"root_dir"`    // folder of the app inside the repository (monorepo); "" = whole repository
	WatchPaths string `json:"watch_paths"` // extra paths that redeploy the app, one per line
	BuildCmd   string `json:"build_cmd"`
	StartCmd   string `json:"start_cmd"`
	Port       int    `json:"port"`
	Domain     string `json:"domain"`
	URL        string `json:"url,omitempty"`
	AutoDeploy bool   `json:"auto_deploy"`
	Env        string `json:"env,omitempty"`
	Replicas   int    `json:"replicas"`
	MemoryMB   int    `json:"memory_mb"`
	CPUPercent int    `json:"cpu_percent"`
	RateLimit  int    `json:"rate_limit"`
	Kind       string `json:"kind"`
	Status     string `json:"status"` // idle | deploying | deployed | failed
	State      string `json:"state"`  // systemd state: active, inactive, failed…
	Deploying  bool   `json:"deploying"`
	LastDeploy string `json:"last_deploy,omitempty"`
	Node       string `json:"node"`              // server the app runs on: "" = the panel's own (docs/adr/0010)
	Edge       string `json:"edge"`              // where Nginx and SSL live: "" / "panel" (panel server) or "node" (app's remote server, docs/adr/0011)
	ClonedFrom string `json:"cloned_from"`       // source app when created as a ready-image clone (docs/adr/0011); "" otherwise
	Project    string `json:"project,omitempty"` // project the app belongs to; absent = none
	// Screen: an emulator or remote desktop (aba Tela). The install form warns when one already
	// runs on the chosen server: two of them rarely fit in the same memory.
	Screen bool `json:"screen,omitempty"`

	// From the last deploy's look at the repository.
	Monorepo     bool     `json:"monorepo"`                // the repository holds more than one project
	MonorepoApps []string `json:"monorepo_apps,omitempty"` // their folders
	MissingEnv   []string `json:"missing_env,omitempty"`   // variables the code needs and the app does not set
	OptionalEnv  []string `json:"optional_env,omitempty"`  // read with a default: may be left out
	PortNote     string   `json:"port_note,omitempty"`     // the last deploy found the app not listening on its PORT

	Domains     []DomainInfo `json:"extra_domains"`
	AuthUsers   []string     `json:"auth_users"`
	Maintenance bool         `json:"maintenance"`
	MaintTitle  string       `json:"maint_title,omitempty"`
	MaintText   string       `json:"maint_text,omitempty"`
	UploadMB    int          `json:"upload_mb"`
	ReadTimeout int          `json:"read_timeout"`

	AutoScale ScaleInfo `json:"autoscale"`

	// Docker apps only (runtime is "" for systemd). Registry passwords, build secrets and inline
	// compose content are never included.
	Runtime        string   `json:"runtime,omitempty"` // "" (systemd) or "docker"
	Source         string   `json:"source,omitempty"`  // image
	Image          string   `json:"image,omitempty"`
	ContainerPort  int      `json:"container_port,omitempty"`
	Dockerfile     string   `json:"dockerfile,omitempty"`      // source=dockerfile: path inside the repository ("" = Dockerfile)
	DockerContext  string   `json:"docker_context,omitempty"`  // source=dockerfile: build context inside the repository ("" = the root)
	BuildSecrets   []string `json:"build_secrets,omitempty"`   // names only, never the values
	ComposeFile    string   `json:"compose_file,omitempty"`    // source=compose: path inside the repository ("" = the usual names)
	ComposeInline  bool     `json:"compose_inline,omitempty"`  // the file was pasted in the panel (its text is never included)
	ComposeService string   `json:"compose_service,omitempty"` // entry service
	ComposePort    int      `json:"compose_port,omitempty"`    // entry service port inside the container
	Strategy       string   `json:"strategy,omitempty"`
	Publish        []string `json:"publish,omitempty"`        // raw TCP/UDP ports: [0.0.0.0:]HOST:CONTAINER[/udp]
	ActiveRelease  int      `json:"active_release,omitempty"` // version number in service
	ReleasesKept   int      `json:"releases_kept,omitempty"`
}

// DomainInfo is an extra domain of an app: served as an alias or redirected.
type DomainInfo struct {
	Name      string `json:"name"`
	To        string `json:"redirect_to,omitempty"`
	Permanent bool   `json:"permanent,omitempty"`
}

// ScaleInfo is the autoscale configuration of an app.
type ScaleInfo struct {
	Enabled bool `json:"enabled"`
	Min     int  `json:"min"`
	Max     int  `json:"max"`
	CPU     int  `json:"cpu"`
	Mem     int  `json:"mem"`
	OutCD   int  `json:"out_cd"`
	InCD    int  `json:"in_cd"`
}

// DBInfo is the JSON the panel serves at /api/databases. Passwords are never included: apps connect
// through the ${{nome.VARIAVEL}} references in Refs.
type DBInfo struct {
	Name     string   `json:"name"`
	Kind     string   `json:"kind"`
	Port     int      `json:"port"`
	Status   string   `json:"status"` // provisioning | ready | failed
	State    string   `json:"state"`
	Runtime  string   `json:"runtime"` // systemd | docker
	Image    string   `json:"image,omitempty"`
	Node     string   `json:"node"`              // server it runs on: "" = the panel's own (docs/adr/0010)
	Project  string   `json:"project,omitempty"` // project the database belongs to; absent = none
	Public   bool     `json:"public"`
	Schedule string   `json:"backup_schedule"`
	Created  string   `json:"created_at"`
	UsedBy   []string `json:"used_by"`
	Refs     []string `json:"refs"`
	// Engine version, its end-of-life warning ("ended" or "soon" with the date), the PostgreSQL
	// extensions turned on and the limits (0 = none).
	Version    string   `json:"version,omitempty"`
	EOL        string   `json:"eol,omitempty"`
	EOLDate    string   `json:"eol_date,omitempty"`
	Extensions []string `json:"extensions,omitempty"`
	MemoryMB   int      `json:"memory_mb"`
	CPUPercent int      `json:"cpu_percent"`
}

// TemplateInfo is the JSON the panel serves at /api/templates: one installable app.
type TemplateInfo struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Category    string   `json:"category"`
	Summary     string   `json:"summary"`
	Description string   `json:"description"`
	Version     string   `json:"version"`
	VersionHint string   `json:"version_hint"`
	Needs       []string `json:"needs"`
	Docs        string   `json:"docs"`
	After       string   `json:"after"`
	Source      string   `json:"source"`
	MemoryMB    int      `json:"memory_mb"`
	// Runtimes lists where the template can run (systemd, docker); the first is the default.
	Runtimes []string `json:"runtimes,omitempty"`
	// DockerVersion is the default image version of the container form.
	DockerVersion string `json:"docker_version,omitempty"`
	// Databases are the container databases an install creates along (postgres…).
	Databases []string `json:"databases,omitempty"`
	// Fields are the questions the install asks (answer with --field KEY=VALUE).
	Fields []TemplateField `json:"fields,omitempty"`
	// NeedsDomain is true when the app only works behind a domain with SSL.
	NeedsDomain bool `json:"needs_domain,omitempty"`
	// NeedsKVM is true for emulators: the server needs hardware virtualization (/dev/kvm).
	NeedsKVM bool `json:"needs_kvm,omitempty"`
}

// TemplateField is one question of a template install.
type TemplateField struct {
	Key     string `json:"key"`
	Label   string `json:"label"`
	Kind    string `json:"kind"`
	Default string `json:"default,omitempty"`
	Hint    string `json:"hint,omitempty"`
}

// CacheInfo is the JSON the panel serves at /api/cache: the shared build cache.
type CacheInfo struct {
	Dir   string      `json:"dir"`
	Total int64       `json:"total"`
	Items []CacheItem `json:"items"`
}

// CacheItem is the disk use of one tool's cache.
type CacheItem struct {
	Name  string `json:"name"`
	Label string `json:"label"`
	Bytes int64  `json:"bytes"`
}

// DockerInfo is the JSON the panel serves at /api/docker: the state of the Docker Engine the
// panel can use, the install job and the registry logins (without passwords).
type DockerInfo struct {
	Installed         bool           `json:"installed"`
	Running           bool           `json:"running"`
	Socket            string         `json:"socket"`
	Version           string         `json:"version"`
	APIVersion        string         `json:"api_version"`
	StorageDriver     string         `json:"storage_driver"`
	CgroupVersion     string         `json:"cgroup_version"`
	LiveRestore       bool           `json:"live_restore"`
	Containers        int            `json:"containers"`
	ContainersRunning int            `json:"containers_running"`
	Images            int            `json:"images"`
	Buildx            string         `json:"buildx"`
	Compose           string         `json:"compose"`
	BlockMetadata     bool           `json:"block_metadata"`
	Install           DockerInstall  `json:"install"`
	Registries        []RegistryInfo `json:"registries"`
	Warnings          []string       `json:"warnings"`
}

// DockerInstall is the state of the background Docker install job.
type DockerInstall struct {
	Running bool   `json:"running"`
	Error   string `json:"error"`
	Log     string `json:"log,omitempty"`
}

// RegistryInfo is a registry login. The password is never part of any response.
type RegistryInfo struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	Server   string `json:"server"`
	Username string `json:"username"`
	Used     int    `json:"used"` // apps that pull from it
}

// ReleaseInfo is one version of a Docker app, as /api/apps/{name}/releases serves it. The
// environment snapshot the panel keeps for a rollback is never included.
type ReleaseInfo struct {
	Seq         int    `json:"seq"`
	Created     string `json:"created"`
	Reason      string `json:"reason"`
	Commit      string `json:"commit,omitempty"` // first 7 characters
	CommitMsg   string `json:"commit_msg,omitempty"`
	Status      string `json:"status"` // building | failed | active | retired | pruned
	Image       string `json:"image,omitempty"`
	Active      bool   `json:"active"`
	CanRollback bool   `json:"can_rollback"` // finished, not in service, image kept
	Error       string `json:"error,omitempty"`
}

// NotifyInfo is the JSON the panel serves at /api/notify: a notification channel without its
// address or token.
type NotifyInfo struct {
	ID      int64    `json:"id"`
	Name    string   `json:"name"`
	Kind    string   `json:"kind"`
	Target  string   `json:"target"`
	Topics  []string `json:"topics"`
	Apps    []string `json:"apps"`
	Enabled bool     `json:"enabled"`
	Broken  bool     `json:"broken,omitempty"`
}

// BackupTargetInfo is the JSON the panel serves at /api/backup-targets: an S3 destination of the
// backups, without the secret key.
type BackupTargetInfo struct {
	ID        int64    `json:"id"`
	Name      string   `json:"name"`
	Endpoint  string   `json:"endpoint"`
	Region    string   `json:"region"`
	Bucket    string   `json:"bucket"`
	Prefix    string   `json:"prefix"`
	AccessKey string   `json:"access_key"`
	PathStyle bool     `json:"path_style"`
	Keep      int      `json:"keep"`
	Apps      []string `json:"apps"`
	DBs       []string `json:"dbs"`
	Broken    bool     `json:"broken,omitempty"`
}

// RemoteBackupInfo is one backup found at an S3 destination (/api/backup-targets/files).
type RemoteBackupInfo struct {
	File  string `json:"file"`
	Size  int64  `json:"size"`
	Time  string `json:"time"`
	Local bool   `json:"local"`
}

// JobInfo is a scheduled task of an app (/api/apps/{name}/jobs).
type JobInfo struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	Schedule string `json:"schedule"`
	Command  string `json:"command"`
	Service  string `json:"service,omitempty"`
	Enabled  bool   `json:"enabled"`
	Timeout  int    `json:"timeout"`
	Running  bool   `json:"running"`
	LastRun  string `json:"last_run,omitempty"` // RFC 3339; empty = never ran
	LastOK   bool   `json:"last_ok"`
	Next     string `json:"next,omitempty"` // RFC 3339, local time of the server
}

// JobRunInfo is one execution of a task (/apps/{name}/jobs/{id}/runs).
type JobRunInfo struct {
	ID      int64  `json:"id"`
	Started string `json:"started"`
	Ended   string `json:"ended,omitempty"`
	Exit    int    `json:"exit"`
	Running bool   `json:"running"`
	Output  string `json:"output"`
}
