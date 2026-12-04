package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/viniciusdev772/br_panel/internal/auth"
	"github.com/viniciusdev772/br_panel/internal/cli"
	"github.com/viniciusdev772/br_panel/internal/cluster"
	"github.com/viniciusdev772/br_panel/internal/node"
	"github.com/viniciusdev772/br_panel/internal/store"
	"github.com/viniciusdev772/br_panel/internal/sysinfo"
	"github.com/viniciusdev772/br_panel/internal/validate"
)

// Other servers (docs/adr/0010). The agents dial a TLS listener of their own, opened only once the
// first server is invited: a panel with one server keeps no extra port open.

const inviteLife = time.Hour

// clusterReg adapts the store to what cluster.Hub needs.
type clusterReg struct {
	st          *store.Store
	panelDomain func() string // the panel's own domain, which no app may take (adoption)
	dataDir     string        // the panel's data folder, which no storage entry may touch
	unitDir     func() string // folder of the generated systemd units (adopted units are not rewritten)
}

func (c clusterReg) RedeemInvite(hash string) (string, error) { return c.st.RedeemInvite(hash) }

func (c clusterReg) Joined(name, fp, ip string, h node.Hello) error {
	now := time.Now()
	err := c.st.AddNode(store.Node{Name: name, CertFP: fp, PublicIP: ip, Hostname: h.Hostname, OS: h.OS, Arch: h.Arch, Version: h.Version, Created: now, LastSeen: now})
	if err != nil {
		return err
	}
	c.st.AddEvent("app", name, "Servidor ligado ao painel")
	// Its address in the private network is reserved now; the network itself is set up once the
	// tunnel opens (Hub.OnConnect), since only then can the panel talk to the agent.
	_, err = c.st.AssignWGIP(name)
	return err
}

func (c clusterReg) Known(fp string) (string, bool) {
	n, ok := c.st.NodeByFP(fp)
	if ok && fp == n.CertFP {
		c.st.ConfirmCert(n.Name, fp) // the renewed certificate is in use: the previous one retires
	}
	return n.Name, ok
}

func (c clusterReg) Renewed(name, oldFP, newFP string) error {
	err := c.st.RenewNode(name, oldFP, newFP)
	if err == nil {
		c.st.AddEvent("app", name, "Certificado do agente renovado")
	}
	return err
}

func (c clusterReg) Seen(name, ip string, h node.Hello) {
	c.st.TouchNode(name, ip, h.Hostname, h.Version, time.Now())
}

// startHub opens the agents' listener once; later calls do nothing.
func (s *Server) startHub(ctx context.Context) error {
	s.hubMu.Lock()
	defer s.hubMu.Unlock()
	if s.hubOn {
		return nil
	}
	if s.hub == nil {
		id, err := cluster.LoadOrCreate(s.cfg.DataDir + "/cluster")
		if err != nil {
			return err
		}
		set := s.settings()
		s.hub = &cluster.Hub{
			ID: id, Reg: clusterReg{st: s.store, dataDir: s.cfg.DataDir, panelDomain: func() string { return s.settings().PanelDomain }, unitDir: func() string { return s.settings().UnitDir }}, Version: cli.Version,
			Roots:  []string{s.cfg.DataDir, set.UnitDir},
			Binary: s.agentFetcher().Binary,
			Locked: s.auth.Locked, Fail: s.auth.Fail,
			OnConnect: s.onAgentConnect,
		}
	}
	port := s.settings().ClusterPortN()
	ln, err := net.Listen("tcp", ":"+strconv.Itoa(port))
	if err != nil {
		return fmt.Errorf("não foi possível abrir a porta %d para os outros servidores: %w", port, err)
	}
	s.hubOn = true
	log.Printf("servidores: aguardando agentes na porta %d", port)
	go func() {
		if err := s.hub.Serve(ctx, ln); err != nil {
			log.Printf("servidores: %v", err)
		}
		s.hubMu.Lock()
		s.hubOn = false
		s.hubMu.Unlock()
	}()
	return nil
}

// panelHost is the address new servers use to reach this one: the public IP in the settings, the
// detected one, or the host the browser used.
func (s *Server) panelHost(r *http.Request) string {
	if ip := s.settings().PublicIP; ip != "" {
		return ip
	}
	if s.detectIP != nil {
		if ip, err := s.detectIP(); err == nil && ip != "" {
			return ip
		}
	}
	if viaCLI(r) && !hasBearer(r) { // on the local socket Host is a placeholder, not an address
		return ""
	}
	// The Host header is the caller's text and ends up in a shell command (the invitation, which
	// the SSH install runs as root): Go accepts ";", "$", "(" and quotes in it, so only a plain
	// name or address is taken.
	h := r.Host
	if x, _, err := net.SplitHostPort(h); err == nil {
		h = x
	}
	h = strings.TrimSuffix(strings.TrimPrefix(h, "["), "]")
	if !sshHostRe.MatchString(h) {
		return ""
	}
	return h
}

// serverView is one server on the Servidores screen.
type serverView struct {
	Name     string    `json:"name"`
	Local    bool      `json:"local"`
	Online   bool      `json:"online"`
	PublicIP string    `json:"public_ip,omitempty"`
	Hostname string    `json:"hostname,omitempty"`
	OS       string    `json:"os,omitempty"`
	Arch     string    `json:"arch,omitempty"`
	Version  string    `json:"version,omitempty"`
	LastSeen time.Time `json:"last_seen,omitzero"`
	// UpdateAvailable: the agent runs another version than the panel (POST /servers/{name}/update).
	UpdateAvailable bool               `json:"update_available"`
	WGIP            string             `json:"wg_ip,omitempty"` // address in the private network ("" until it was set up)
	Host            *sysinfo.HostStats `json:"host,omitempty"`
	// KVMNote explains in plain words whether emulators run there and, if not, what to do
	// (host.virt has the facts); empty when the server did not say (offline, older agent).
	KVMNote string `json:"kvm_note,omitempty"`
	// Health of the private network (api_network.go).
	LatencyMS int     `json:"latency_ms,omitempty"` // heartbeat round trip through the tunnel
	WG        *wgView `json:"wg,omitempty"`
	Firewall  *fwView `json:"firewall,omitempty"`
}

type serversResponse struct {
	Servers []serverView `json:"servers"`
	Pending []string     `json:"pending"`
	Port    int          `json:"port"`
	Mode    string       `json:"wg_mode"` // private network shape: star or mesh
}

// handleAPIServers lists this server and the others, with their usage when they answer.
func (s *Server) handleAPIServers(w http.ResponseWriter, r *http.Request) {
	local := node.Local{}.Host(s.cfg.DataDir)
	hn, _ := os.Hostname()
	out := serversResponse{Servers: []serverView{{Name: node.LocalName, Local: true, Online: true, Hostname: hn, OS: runtime.GOOS, Arch: runtime.GOARCH, Version: cli.Version, Host: &local}},
		Pending: s.store.PendingInvites(), Port: s.settings().ClusterPortN(), Mode: s.settings().WGModeN()}
	if out.Pending == nil {
		out.Pending = []string{}
	}
	nodes := s.store.ListNodes()
	var online []string
	for _, n := range nodes {
		if hub := s.currentHub(); hub != nil && hub.Online(n.Name) {
			online = append(online, n.Name)
		}
	}
	wgv := s.wgViews(online)
	if len(nodes) > 0 {
		out.Servers[0].Firewall = s.firewallView("")
	}
	for _, n := range nodes {
		v := serverView{Name: n.Name, PublicIP: n.PublicIP, Hostname: n.Hostname, OS: n.OS, Arch: n.Arch, Version: n.Version, LastSeen: n.LastSeen}
		v.WG, v.Firewall, v.LatencyMS = wgv[n.Name], s.firewallView(n.Name), s.latencyMS(n.Name)
		if n.WGPubKey != "" {
			v.WGIP = n.WGIP
		}
		v.UpdateAvailable = n.Version != "" && n.Version != cli.Version
		if hub := s.currentHub(); hub != nil && hub.Online(n.Name) {
			v.Online = true
			h := hostWithin(hub.Node(n.Name), s.cfg.DataDir, 3*time.Second)
			v.Host = &h
		}
		out.Servers = append(out.Servers, v)
	}
	for i, v := range out.Servers {
		if v.Host != nil && v.Host.Virt != nil {
			out.Servers[i].KVMNote = kvmAdvice(*v.Host.Virt)
		}
	}
	writeJSON(w, out)
}

// inviteResult is the answer to "Adicionar servidor": the command to paste on the new server.
type inviteResult struct {
	OK      bool   `json:"ok"`
	Name    string `json:"name"`
	Command string `json:"command"`
	Expires string `json:"expires"`
	Error   string `json:"error,omitempty"`
}

// handleServerInvite creates a single-use invitation and opens the agents' listener if needed.
func (s *Server) handleServerInvite(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimSpace(r.PostFormValue("name"))
	inv, code, msg := s.newInvite(r, name)
	if msg != "" {
		w.WriteHeader(code)
		writeJSON(w, inviteResult{Error: msg})
		return
	}
	writeJSON(w, inviteResult{OK: true, Name: name, Command: s.currentHub().InstallCommand(inv.addr, inv.token), Expires: inv.exp.Format(time.RFC3339)})
}

// invite is a freshly created single-use invitation.
type invite struct {
	token, addr string
	exp         time.Time
}

// newInvite validates the name, opens the agents' listener and records the invitation. On failure
// it returns the HTTP status and a message in Portuguese.
func (s *Server) newInvite(r *http.Request, name string) (inv invite, code int, msg string) {
	if err := validate.Name(name); err != nil {
		return inv, http.StatusUnprocessableEntity, "Nome do servidor inválido: use 2 a 32 letras minúsculas, números e -, começando com letra."
	}
	if name == node.LocalName {
		return inv, http.StatusUnprocessableEntity, `"local" é o nome deste servidor. Escolha outro.`
	}
	if _, exists := s.store.GetNode(name); exists {
		return inv, http.StatusUnprocessableEntity, "Já existe um servidor com esse nome."
	}
	host := s.panelHost(r)
	if host == "" {
		return inv, http.StatusUnprocessableEntity, "Não foi possível descobrir o endereço público deste servidor. Informe o IP público em Configurações e tente de novo."
	}
	if err := s.startHub(s.hubCtx()); err != nil {
		return inv, http.StatusInternalServerError, err.Error()
	}
	inv.token = "brj_" + auth.RandomToken(32)
	inv.exp = time.Now().Add(inviteLife)
	if err := s.store.CreateInvite(cluster.TokenHash(inv.token), name, inv.exp); err != nil {
		return inv, http.StatusInternalServerError, "Não foi possível criar o convite."
	}
	inv.addr = net.JoinHostPort(host, strconv.Itoa(s.settings().ClusterPortN()))
	s.store.AddEvent("app", name, "Convite de servidor criado")
	return inv, 0, ""
}

// handleServerDelete forgets a server: its certificate stops working and its tunnel closes.
func (s *Server) handleServerDelete(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	msg := "Servidor removido. O agente dele parou de ter acesso."
	old, _ := s.store.GetNode(name)
	if moving := s.movingApps(); s.drain.running(name) || len(moving) > 0 {
		// A moving app already points at its destination while its old copy still runs here (and
		// a failed move puts it back): forgetting the server now would strand one or the other.
		msg = "Falha: este servidor está sendo esvaziado. Espere terminar e remova de novo."
		if len(moving) > 0 {
			msg = "Falha: há aplicações mudando de servidor (" + strings.Join(moving, ", ") + "). Espere as mudanças terminarem e remova de novo."
		}
	} else if apps, dbs := s.store.NodeApps(name); len(apps)+len(dbs) > 0 {
		// Their units keep running there; forgetting the server would leave them out of reach.
		msg = "Falha: o servidor ainda tem aplicações ou bancos (" + strings.Join(append(apps, dbs...), ", ") + "). Use \"Esvaziar\" para movê-las para outro servidor ou exclua-as antes de remover este."
	} else if err := s.store.DeleteNode(name); err != nil {
		msg = "Falha: servidor não encontrado."
	} else {
		if hub := s.currentHub(); hub != nil {
			hub.Disconnect(name)
		}
		s.forgetWireGuard(old)
		s.store.AddEvent("app", name, "Servidor removido do painel")
	}
	http.Redirect(w, r, "/servers/?msg="+url.QueryEscape(msg), http.StatusSeeOther)
}

// handleServerUpdate makes the agent of a server run the same program as the panel: the agent
// downloads it from the panel, checks the SHA-256 computed here and restarts itself.
func (s *Server) handleServerUpdate(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	msg := s.updateAgent(r.Context(), name)
	http.Redirect(w, r, "/servers/?msg="+url.QueryEscape(msg), http.StatusSeeOther)
}

func (s *Server) updateAgent(ctx context.Context, name string) string {
	n, ok := s.store.GetNode(name)
	if !ok {
		return "Falha: servidor não encontrado."
	}
	s.hubMu.Lock()
	h := s.hub
	s.hubMu.Unlock()
	if h == nil || !h.Online(name) {
		return "Falha: o servidor " + name + " está sem contato. Atualize quando ele voltar."
	}
	if n.Version == cli.Version {
		return "O servidor " + name + " já está na versão " + cli.Version + "."
	}
	if h.Binary == nil {
		return "Falha: este painel não tem o agente para enviar."
	}
	bin, err := h.Binary(n.Arch)
	if err != nil {
		return "Falha: " + err.Error()
	}
	sum := sha256.New()
	_, err = io.Copy(sum, bin)
	bin.Close()
	if err != nil {
		return "Falha ao ler o agente do painel: " + err.Error()
	}
	remote, ok := h.Node(name).(*node.Remote)
	if !ok {
		return "Falha: servidor sem contato."
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	if err := remote.UpdateAgent(ctx, hex.EncodeToString(sum.Sum(nil))); err != nil {
		s.store.AddEvent("app", name, "Falha ao atualizar o agente: "+err.Error())
		return "Falha ao atualizar o servidor " + name + ": " + err.Error()
	}
	s.store.AddEvent("app", name, "Agente atualizado para "+cli.Version)
	return "Servidor " + name + " atualizado para " + cli.Version + ". Ele reconecta em instantes."
}

// hubCtx is the context the listener lives in: Run's, or a background one in tests (no Run).
func (s *Server) hubCtx() context.Context {
	if s.runCtx != nil {
		return s.runCtx
	}
	return context.Background()
}

// resumeHub reopens the agents' listener at start when there are servers or pending invitations.
func (s *Server) resumeHub(ctx context.Context) {
	if len(s.store.ListNodes()) == 0 && len(s.store.PendingInvites()) == 0 {
		return
	}
	if err := s.startHub(ctx); err != nil && !errors.Is(err, context.Canceled) {
		log.Printf("servidores: %v", err)
	}
}
