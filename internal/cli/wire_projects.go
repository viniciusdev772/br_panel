package cli

// ProjectInfo is one project of GET /api/v1/projects: its services by name and how many of them
// are running (state active) or failing (state failed, or a failed deploy/provisioning that left
// nothing running).
type ProjectInfo struct {
	Name        string   `json:"name"`
	Title       string   `json:"title"`
	Description string   `json:"description"`
	Created     string   `json:"created_at"` // RFC 3339
	Apps        []string `json:"apps"`
	Databases   []string `json:"databases"`
	Running     int      `json:"running"`
	Failing     int      `json:"failing"`
}

// ProjectServices names the apps and databases of a group.
type ProjectServices struct {
	Apps      []string `json:"apps"`
	Databases []string `json:"databases"`
}

// ProjectList is GET /api/v1/projects: every project and the services that belong to none.
type ProjectList struct {
	Projects   []ProjectInfo   `json:"projects"`
	Unassigned ProjectServices `json:"unassigned"`
}

// ProjectDetail is GET /api/v1/projects/{name}: the project with its services in the shapes of
// /api/apps and /api/databases (app variables are left out, as in the app page).
type ProjectDetail struct {
	Name        string    `json:"name"`
	Title       string    `json:"title"`
	Description string    `json:"description"`
	Created     string    `json:"created_at"`
	Apps        []AppInfo `json:"apps"`
	Databases   []DBInfo  `json:"databases"`
	Running     int       `json:"running"`
	Failing     int       `json:"failing"`
}
