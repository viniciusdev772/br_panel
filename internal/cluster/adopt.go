package cluster

import (
	"encoding/json"
	"io"
	"log"
	"net/http"
	"strings"
	"time"
)

// Adopting an existing BR Panel (docs/adr/0010): the old server sends everything its panel
// manages together with the invitation, in one request over the pinned TLS connection, and the
// panel records it as running on the new server without building, stopping or restarting
// anything. The units and containers on the old server keep their names (brpanel-<app>,
// brpaneldb-<name>), so what the panel does later finds them.
//
// The request carries secrets (environment variables, database passwords, registry and S3
// keys): it only ever travels over the encrypted channel and is never logged.

// AdoptApp is one app of the old panel with everything attached to it.
type AdoptApp struct {
	Name       string `json:"name"`
	Repo       string `json:"repo"`
	Branch     string `json:"branch"`
	BuildCmd   string `json:"build_cmd,omitempty"`
	StartCmd   string `json:"start_cmd,omitempty"`
	Port       int    `json:"port"`
	Domain     string `json:"domain,omitempty"`
	AutoDeploy bool   `json:"auto_deploy,omitempty"`
	Env        string `json:"env,omitempty"`
	Replicas   int    `json:"replicas"`
	MemoryMB   int    `json:"memory_mb,omitempty"`
	CPUPercent int    `json:"cpu_percent,omitempty"`
	RateLimit  int    `json:"rate_limit,omitempty"`
	RootDir    string `json:"root_dir,omitempty"`
	WatchPaths string `json:"watch_paths,omitempty"`
	Kind       string `json:"kind,omitempty"`

	Runtime   string          `json:"runtime,omitempty"`   // "" (systemd) or "docker"
	Docker    json.RawMessage `json:"docker,omitempty"`    // store.DockerSpec
	Web       json.RawMessage `json:"web,omitempty"`       // store.Web: extra domains, password users (hashes), maintenance page
	AutoScale json.RawMessage `json:"autoscale,omitempty"` // store.AutoScale
	PortOff   int             `json:"port_off,omitempty"`  // live port block of a docker app
	ActiveN   int             `json:"active_n,omitempty"`  // instances in it
	VolumeBkp string          `json:"volume_backup,omitempty"`
	BackupTgt string          `json:"backup_target,omitempty"` // name of the S3 destination
	DeployTok string          `json:"deploy_token,omitempty"`  // SHA-256 of the deploy URL secret

	Mounts   []AdoptMount   `json:"mounts,omitempty"`
	Jobs     []AdoptJob     `json:"jobs,omitempty"`
	Releases []AdoptRelease `json:"releases,omitempty"`
}

// AdoptMount is a "pasta guardada", a folder of the server or a text file of an app. The files
// themselves stay where they are.
type AdoptMount struct {
	Name    string `json:"name"`
	Kind    string `json:"kind"`
	Source  string `json:"source,omitempty"`
	Target  string `json:"target"`
	Content string `json:"content,omitempty"`
}

// AdoptJob is a scheduled task (the run history stays on the old panel).
type AdoptJob struct {
	Name     string `json:"name"`
	Schedule string `json:"schedule"`
	Command  string `json:"command"`
	Service  string `json:"service,omitempty"`
	Enabled  bool   `json:"enabled"`
	Timeout  int    `json:"timeout"`
}

// AdoptRelease is one release of a docker app that can still be rolled back to (active or
// retired); its images are already on the old server's Docker.
type AdoptRelease struct {
	Seq       int             `json:"seq"`
	Created   int64           `json:"created"`
	Finished  int64           `json:"finished,omitempty"`
	Reason    string          `json:"reason,omitempty"`
	Commit    string          `json:"commit,omitempty"`
	CommitMsg string          `json:"commit_msg,omitempty"`
	Image     string          `json:"image,omitempty"`
	ImageID   string          `json:"image_id,omitempty"`
	Status    string          `json:"status"`
	Owner     string          `json:"owner,omitempty"`
	PortOff   int             `json:"port_off,omitempty"`
	Stride    int             `json:"stride,omitempty"`
	Instances int             `json:"instances,omitempty"`
	Active    bool            `json:"active,omitempty"`
	Snapshot  json.RawMessage `json:"snapshot,omitempty"` // store.ReleaseSnapshot, Env in plain text
}

// AdoptDatabase is a managed database. Its unit or container keeps running.
type AdoptDatabase struct {
	Name           string `json:"name"`
	Kind           string `json:"kind"`
	Port           int    `json:"port"`
	Username       string `json:"username"`
	Password       string `json:"password"`
	DBName         string `json:"dbname,omitempty"`
	Public         bool   `json:"public,omitempty"`
	BackupSchedule string `json:"backup_schedule,omitempty"`
	Runtime        string `json:"runtime,omitempty"`
	Image          string `json:"image,omitempty"`
	BackupTarget   string `json:"backup_target,omitempty"`
}

// AdoptRegistry is a Docker registry login used by an adopted app.
type AdoptRegistry struct {
	Name     string `json:"name"`
	Server   string `json:"server"`
	Username string `json:"username"`
	Password string `json:"password"`
}

// AdoptTarget is an S3 backup destination used by an adopted app or database. A destination of
// the same name that already exists on the panel is reused, not overwritten.
type AdoptTarget struct {
	Name      string `json:"name"`
	Endpoint  string `json:"endpoint"`
	Region    string `json:"region,omitempty"`
	Bucket    string `json:"bucket"`
	Prefix    string `json:"prefix,omitempty"`
	AccessKey string `json:"access_key"`
	SecretKey string `json:"secret_key"`
	PathStyle bool   `json:"path_style,omitempty"`
	Keep      int    `json:"keep,omitempty"`
}

// AdoptBundle is everything one old panel hands over.
type AdoptBundle struct {
	Apps       []AdoptApp      `json:"apps"`
	Databases  []AdoptDatabase `json:"databases,omitempty"`
	Registries []AdoptRegistry `json:"registries,omitempty"`
	Targets    []AdoptTarget   `json:"targets,omitempty"`
	// DataDir and UnitDir are the folders of the old panel. UnitDir must equal the main panel's
	// (the units are not rewritten); DataDir may differ: the old server then makes the main
	// panel's data path a link to it (cmd/brpanel/cluster.go).
	DataDir string `json:"data_dir,omitempty"`
	UnitDir string `json:"unit_dir,omitempty"`
}

// AdoptRequest is a join request that also brings what the old panel manages. With DryRun the
// panel only answers whether it would accept it (an AdoptPlan), without spending the invitation.
type AdoptRequest struct {
	JoinRequest
	AdoptBundle
	DryRun bool `json:"dry_run,omitempty"`
}

// AdoptPlan answers a DryRun: the name the server would get and the folders the main panel uses
// (data first, then units), so the old server can check its own layout before sending anything.
type AdoptPlan struct {
	Name  string   `json:"name"`
	Roots []string `json:"roots"`
}

// Adopter is what the hub needs from the panel to adopt apps; Registry implementations that do
// not provide it refuse adoption.
type Adopter interface {
	// InviteName returns the server name of a valid invitation without consuming it.
	InviteName(hash string) (string, error)
	// AdoptConflicts lists, in Portuguese, what stops this bundle from being recorded (names or
	// domains already taken, invalid values). Empty means it can be adopted.
	AdoptConflicts(b AdoptBundle) []string
	// Adopt records the bundle as running on server name, all or nothing.
	Adopt(name string, b AdoptBundle) error
}

// Limits of one adoption request.
const (
	MaxAdoptApps = 200
	MaxAdoptDBs  = 100
	maxAdoptBody = 32 << 20
)

// adoptWait is how long an adoption request waits for its turn; a variable so tests do not wait.
var adoptWait = 30 * time.Second

// adoptSlot waits for the single slot in which adoption bodies are read and returns the function
// that frees it; ok is false when the client left or the wait was too long.
func (h *Hub) adoptSlot(r *http.Request) (release func(), ok bool) {
	h.adoptOnce.Do(func() { h.adoptSem = make(chan struct{}, 1) })
	t := time.NewTimer(adoptWait)
	defer t.Stop()
	select {
	case h.adoptSem <- struct{}{}:
		return func() { <-h.adoptSem }, true
	case <-r.Context().Done():
	case <-t.C:
	}
	return nil, false
}

func (h *Hub) handleAdopt(w http.ResponseWriter, r *http.Request) {
	ip := clientIP(r)
	ad, ok := h.Reg.(Adopter)
	if !ok {
		http.Error(w, "Este painel não aceita adoção.", http.StatusNotFound)
		return
	}
	if h.Locked != nil && h.Locked(ip) {
		http.Error(w, "Muitas tentativas. Aguarde um minuto.", http.StatusTooManyRequests)
		return
	}
	// The invitation is inside the body, so the whole bundle (up to maxAdoptBody) is decoded before
	// anyone is known to hold one. One at a time: otherwise anonymous clients sending large bodies
	// in parallel would make the panel hold all of them in memory at once.
	release, ok := h.adoptSlot(r)
	if !ok {
		http.Error(w, "O painel está ocupado com outra adoção. Tente de novo em instantes.", http.StatusServiceUnavailable)
		return
	}
	defer release()
	if h.Locked != nil && h.Locked(ip) { // again: the attempts that waited in line were not counted yet
		http.Error(w, "Muitas tentativas. Aguarde um minuto.", http.StatusTooManyRequests)
		return
	}
	readWithin(w, adoptTimeout)
	var req AdoptRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, maxAdoptBody)).Decode(&req); err != nil || !tokenRe.MatchString(req.Token) ||
		len(req.Apps) > MaxAdoptApps || len(req.Databases) > MaxAdoptDBs {
		h.fail(ip)
		http.Error(w, "Convite inválido.", http.StatusForbidden)
		return
	}
	name, err := ad.InviteName(TokenHash(req.Token))
	if err != nil {
		h.fail(ip)
		http.Error(w, "Convite inválido, já usado ou vencido. Gere outro no painel.", http.StatusForbidden)
		return
	}
	// Conflicts are checked before the invitation is spent, so the person can fix them and run
	// the command again with the same invitation.
	if c := ad.AdoptConflicts(req.AdoptBundle); len(c) > 0 {
		http.Error(w, "Não dá para adotar: "+strings.Join(c, "; ")+". Nada foi alterado.", http.StatusConflict)
		return
	}
	if req.DryRun {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(AdoptPlan{Name: name, Roots: h.Roots})
		return
	}
	// Before the invitation is spent: a request that could never be signed must not use it up.
	if err := checkCSR(req.CSR); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if _, err := h.Reg.RedeemInvite(TokenHash(req.Token)); err != nil {
		h.fail(ip)
		http.Error(w, "Convite inválido, já usado ou vencido. Gere outro no painel.", http.StatusForbidden)
		return
	}
	cert, err := h.ID.SignAgent(name, req.CSR)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	req.Hello.Name = name
	if err := h.Reg.Joined(name, Fingerprint(cert), ip, req.Hello); err != nil {
		http.Error(w, "Não foi possível registrar o servidor.", http.StatusInternalServerError)
		return
	}
	if err := ad.Adopt(name, req.AdoptBundle); err != nil {
		http.Error(w, "O servidor entrou, mas não foi possível registrar o que ele tinha: "+err.Error(), http.StatusInternalServerError)
		return
	}
	log.Printf("servidor %q entrou no painel adotando %d aplicações e %d bancos (%s)", name, len(req.Apps), len(req.Databases), ip)
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(JoinReply{Name: name, Cert: cert, Roots: h.Roots})
}
