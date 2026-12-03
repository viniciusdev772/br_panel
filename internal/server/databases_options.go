package server

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/viniciusdev772/br_panel/internal/dbengine"
	"github.com/viniciusdev772/br_panel/internal/store"
)

// Version, extensions and limits of a database (docs/adr/0010 keeps them the same on any server).
// The two POST routes below answer like the other database actions: a redirect with ?msg= that the
// CLI, the JSON layer and the classic flow all read.

// versionView is one entry of the version picker of the create screen.
type versionView struct {
	Value     string `json:"value"`
	Label     string `json:"label"`
	Default   bool   `json:"default"`
	Installed bool   `json:"installed"` // the programs of this version are on this server (services only)
	EOLDate   string `json:"eol_date,omitempty"`
	EOL       string `json:"eol,omitempty"` // "ended" or "soon"
}

// versionViews lists the native and the container versions of a kind.
func (s *Server) versionViews(k dbengine.Kind) (native, container []versionView) {
	now := time.Now()
	native, container = []versionView{}, []versionView{}
	for _, o := range dbengine.VersionOptions(k, "systemd", now) {
		native = append(native, versionView{Value: o.Value, Label: o.Label, Default: o.Default, Installed: s.dbm.VersionInstalled(k, o.Value),
			EOLDate: o.EOL, EOL: o.EOLState})
	}
	for _, o := range dbengine.VersionOptions(k, store.RuntimeDocker, now) {
		container = append(container, versionView{Value: o.Value, Label: o.Label, Default: o.Default, EOLDate: o.EOL, EOL: o.EOLState})
	}
	return native, container
}

// fillEngine adds the engine, its end-of-life warning, the extensions and the limits to a detail.
func (s *Server) fillEngine(out *dbDetail, d store.Database) {
	e := s.dbm.DescribeEngine(d, time.Now())
	out.EngineLabel, out.EngineVersion, out.EOLDate, out.EOLState = e.Label, e.Version, e.Date, e.State
	out.Extensions = dbengine.SplitExtensions(d.Extensions)
	if out.Extensions == nil {
		out.Extensions = []string{}
	}
	if dbengine.Kind(d.Kind) == dbengine.Postgres {
		out.ExtensionsAvailable = dbengine.Extensions()
	}
	out.MemoryMB, out.CPUPercent = d.MemoryMB, d.CPUPercent
}

// formInt reads an optional whole number ("" is 0); ok is false for text that is not one.
func formInt(r *http.Request, key string) (n int, ok bool) {
	v := strings.TrimSpace(r.PostFormValue(key))
	if v == "" {
		return 0, true
	}
	n, err := strconv.Atoi(v)
	return n, err == nil && n >= 0
}

// handleDBExtension turns a PostgreSQL extension on (POST /databases/{name}/extensions).
func (s *Server) handleDBExtension(w http.ResponseWriter, r *http.Request) {
	d, ok := s.dbFor(w, r)
	if !ok {
		return
	}
	flash := func(msg string) {
		http.Redirect(w, r, "/databases/"+d.Name+"?msg="+url.QueryEscape(msg)+"#extensoes", http.StatusSeeOther)
	}
	if err := checkDatabaseNodeUnchanged(r, d); err != nil {
		flash("Falha: " + err.Error())
		return
	}
	note, err := s.dbm.EnableExtension(d.Name, strings.TrimSpace(r.PostFormValue("extension")))
	if err != nil {
		flash("Falha: " + err.Error())
		return
	}
	msg := "Ligando a extensão; acompanhe no log do banco."
	if note != "" {
		msg += " " + note
	}
	flash(msg)
}

// handleDBLimits sets the memory and CPU limits (POST /databases/{name}/limits). The database
// restarts to apply them.
func (s *Server) handleDBLimits(w http.ResponseWriter, r *http.Request) {
	d, ok := s.dbFor(w, r)
	if !ok {
		return
	}
	flash := func(msg string) {
		http.Redirect(w, r, "/databases/"+d.Name+"?msg="+url.QueryEscape(msg)+"#configuracoes", http.StatusSeeOther)
	}
	if err := checkDatabaseNodeUnchanged(r, d); err != nil {
		flash("Falha: " + err.Error())
		return
	}
	mem, ok1 := formInt(r, "memory_mb")
	cpu, ok2 := formInt(r, "cpu_percent")
	if !ok1 || !ok2 {
		flash("Falha: memória e CPU precisam ser números inteiros (0 = sem limite).")
		return
	}
	if err := s.dbm.SetLimits(d.Name, mem, cpu); err != nil {
		flash("Falha: " + err.Error())
		return
	}
	flash("Limites salvos. O banco vai reiniciar para aplicá-los; as conexões abertas caem por alguns segundos.")
}
