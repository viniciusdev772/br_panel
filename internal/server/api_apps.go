package server

import (
	"cmp"
	"net/http"
	"time"

	"github.com/viniciusdev772/br_panel/internal/cli"
	"github.com/viniciusdev772/br_panel/internal/deploy"
	"github.com/viniciusdev772/br_panel/internal/store"
	"github.com/viniciusdev772/br_panel/internal/systemd"
	"github.com/viniciusdev772/br_panel/internal/validate"
	"github.com/viniciusdev772/br_panel/internal/volume"
)

// Read-only JSON for the project page of the new interface (docs/adr/0009): what only the classic
// template had (access links, storage, releases, tasks, destinations). Every change still goes through
// the existing POST handlers.
//
// The values of the variables and the secret logins of a template are NOT part of appDetail: they
// only leave the server through GET /api/v1/apps/{name}/secrets, which the screen calls when the
// user asks to see or edit them. The embedded cli.AppInfo is sent with Env cleared.

type accessView struct {
	Label string `json:"label"`
	URL   string `json:"url,omitempty"`
	Local string `json:"local,omitempty"`
	Note  string `json:"note,omitempty"`
}

type loginView struct {
	Label  string `json:"label"`
	Value  string `json:"value,omitempty"` // empty for secrets: see appSecrets
	Secret bool   `json:"secret"`
}

type dbVarsView struct {
	DB    string   `json:"db"`
	Kind  string   `json:"kind"`
	Badge string   `json:"badge"`
	Refs  []string `json:"refs"`
}

type mountView struct {
	ID     int64  `json:"id"`
	Name   string `json:"name"`
	Kind   string `json:"kind"` // volume | bind | file
	Source string `json:"source,omitempty"`
	Target string `json:"target"`
	// Host is where the files really are on this server, so a person can find them over SSH;
	// empty for an app on another server (its data folder is that server's).
	Host string `json:"host,omitempty"`
	// Env is the variable that carries the path to the app ($VOLUME_<NAME>).
	Env string `json:"env,omitempty"`
}

// dockerView is the container configuration the Settings tab edits. Registry passwords, build
// secret values and inline files never leave the panel (only their names).
type dockerView struct {
	Registry   string   `json:"registry,omitempty"`
	Command    string   `json:"cmd,omitempty"`
	User       string   `json:"user,omitempty"`
	HealthPath string   `json:"health_path,omitempty"`
	HealthHost string   `json:"health_host,omitempty"`
	HealthAny  bool     `json:"health_any,omitempty"`
	Hardening  string   `json:"hardening"` // standard | strict | permissive
	CapAdd     []string `json:"cap_add"`
	ReadOnly   bool     `json:"read_only,omitempty"`
	Target     string   `json:"target,omitempty"`
	BuildArgs  string   `json:"build_args,omitempty"` // not secret: they stay in the image history
	Pull       bool     `json:"pull,omitempty"`
	Inline     bool     `json:"dockerfile_inline,omitempty"` // the Dockerfile was pasted in the panel
}

type siteDomainView struct {
	Name      string `json:"name"`
	To        string `json:"to,omitempty"`
	Permanent bool   `json:"permanent,omitempty"`
	Port      int    `json:"container_port,omitempty"` // container port it opens (Docker)
	Label     string `json:"label,omitempty"`
	SSL       bool   `json:"ssl"`
}

type volumeBackupView struct {
	File string    `json:"file"`
	Size int64     `json:"size"`
	Time time.Time `json:"time"`
}

type taskRunView struct {
	Started string `json:"started"`
	Ended   string `json:"ended,omitempty"`
	Running bool   `json:"running"`
	Exit    int    `json:"exit"`
	Output  string `json:"output,omitempty"`
}

type taskView struct {
	cli.JobInfo
	Runs []taskRunView `json:"runs"`
}

// appDetail is the project page, without secrets.
type appDetail struct {
	cli.AppInfo
	Badge          string             `json:"badge"`
	SSL            bool               `json:"ssl"`
	Address        string             `json:"address,omitempty"` // full address of the main domain, with the scheme that works
	AutoAddress    bool               `json:"auto_address"`      // sslip.io: HTTP only
	Info           serviceView        `json:"service"`
	EnvKeys        []string           `json:"env_keys"`
	Access         []accessView       `json:"access"`
	Guide          string             `json:"guide,omitempty"`
	Logins         []loginView        `json:"logins"`
	DBVars         []dbVarsView       `json:"db_vars"`
	Mounts         []mountView        `json:"mounts"`
	Docker         *dockerView        `json:"docker,omitempty"` // Docker apps only
	Screen         bool               `json:"screen,omitempty"` // shows its screen inside the panel (aba Tela, screen.go)
	VolumeBackups  []volumeBackupView `json:"volume_backups"`
	VolumeSchedule string             `json:"volume_schedule"`
	VolumeBusy     string             `json:"volume_busy,omitempty"`
	BackupTarget   string             `json:"backup_target"`
	Targets        []appTargetBrief   `json:"targets"`
	SiteDomains    []siteDomainView   `json:"site_domains"`
	Releases       []cli.ReleaseInfo  `json:"releases"`
	Template       string             `json:"template,omitempty"` // id of the one-click template the app came from
	HookOn         bool               `json:"hook_on"`
	HookBase       string             `json:"hook_base"`
	Tasks          []taskView         `json:"tasks"`
}

// appTargetBrief is a backup destination to pick from.
type appTargetBrief struct {
	Name   string `json:"name"`
	Bucket string `json:"bucket"`
}

type serviceView struct {
	State    string `json:"state"`
	Restarts int    `json:"restarts"`
	Uptime   int64  `json:"uptime"` // seconds, 0 when not running
}

// appData is what the project page shows, gathered from the store, the deployer and the settings.
type appData struct {
	State          string
	Info           systemd.ServiceInfo
	SSL            bool
	Bdg            badge
	Guide          string
	Creds          []credView
	Access         []accessLink
	VarGroups      []varGroup
	Mounts         []store.Mount
	VolumeBackups  []volume.Info
	VolumeSchedule string
	VolumeBusy     string
	Releases       []store.Release // docker apps: the versions, newest first
	HookOn         bool
	Jobs           []jobView
}

func (s *Server) appPage(a store.App) appData {
	st := s.dep.Status(a)
	var releases []store.Release
	if a.IsDocker() {
		releases = s.store.ListReleases(a.Name, 50)
	}
	return appData{
		State: st.State, Info: st.Info, Releases: releases,
		SSL: a.Domain != "" && deploy.NginxFromSettings(s.settings()).HasCert(a.Domain), VarGroups: s.varGroups(), Bdg: appBadge(a.Kind),
		Mounts: s.store.ListMounts(a.Name), VolumeBackups: s.dep.VolumeBackups(a.Name),
		VolumeSchedule: s.store.VolumeBackup(a.Name), VolumeBusy: s.dep.VolumeBusy(a.Name),
		HookOn: s.store.HasDeployToken(a.Name), Jobs: s.jobViews(a), Access: s.accessLinks(a), Guide: appGuide(a), Creds: appCredentials(a),
	}
}

// handleAPIAppDetail answers GET /api/v1/apps/{name}.
func (s *Server) handleAPIAppDetail(w http.ResponseWriter, r *http.Request) {
	a, ok := s.appFor(w, r)
	if !ok {
		return
	}
	p := s.appPage(a)
	mgr := deploy.NginxFromSettings(s.settings())
	info := s.appInfo(a)
	info.Env = "" // values leave only through /secrets
	out := appDetail{
		AppInfo: info, Badge: p.Bdg.Text, SSL: p.SSL, AutoAddress: validate.IsAutoDomain(a.Domain),
		Info:    serviceView{State: p.State, Restarts: p.Info.Restarts, Uptime: p.Info.Uptime},
		EnvKeys: []string{}, Access: []accessView{}, Guide: p.Guide, Logins: []loginView{}, DBVars: []dbVarsView{},
		Mounts: []mountView{}, VolumeBackups: []volumeBackupView{}, VolumeSchedule: p.VolumeSchedule, VolumeBusy: p.VolumeBusy,
		Targets: []appTargetBrief{}, SiteDomains: []siteDomainView{}, Releases: []cli.ReleaseInfo{}, Tasks: []taskView{},
		HookOn: p.HookOn, HookBase: s.hookBase(r),
	}
	if t, ok := appTemplate(a); ok {
		out.Template = t.ID
	}
	if a.Domain != "" {
		scheme := "http://"
		if p.SSL {
			scheme = "https://"
		}
		out.Address = scheme + a.Domain
	}
	if pairs, err := validate.ParseEnv(a.Env); err == nil {
		for _, kv := range pairs {
			out.EnvKeys = append(out.EnvKeys, kv[0])
		}
	}
	for _, l := range p.Access {
		out.Access = append(out.Access, accessView{Label: l.Label, URL: l.URL, Local: l.Local, Note: l.Note})
	}
	for _, c := range p.Creds {
		v := loginView{Label: c.Label, Secret: c.Secret}
		if !c.Secret {
			v.Value = c.Value
		}
		out.Logins = append(out.Logins, v)
	}
	for _, g := range p.VarGroups {
		v := dbVarsView{DB: g.DB, Kind: g.Kind, Badge: g.Badge, Refs: []string{}}
		for _, x := range g.Vars {
			v.Refs = append(v.Refs, x.Ref)
		}
		out.DBVars = append(out.DBVars, v)
	}
	for _, m := range p.Mounts {
		v := mountView{ID: m.ID, Name: m.Name, Kind: m.Kind, Source: m.Source, Target: m.Target, Env: validate.MountEnvName(m.Name)}
		if a.Node == "" {
			switch m.Kind {
			case store.MountVolume:
				v.Host = s.dep.Paths.VolumeDir(a.Name, m.Name)
			case store.MountBind:
				v.Host = m.Source
			case store.MountFile:
				v.Host = s.dep.Paths.FileMount(a.Name, m.ID)
			}
		}
		out.Mounts = append(out.Mounts, v)
	}
	_, out.Screen = screenOf(a)
	if a.IsDocker() {
		sp := a.Docker
		out.Docker = &dockerView{Registry: sp.Registry, Command: sp.Command, User: sp.User, HealthPath: sp.HealthPath, HealthHost: sp.HealthHost,
			HealthAny: sp.HealthAny, Hardening: cmp.Or(sp.Hardening, "standard"), CapAdd: append([]string{}, sp.CapAdd...), ReadOnly: sp.ReadOnly,
			Target: sp.Target, BuildArgs: sp.BuildArgs, Pull: sp.Pull, Inline: sp.DockerfileInline != ""}
	}
	for _, b := range p.VolumeBackups {
		out.VolumeBackups = append(out.VolumeBackups, volumeBackupView{File: b.File, Size: b.Size, Time: b.Time})
	}
	for _, t := range s.targetViews() {
		out.Targets = append(out.Targets, appTargetBrief{Name: t.Name, Bucket: t.Bucket})
	}
	out.BackupTarget = s.store.AppBackupTarget(a.Name)
	for _, d := range a.Web.Domains {
		out.SiteDomains = append(out.SiteDomains, siteDomainView{Name: d.Name, To: d.To, Permanent: d.Permanent, Port: a.PortTarget(d), Label: d.Label, SSL: d.To == "" && mgr.HasCert(d.Name)})
	}
	if a.IsDocker() {
		for _, rel := range p.Releases {
			out.Releases = append(out.Releases, releaseInfo(rel, a.Docker.Source == "compose"))
		}
	}
	for _, v := range p.Jobs {
		t := taskView{JobInfo: jobInfo(v), Runs: []taskRunView{}}
		for _, run := range v.Runs {
			rv := taskRunView{Started: run.Started.Format(time.RFC3339), Running: run.Running(), Exit: run.Exit, Output: run.Output}
			if !run.Ended.IsZero() {
				rv.Ended = run.Ended.Format(time.RFC3339)
			}
			t.Runs = append(t.Runs, rv)
		}
		out.Tasks = append(out.Tasks, t)
	}
	writeJSON(w, out)
}

// appSecrets is what the page only asks for when the user wants to see or edit it.
type appSecrets struct {
	Env    string      `json:"env"`
	Logins []loginView `json:"logins"`
}

// handleAPIAppSecrets answers GET /api/v1/apps/{name}/secrets: the variables (which may hold
// passwords and tokens) and the logins of a template.
func (s *Server) handleAPIAppSecrets(w http.ResponseWriter, r *http.Request) {
	a, ok := s.appFor(w, r)
	if !ok {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	out := appSecrets{Env: a.Env, Logins: []loginView{}}
	for _, c := range appCredentials(a) {
		out.Logins = append(out.Logins, loginView{Label: c.Label, Value: c.Value, Secret: c.Secret})
	}
	writeJSON(w, out)
}
