package server

import (
	"net/http"
	"time"

	"github.com/viniciusdev772/br_panel/internal/dbengine"
)

// Read-only JSON for the database screens of the new interface (docs/adr/0009). Everything that
// changes state still goes through the existing POST handlers; nothing here reaches the shell.
//
// The password and every connection string that carries it are NOT part of dbDetail: they only
// leave the server through GET /api/v1/databases/{name}/secrets, which the screen calls when the
// user asks to see them.

// kindView is one engine of the "Criar banco" screen.
type kindView struct {
	Kind          string   `json:"kind"`
	Label         string   `json:"label"`
	Badge         string   `json:"badge"`
	Description   string   `json:"description"`
	Recommended   bool     `json:"recommended"`
	Installed     bool     `json:"installed"`
	Missing       string   `json:"missing,omitempty"`
	CanInstall    bool     `json:"can_install"`
	Installing    bool     `json:"installing"`
	InstallNote   string   `json:"install_note,omitempty"`
	Remote        bool     `json:"remote"`                 // can run on another server (every engine since MongoDB got its repository, docs/adr/0010)
	Docker        bool     `json:"docker"`                 // can run as a container
	DockerImage   string   `json:"docker_image,omitempty"` // default image, for the "Avançado" hint
	Version       string   `json:"version,omitempty"`      // installed on the host, when it is
	SuggestedName string   `json:"suggested_name"`         // a name no app or database uses
	Packages      []string `json:"packages,omitempty"`
	// Versions are the choices for a service on a server (PostgreSQL majors, Valkey/Redis); empty
	// when the engine has no choice there. DockerVersions are the choices for a container.
	Versions        []versionView        `json:"versions"`
	DockerVersions  []versionView        `json:"docker_versions"`
	Extensions      []dbengine.Extension `json:"extensions,omitempty"`       // PostgreSQL only
	ValkeyAvailable bool                 `json:"valkey_available,omitempty"` // Redis only: this server offers the Valkey package
}

type kindsResponse struct {
	Kinds       []kindView `json:"kinds"`
	DockerReady bool       `json:"docker_ready"`
}

// handleAPIDatabaseKinds lists the engines with what the screen needs to offer each one.
func (s *Server) handleAPIDatabaseKinds(w http.ResponseWriter, r *http.Request) {
	out := kindsResponse{Kinds: []kindView{}, DockerReady: s.dbm.DockerReady()}
	for _, k := range s.dbm.Kinds() {
		img, derr := dbengine.DockerImage(k.Kind, "")
		v := kindView{
			Kind: string(k.Kind), Label: k.Label, Badge: k.Badge, Description: k.Description,
			Recommended: k.Kind == dbengine.Postgres, Installed: k.Installed, Missing: k.Missing,
			CanInstall: k.CanInstall, Installing: k.Installing, InstallNote: k.InstallNote,
			Remote: true, Docker: derr == nil, SuggestedName: s.freeName(string(k.Kind)), Packages: k.Packages,
		}
		if derr == nil {
			v.DockerImage = img
		}
		v.Versions, v.DockerVersions = s.versionViews(k.Kind)
		if k.Kind == dbengine.Postgres {
			v.Extensions = dbengine.Extensions()
		}
		if k.Kind == dbengine.Redis {
			v.ValkeyAvailable = s.dbm.ValkeyAvailable(r.Context(), "")
		}
		if k.Installed {
			v.Version = s.dbm.Version(k.Kind)
		}
		out.Kinds = append(out.Kinds, v)
	}
	writeJSON(w, out)
}

type fwdView struct {
	Possible bool `json:"possible"`
	Active   bool `json:"active"`
	Port     int  `json:"port"`
}

type backupView struct {
	File string    `json:"file"`
	Size int64     `json:"size"`
	Time time.Time `json:"time"`
}

type connView struct {
	Label  string `json:"label"`
	Value  string `json:"value,omitempty"` // empty for secrets: see dbSecrets
	Secret bool   `json:"secret"`
}

type targetBrief struct {
	Name   string `json:"name"`
	Bucket string `json:"bucket"`
}

// dbDetail is the page of one database, without secrets.
type dbDetail struct {
	Name          string        `json:"name"`
	Kind          string        `json:"kind"`
	Label         string        `json:"label"`
	Badge         string        `json:"badge"`
	Version       string        `json:"version,omitempty"`
	Runtime       string        `json:"runtime"`
	Image         string        `json:"image,omitempty"`
	Node          string        `json:"node"`              // server it runs on: "" = the panel's own (docs/adr/0010)
	Project       string        `json:"project,omitempty"` // project it belongs to; absent = none
	Port          int           `json:"port"`
	Status        string        `json:"status"`
	State         string        `json:"state"`
	Public        bool          `json:"public"`
	Schedule      string        `json:"schedule"`
	Busy          string        `json:"busy,omitempty"` // "backup", "restauração"… running now
	Created       string        `json:"created"`
	UsedBy        []string      `json:"used_by"`
	Refs          []string      `json:"refs"` // ${{name.VAR}} for the panel's own apps
	Username      string        `json:"username"`
	Database      string        `json:"database,omitempty"`
	Host          string        `json:"host"`
	PublicHost    string        `json:"public_host,omitempty"`
	ContainerHost string        `json:"container_host,omitempty"` // name on the database's Docker network
	Connections   []connView    `json:"connections"`
	Forward       fwdView       `json:"forward"`
	Backups       []backupView  `json:"backups"`
	BackupTarget  string        `json:"backup_target"`
	Targets       []targetBrief `json:"targets"`
	// Engine, version and end of life (a fixed table; State is "ended", "soon" or empty).
	EngineLabel         string               `json:"engine_label"`
	EngineVersion       string               `json:"engine_version,omitempty"`
	EOLDate             string               `json:"eol_date,omitempty"`
	EOLState            string               `json:"eol,omitempty"`
	Extensions          []string             `json:"extensions"` // turned on
	ExtensionsAvailable []dbengine.Extension `json:"extensions_available,omitempty"`
	MemoryMB            int                  `json:"memory_mb"`
	CPUPercent          int                  `json:"cpu_percent"`
}

// handleAPIDatabase answers GET /api/v1/databases/{name}.
func (s *Server) handleAPIDatabase(w http.ResponseWriter, r *http.Request) {
	d, ok := s.dbFor(w, r)
	if !ok {
		return
	}
	spec, _ := dbengine.SpecOf(dbengine.Kind(d.Kind))
	out := dbDetail{
		Name: d.Name, Kind: d.Kind, Label: spec.Label, Badge: spec.Badge, Version: s.dbVersion(d),
		Runtime: dbRuntime(d), Image: d.Image, Port: d.Port, Status: d.Status, State: s.dbm.State(d),
		Public: d.Public, Schedule: d.BackupSchedule, Busy: s.dbm.Busy(d.Name), Created: d.CreatedAt.Format(time.RFC3339),
		UsedBy: s.appsUsing(d.Name), Refs: []string{}, Username: d.Username, Database: d.DBName, Host: dbengine.PrivateHost,
		Connections: []connView{}, Backups: []backupView{}, Targets: []targetBrief{}, BackupTarget: s.store.DatabaseBackupTarget(d.Name),
	}
	if out.UsedBy == nil {
		out.UsedBy = []string{}
	}
	out.Node, out.Project = d.Node, d.Project
	s.fillEngine(&out, d)
	if d.Node != "" { // the address other servers (and this panel) reach it at
		out.Host = s.dbm.NodeIP(d.Node)
	}
	for _, n := range dbengine.VarNames(d) {
		out.Refs = append(out.Refs, "${{"+d.Name+"."+n+"}}")
	}
	if d.Public {
		out.PublicHost = s.dbm.PublicHost()
	}
	if dbRuntime(d) == "docker" {
		out.ContainerHost = d.Name
	}
	for _, c := range s.dbm.Connections(d) {
		cv := connView{Label: c.Label, Secret: c.Secret}
		if !c.Secret {
			cv.Value = c.Value
		}
		out.Connections = append(out.Connections, cv)
	}
	f := s.dbm.ForwardState(d)
	out.Forward = fwdView{Possible: f.Possible, Active: f.Active, Port: f.Port}
	for _, b := range s.dbm.Backups(d.Name) {
		out.Backups = append(out.Backups, backupView{File: b.File, Size: b.Size, Time: b.Time})
	}
	for _, t := range s.store.ListBackupTargets() {
		out.Targets = append(out.Targets, targetBrief{Name: t.Name, Bucket: t.Bucket})
	}
	writeJSON(w, out)
}

// dbSecrets is what "mostrar" reveals: the connection strings that carry the password, and the
// console command.
type dbSecrets struct {
	Password    string     `json:"password"`
	Connections []connView `json:"connections"`
	Console     string     `json:"console"`
}

// handleAPIDatabaseSecrets answers GET /api/v1/databases/{name}/secrets. Session only (protected),
// never cached, and the values are not logged anywhere.
func (s *Server) handleAPIDatabaseSecrets(w http.ResponseWriter, r *http.Request) {
	d, ok := s.dbFor(w, r)
	if !ok {
		return
	}
	out := dbSecrets{Password: d.Password, Connections: []connView{}, Console: s.dbm.ConsoleCommand(d)}
	for _, c := range s.dbm.Connections(d) {
		if c.Secret {
			out.Connections = append(out.Connections, connView{Label: c.Label, Value: c.Value, Secret: true})
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, out)
}
