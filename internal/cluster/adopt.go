package cluster

import (
	"encoding/json"
	"io"
	"log"
	"net/http"
	"strings"
)

// Adopting an existing BR Panel (docs/adr/0010): the old server sends its systemd apps together
// with the invitation, in one request over the pinned TLS connection, and the panel records them
// as running on the new server without building or stopping anything. The units on the old
// server keep their names (brpanel-<app>), so what the panel does later finds them.

// AdoptApp is one app of the old panel. It carries the environment variables, so the request is
// only ever sent over the encrypted channel and never logged.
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
}

// AdoptRequest is a join request that also brings the apps.
type AdoptRequest struct {
	JoinRequest
	Apps []AdoptApp `json:"apps"`
}

// Adopter is what the hub needs from the panel to adopt apps; Registry implementations that do
// not provide it refuse adoption.
type Adopter interface {
	// InviteName returns the server name of a valid invitation without consuming it.
	InviteName(hash string) (string, error)
	// AdoptConflicts lists, in Portuguese, what stops these apps from being recorded (names or
	// domains already taken, invalid values). Empty means they can be adopted.
	AdoptConflicts(apps []AdoptApp) []string
	// Adopt records the apps as running on server name.
	Adopt(name string, apps []AdoptApp) error
}

// MaxAdoptApps bounds one adoption request.
const MaxAdoptApps = 200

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
	var req AdoptRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 8<<20)).Decode(&req); err != nil || !tokenRe.MatchString(req.Token) || len(req.Apps) > MaxAdoptApps {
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
	if c := ad.AdoptConflicts(req.Apps); len(c) > 0 {
		http.Error(w, "Não dá para adotar: "+strings.Join(c, "; ")+". Nada foi alterado.", http.StatusConflict)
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
	if err := ad.Adopt(name, req.Apps); err != nil {
		http.Error(w, "O servidor entrou, mas não foi possível registrar as aplicações: "+err.Error(), http.StatusInternalServerError)
		return
	}
	log.Printf("servidor %q entrou no painel adotando %d aplicações (%s)", name, len(req.Apps), ip)
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(JoinReply{Name: name, Cert: cert, Roots: h.Roots})
}
