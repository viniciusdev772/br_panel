package server

import (
	"cmp"
	"context"
	"errors"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/viniciusdev772/br_panel/internal/cli"
	"github.com/viniciusdev772/br_panel/internal/dbengine"
	"github.com/viniciusdev772/br_panel/internal/store"
	"github.com/viniciusdev772/br_panel/internal/validate"
)

type cliKey struct{}

// viaCLI is true only for requests that arrived on the CLI socket: serveCLI is the one place that
// sets it, so a browser request can never claim it.
func viaCLI(r *http.Request) bool { return r.Context().Value(cliKey{}) != nil }

// cliHandler is the whole panel as seen from the CLI socket.
func (s *Server) cliHandler() http.Handler {
	h := s.routes()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), cliKey{}, true)))
	})
}

// serveCLI listens on DataDir/brpanel.sock until ctx ends.
func (s *Server) serveCLI(ctx context.Context) {
	path := filepath.Join(s.cfg.DataDir, cli.SocketName)
	_ = os.Remove(path) // left by a previous run
	ln, err := net.Listen("unix", path)
	if err != nil {
		log.Printf("CLI desativada (socket %s): %v", path, err)
		return
	}
	// Between Listen and Chmod the file is still created by root with the umask applied (no write
	// bit for other users, which is what connecting needs), and the data directory is not listable.
	if err := os.Chmod(path, 0o600); err != nil {
		log.Printf("CLI desativada (chmod %s): %v", path, err)
		_ = ln.Close()
		return
	}
	hs := &http.Server{Handler: s.cliHandler(), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 30 * time.Second, WriteTimeout: 2 * time.Minute}
	go func() {
		<-ctx.Done()
		_ = hs.Close()
	}()
	if err := hs.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Printf("CLI: %v", err)
	}
	_ = os.Remove(path)
}

// ---- JSON read routes (also used by the CLI) ----

func (s *Server) appInfo(a store.App) cli.AppInfo {
	info := cli.AppInfo{
		Name: a.Name, Repo: a.Repo, Branch: a.Branch, RootDir: a.RootDir, WatchPaths: a.WatchPaths, BuildCmd: a.BuildCmd, StartCmd: a.StartCmd, Port: a.Port,
		Domain: a.Domain, AutoDeploy: a.AutoDeploy, Env: a.Env, Replicas: a.Replicas, MemoryMB: a.MemoryMB,
		CPUPercent: a.CPUPercent, RateLimit: a.RateLimit, Kind: a.Kind, Status: a.Status,
		State: s.dep.State(a), Deploying: a.Deploying(), Node: a.Node, Edge: a.Edge, ClonedFrom: a.ClonedFrom, Project: a.Project,
		Domains: []cli.DomainInfo{}, AuthUsers: []string{},
		Maintenance: a.Web.Maintenance, MaintTitle: a.Web.MaintTitle, MaintText: a.Web.MaintText,
		UploadMB: a.Web.MaxBodyMB, ReadTimeout: a.Web.ReadTimeout,
		AutoScale: cli.ScaleInfo{Enabled: a.AutoScale.Enabled, Min: a.AutoScale.Min, Max: a.AutoScale.Max, CPU: a.AutoScale.TargetCPU,
			Mem: a.AutoScale.TargetMem, OutCD: a.AutoScale.OutCooldown, InCD: a.AutoScale.InCooldown},
	}
	_, info.Screen = screenOf(a)
	if a.Domain != "" {
		info.URL = "https://" + a.Domain
	}
	if a.IsDocker() {
		info.Runtime, info.Source, info.Image = a.Runtime, a.Docker.Source, a.Docker.Image
		info.ContainerPort, info.Strategy = a.Docker.ContainerPort, cmp.Or(a.Docker.Strategy, store.DockerStrategyBlueGreen)
		info.Dockerfile, info.DockerContext, info.BuildSecrets = a.Docker.Dockerfile, a.Docker.Context, a.Docker.BuildSecrets
		info.ComposeFile, info.ComposeInline = a.Docker.ComposeFile, a.Docker.ComposeInline != ""
		info.ComposeService, info.ComposePort = a.Docker.ComposeService, a.Docker.ComposePort
		for _, p := range a.Docker.Publish {
			info.Publish = append(info.Publish, validate.Published{HostIP: p.IP(), Host: p.Host, Container: p.Container, Proto: p.Protocol()}.String())
		}
		if rel, ok := s.store.ActiveRelease(a.Name); ok {
			info.ActiveRelease = rel.Seq
		}
		for _, r := range s.store.ListReleases(a.Name, 0) { // kept = still has its image (or model); pruned rows are history
			if r.Status != store.ReleasePruned && r.Status != store.ReleaseFailed {
				info.ReleasesKept++
			}
		}
	}
	scan := s.dep.RepoScan(a.Name)
	info.Monorepo = scan.Monorepo
	for _, c := range scan.Apps {
		info.MonorepoApps = append(info.MonorepoApps, c.Path)
	}
	info.PortNote = s.dep.PortNote(a.Name)
	missing, optional := s.dep.MissingEnv(a)
	for _, v := range missing {
		info.MissingEnv = append(info.MissingEnv, v.Name)
	}
	for _, v := range optional {
		info.OptionalEnv = append(info.OptionalEnv, v.Name)
	}
	if !a.LastDeploy.IsZero() {
		info.LastDeploy = a.LastDeploy.Format(time.RFC3339)
	}
	for _, d := range a.Web.Domains {
		info.Domains = append(info.Domains, cli.DomainInfo{Name: d.Name, To: d.To, Permanent: d.Permanent})
	}
	for _, u := range a.Web.Users {
		info.AuthUsers = append(info.AuthUsers, u.Name) // names only, never the hash
	}
	return info
}

func (s *Server) handleAPIApps(w http.ResponseWriter, r *http.Request) {
	out := []cli.AppInfo{}
	for _, a := range s.store.List() {
		info := s.appInfo(a)
		// The list feeds the overview, which polls it: the variables (passwords, tokens) of every
		// app do not belong there. They leave through /api/apps/{name} (the CLI's `apps env`) and
		// /api/v1/apps/{name}/secrets, one app at a time and only when asked.
		info.Env = ""
		out = append(out, info)
	}
	writeJSON(w, out)
}

func (s *Server) handleAPIApp(w http.ResponseWriter, r *http.Request) {
	if a, ok := s.appFor(w, r); ok {
		writeJSON(w, s.appInfo(a))
	}
}

func (s *Server) handleAPIDatabases(w http.ResponseWriter, r *http.Request) {
	out := []cli.DBInfo{}
	for _, d := range s.store.ListDatabases() {
		out = append(out, s.dbInfo(d))
	}
	writeJSON(w, out)
}

// dbInfo is one database as /api/databases (and the project page) show it.
func (s *Server) dbInfo(d store.Database) cli.DBInfo {
	info := cli.DBInfo{Name: d.Name, Kind: d.Kind, Port: d.Port, Status: d.Status, State: s.dbm.State(d), Runtime: dbRuntime(d), Image: d.Image, Node: d.Node,
		Project: d.Project, Public: d.Public, Schedule: d.BackupSchedule, Created: d.CreatedAt.Format(time.RFC3339), UsedBy: s.appsUsing(d.Name), Refs: []string{}}
	for _, n := range dbengine.VarNames(d) {
		info.Refs = append(info.Refs, "${{"+d.Name+"."+n+"}}")
	}
	if info.UsedBy == nil {
		info.UsedBy = []string{}
	}
	e := s.dbm.DescribeEngine(d, time.Now())
	info.Version, info.EOL, info.EOLDate = strings.TrimSpace(e.Label+" "+e.Version), e.State, e.Date
	info.Extensions, info.MemoryMB, info.CPUPercent = dbengine.SplitExtensions(d.Extensions), d.MemoryMB, d.CPUPercent
	return info
}

// ---- the guide for agents ----

func (s *Server) handleCLIGuide(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	if r.URL.Query().Get("download") == "1" {
		w.Header().Set("Content-Disposition", `attachment; filename="brpanel-guia-para-agentes.txt"`)
	}
	_, _ = w.Write([]byte(cli.Guide()))
}
