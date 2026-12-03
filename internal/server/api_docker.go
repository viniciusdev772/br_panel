package server

import (
	"io"
	"net/http"

	"github.com/viniciusdev772/br_panel/internal/docker"
)

// Docker screen of the new interface (Configurações > Docker). Everything it shows already has a
// JSON read (/api/docker, /api/docker/containers|images|volumes|networks|df|exposure); the two reads
// below fill the gaps the classic template got from the page itself: the stored docker_* settings
// and the daemon.json preview. Changes still go through the existing POST /docker/* routes.

// dockerSettingsView is the "Ajustes do painel" form: what is stored (empty = default) and the value
// the panel actually uses, so the screen can show the default as a hint. No secret in it.
type dockerSettingsView struct {
	Socket        string          `json:"socket"`
	KeepReleases  string          `json:"keep_releases"`
	HealthTimeout string          `json:"health_timeout"`
	DrainSeconds  string          `json:"drain_seconds"`
	PidsLimit     string          `json:"pids_limit"`
	MaxBuilds     string          `json:"max_builds"`
	Prune         string          `json:"prune"` // off | daily | weekly
	PruneHours    string          `json:"prune_hours"`
	ImagePrefix   string          `json:"image_prefix"`
	HostSubnet    string          `json:"host_subnet"`
	BlockMetadata bool            `json:"block_metadata"`
	Effective     dockerEffective `json:"effective"`
}

type dockerEffective struct {
	Socket        string `json:"socket"`
	KeepReleases  int    `json:"keep_releases"`
	HealthTimeout int    `json:"health_timeout"`
	DrainSeconds  int    `json:"drain_seconds"`
	PidsLimit     int    `json:"pids_limit"`
	MaxBuilds     int    `json:"max_builds"`
	Prune         string `json:"prune"`
	PruneHours    int    `json:"prune_hours"`
}

func (s *Server) handleAPIDockerSettings(w http.ResponseWriter, r *http.Request) {
	set := s.settings()
	prune := set.DockerPrune
	if prune == "" {
		prune = "weekly"
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, dockerSettingsView{
		Socket: set.DockerSocket, KeepReleases: set.DockerKeepReleases, HealthTimeout: set.DockerHealthTimeout,
		DrainSeconds: set.DockerDrainSeconds, PidsLimit: set.DockerPidsLimit, MaxBuilds: set.DockerMaxBuilds,
		Prune: prune, PruneHours: set.DockerPruneHours, ImagePrefix: set.DockerImagePrefix,
		HostSubnet: set.DockerHostSubnet, BlockMetadata: set.DockerBlocksMetadata(),
		Effective: dockerEffective{
			Socket: set.DockerSocketPath(), KeepReleases: set.DockerKeepReleasesN(), HealthTimeout: set.DockerHealthTimeoutN(),
			DrainSeconds: set.DockerDrainSecondsN(), PidsLimit: set.DockerPidsLimitN(), MaxBuilds: set.DockerMaxBuildsN(),
			Prune: set.DockerPruneMode(), PruneHours: set.DockerPruneHoursN(),
		},
	})
}

// dockerDaemonPreview is what "Ver mudanças" of the daemon.json card shows. Reading it changes
// nothing on the host.
type dockerDaemonPreview struct {
	Changes  []string `json:"changes"`
	Reload   []string `json:"reload"`  // applied at once with a reload
	Restart  []string `json:"restart"` // wait for the next Docker restart
	Text     string   `json:"text"`    // the merged file
	PoolBase string   `json:"pool_base,omitempty"`
	Uptodate bool     `json:"uptodate"` // nothing to add
}

// handleAPIDockerDaemon previews the merge POST /docker/daemon would apply (mirror=1, pool=1).
func (s *Server) handleAPIDockerDaemon(w http.ResponseWriter, r *http.Request) {
	d := s.daemonApply(io.Discard)
	cur, err := d.Read()
	if err != nil {
		writeJSONStatus(w, http.StatusUnprocessableEntity, result{Error: "Não consegui ler o daemon.json: " + err.Error()})
		return
	}
	opts := docker.DaemonOpts{Mirror: r.URL.Query().Get("mirror") == "1", KeepGB: docker.KeepStorageGB("/var/lib")}
	out := dockerDaemonPreview{Changes: []string{}, Reload: []string{}, Restart: []string{}}
	if r.URL.Query().Get("pool") == "1" {
		if p, ok := docker.PickPool(docker.HostPrefixes()); ok {
			opts.Pool, out.PoolBase = p, p.String()
		}
	}
	merged, changes, err := docker.MergeDaemonConfig(cur, docker.WantedDaemonConfig(opts))
	if err != nil {
		writeJSONStatus(w, http.StatusUnprocessableEntity, result{Error: err.Error()})
		return
	}
	if len(changes) == 0 {
		out.Uptodate = true
		writeJSON(w, out)
		return
	}
	out.Changes, out.Text = changes, string(merged)
	rel, rst := docker.ClassifyChanges(changes)
	if rel != nil {
		out.Reload = rel
	}
	if rst != nil {
		out.Restart = rst
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, out)
}
