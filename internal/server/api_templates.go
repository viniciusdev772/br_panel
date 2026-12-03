package server

import (
	"net/http"
	"slices"

	"github.com/viniciusdev772/br_panel/internal/templates"
)

// The install screen of the new interface needs more than /api/templates gives (the domain wording,
// the extra endpoints, the databases a question can pick). This read-only document carries it all;
// the install itself is still POST /templates/{id}.

type tplEndpointView struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Hint  string `json:"hint,omitempty"`
	Field string `json:"field"` // name of the form field that takes its domain
}

type tplFieldView struct {
	Key        string   `json:"key"`
	Name       string   `json:"name"` // form field name
	Label      string   `json:"label"`
	Hint       string   `json:"hint,omitempty"`
	Kind       string   `json:"kind"` // text | password | bool | database
	Default    string   `json:"default,omitempty"`
	Min        int      `json:"min,omitempty"`
	DBKinds    []string `json:"db_kinds,omitempty"`
	Options    []string `json:"options,omitempty"`     // existing databases of an accepted kind
	Optional   bool     `json:"optional,omitempty"`    // blank is fine: nothing is written
	Confirm    bool     `json:"confirm,omitempty"`     // must be ticked or the install is refused (opens ports to the internet)
	FromDomain bool     `json:"from_domain,omitempty"` // blank = the main domain without its first label
}

type tplView struct {
	ID             string            `json:"id"`
	Name           string            `json:"name"`
	Category       string            `json:"category"`
	Summary        string            `json:"summary"`
	Description    string            `json:"description"`
	Docs           string            `json:"docs,omitempty"`
	After          string            `json:"after,omitempty"`
	DomainLabel    string            `json:"domain_label,omitempty"`
	DomainHint     string            `json:"domain_hint,omitempty"`
	MainLabel      string            `json:"main_label,omitempty"`
	NeedsDomain    bool              `json:"needs_domain"`
	NeedsHTTPS     bool              `json:"needs_https"`
	Runtimes       []string          `json:"runtimes"`
	DefaultRuntime string            `json:"default_runtime"`
	SystemdVersion string            `json:"systemd_version,omitempty"`
	SystemdHint    string            `json:"systemd_hint,omitempty"`
	DockerVersion  string            `json:"docker_version,omitempty"`
	DockerHint     string            `json:"docker_hint,omitempty"`
	Image          string            `json:"image,omitempty"`
	Compose        bool              `json:"compose,omitempty"`
	Requires       []string          `json:"requires,omitempty"`
	Databases      []string          `json:"databases,omitempty"` // kinds created along (container runtime)
	MemoryMB       int               `json:"memory_mb,omitempty"`
	Endpoints      []tplEndpointView `json:"endpoints,omitempty"`
	PublicPorts    []int             `json:"public_ports,omitempty"` // ports opened to the whole internet (needs the Confirm question)
	Fields         []tplFieldView    `json:"fields,omitempty"`
}

type tplCatalog struct {
	Templates  []tplView `json:"templates"`
	Categories []string  `json:"categories"`
	// AutoDomain is true when the automatic address (domain "auto") can be made: the public IP is known.
	AutoDomain bool `json:"auto_domain"`
}

func (s *Server) templateView(t templates.Template) tplView {
	v := tplView{ID: t.ID, Name: t.Name, Category: t.Category, Summary: t.Summary, Description: t.Description, Docs: t.Docs, After: t.After,
		DomainLabel: t.DomainLabel, DomainHint: t.DomainHint, MainLabel: t.MainLabel, NeedsDomain: t.NeedsDomain, NeedsHTTPS: t.NeedsHTTPS,
		Runtimes: t.Runtimes(), DefaultRuntime: t.DefaultRuntime(), MemoryMB: t.MemoryMB}
	if t.HasSystemd() {
		v.SystemdVersion, v.SystemdHint, v.Requires = t.Version, t.VersionHint, t.Requires
	}
	if d := t.Docker; d != nil {
		v.DockerVersion, v.DockerHint, v.Image, v.Compose = d.Version, d.VersionHint, t.DockerImage(), d.Compose != ""
		for _, n := range d.Needs {
			v.Databases = append(v.Databases, n.Kind)
		}
	}
	if t.Docker != nil {
		for _, p := range t.Docker.Publish {
			v.PublicPorts = append(v.PublicPorts, p.Host)
		}
	}
	for _, e := range t.Endpoints() {
		v.Endpoints = append(v.Endpoints, tplEndpointView{ID: e.ID, Label: e.Label, Hint: e.Hint, Field: templates.EndpointField(e)})
	}
	for _, f := range t.Fields {
		fv := tplFieldView{Key: f.Key, Name: fieldName(f), Label: f.Label, Hint: f.Hint, Kind: f.KindOf(), Default: f.Default, Min: f.Min, DBKinds: f.DBKinds,
			Optional: f.Optional, Confirm: f.Confirm, FromDomain: f.FromDomain}
		if f.Key == jmapURLField {
			fv.Default = s.mailServerURL()
		}
		if fv.Kind == templates.FieldDatabase {
			for _, d := range s.store.ListDatabases() {
				if slices.Contains(f.DBKinds, d.Kind) {
					fv.Options = append(fv.Options, d.Name)
				}
			}
		}
		v.Fields = append(v.Fields, fv)
	}
	return v
}

func (s *Server) handleAPITemplateCatalog(w http.ResponseWriter, r *http.Request) {
	out := tplCatalog{Templates: []tplView{}, Categories: templates.Categories(), AutoDomain: s.autoBase() != ""}
	for _, t := range templates.All() {
		out.Templates = append(out.Templates, s.templateView(t))
	}
	writeJSON(w, out)
}
