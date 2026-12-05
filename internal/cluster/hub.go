package cluster

import (
	"bufio"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"text/template"
	"time"

	"github.com/hashicorp/yamux"

	"github.com/viniciusdev772/br_panel/internal/node"
)

// Registry is what the hub needs from the panel's database (server.Server adapts the store).
type Registry interface {
	// RedeemInvite consumes the invitation whose token hashes to hash and returns its server name.
	RedeemInvite(hash string) (string, error)
	// Joined records a server that just received its certificate (fp is its fingerprint).
	Joined(name, fp, ip string, hello node.Hello) error
	// Known returns the server whose agent holds the certificate with fingerprint fp.
	Known(fp string) (string, bool)
	// Seen records a successful heartbeat.
	Seen(name, ip string, hello node.Hello)
	// Renewed swaps the fingerprint of the server called name from oldFP to newFP in one step; it
	// fails when oldFP is no longer the current one (a concurrent renewal or a removal).
	Renewed(name, oldFP, newFP string) error
}

// JoinRequest is what an agent sends with its invitation.
type JoinRequest struct {
	Token string     `json:"token"`
	CSR   []byte     `json:"csr"` // DER
	Hello node.Hello `json:"hello"`
}

// JoinReply is what it gets back: its name, its certificate and the folders it may touch.
type JoinReply struct {
	Name  string   `json:"name"`
	Cert  []byte   `json:"cert"` // DER, signed by the panel's CA
	Roots []string `json:"roots"`
}

// TunnelProto is the Upgrade token of the tunnel request.
const TunnelProto = "brpanel-tunnel/1"

const (
	heartbeatEvery = 15 * time.Second
	heartbeatMiss  = 3 // ADR 0010: three missed beats and the server is "sem contato"
	tunnelBacklog  = 1 // streams an agent may leave waiting (see handleTunnel)
)

// TunnelWriteTimeout is how long either side of the tunnel waits for a write or a keepalive
// answer before giving the tunnel up (yamux ConnectionWriteTimeout; the agent uses it too).
const TunnelWriteTimeout = 30 * time.Second

// Hub accepts the agents and keeps one tunnel per server.
type Hub struct {
	ID      *Identity
	Reg     Registry
	Roots   []string // folders sent to every agent at join (data and unit folders)
	Version string   // the panel's version, which agents should run too
	// Binary returns the agent program for a CPU architecture (amd64, arm64).
	Binary func(arch string) (io.ReadCloser, error)
	// Locked and Fail share the login lockout: guessing invitations costs the same as passwords.
	Locked func(ip string) bool
	Fail   func(ip string)
	// OnConnect runs, in a goroutine of its own, every time a server's tunnel opens: the panel sets
	// up the private network then (the agent's address and key may have changed while it was away).
	OnConnect func(name string)
	// CertLife is how long a certificate signed here lasts; zero means ClientCertLife. Tests shorten it.
	CertLife time.Duration

	mu       sync.Mutex
	sessions map[string]*tunnel
	remotes  map[string]*node.Remote
	rtt      map[string]time.Duration // last heartbeat round trip per server

	adoptOnce sync.Once
	adoptSem  chan struct{} // one adoption body in memory at a time (adopt.go)
}

type tunnel struct {
	sess *yamux.Session
	ip   string
}

// TLSConfig is the listener's configuration: TLS 1.3, HTTP/1.1 only (the tunnel hijacks the
// connection) and client certificates verified against the panel's CA when an agent presents one.
func (h *Hub) TLSConfig() *tls.Config {
	return &tls.Config{
		Certificates: []tls.Certificate{h.ID.ServerCert()},
		ClientAuth:   tls.VerifyClientCertIfGiven,
		ClientCAs:    h.ID.CAPool(),
		MinVersion:   tls.VersionTLS13,
		NextProtos:   []string{"http/1.1"},
	}
}

// Serve accepts agents on ln until ctx ends.
func (h *Hub) Serve(ctx context.Context, ln net.Listener) error {
	srv := &http.Server{
		Handler:           h.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		// The port is open to the internet: without this a kept-alive connection that never sends
		// another request stays for ever, and enough of them use up the panel's file descriptors.
		// A tunnel is hijacked and clears its own deadlines.
		IdleTimeout:    idleTimeout,
		MaxHeaderBytes: 16 << 10,
		ErrorLog:       log.New(io.Discard, "", 0), // scanners hitting the port are not news
	}
	go func() {
		<-ctx.Done()
		_ = srv.Close()
		h.closeAll()
	}()
	err := srv.Serve(tls.NewListener(ln, h.TLSConfig()))
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

// Handler serves the install script, the agent binary, the join and the tunnel.
func (h *Hub) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /agent/install.sh", h.handleScript)
	mux.HandleFunc("GET /agent/brpanel-agent", h.handleBinary)
	mux.HandleFunc("POST /join", h.handleJoin)
	mux.HandleFunc("POST "+PathRenew, h.handleRenew)
	mux.HandleFunc("POST /adopt", h.handleAdopt) // adopt.go
	mux.HandleFunc("GET /tunnel", h.handleTunnel)
	return mux
}

// Time limits of the listener; variables so tests do not wait.
var (
	idleTimeout   = time.Minute
	bodyTimeout   = 30 * time.Second // a join or renewal request, a few KiB
	adoptTimeout  = 2 * time.Minute  // an adoption bundle, up to maxAdoptBody
	binaryTimeout = 15 * time.Minute // sending the agent program to a slow server
)

// readWithin bounds the time a request body may take to arrive: the server only limits the
// headers, so a client could otherwise open a request, send its body one byte at a time and hold
// the connection (and the goroutine decoding it) for as long as it likes.
func readWithin(w http.ResponseWriter, d time.Duration) {
	_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(d)) // unsupported only on test recorders
}

func clientIP(r *http.Request) string {
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	return host
}

// TokenHash is how invitations are stored: the token itself is never kept.
func TokenHash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

var tokenRe = regexp.MustCompile(`^brj_[0-9a-f]{64}$`)

func (h *Hub) handleJoin(w http.ResponseWriter, r *http.Request) {
	ip := clientIP(r)
	if h.Locked != nil && h.Locked(ip) {
		http.Error(w, "Muitas tentativas. Aguarde um minuto.", http.StatusTooManyRequests)
		return
	}
	readWithin(w, bodyTimeout)
	var req JoinRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&req); err != nil || !tokenRe.MatchString(req.Token) {
		h.fail(ip)
		http.Error(w, "Convite inválido.", http.StatusForbidden)
		return
	}
	// Before the invitation is spent: a request that could never be signed must not use it up.
	if err := checkCSR(req.CSR); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	name, err := h.Reg.RedeemInvite(TokenHash(req.Token))
	if err != nil {
		h.fail(ip)
		http.Error(w, "Convite inválido, já usado ou vencido. Gere outro no painel.", http.StatusForbidden)
		return
	}
	cert, err := h.ID.SignAgentFor(name, req.CSR, h.CertLife)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	req.Hello.Name = name
	if err := h.Reg.Joined(name, Fingerprint(cert), ip, req.Hello); err != nil {
		http.Error(w, "Não foi possível registrar o servidor.", http.StatusInternalServerError)
		return
	}
	log.Printf("servidor %q entrou no painel (%s, %s/%s)", name, ip, req.Hello.OS, req.Hello.Arch)
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(JoinReply{Name: name, Cert: cert, Roots: h.Roots})
}

func (h *Hub) fail(ip string) {
	if h.Fail != nil {
		h.Fail(ip)
	}
}

// handleTunnel turns an authenticated agent connection into the multiplexed tunnel.
func (h *Hub) handleTunnel(w http.ResponseWriter, r *http.Request) {
	if r.TLS == nil || len(r.TLS.PeerCertificates) == 0 || !strings.EqualFold(r.Header.Get("Upgrade"), TunnelProto) {
		http.Error(w, "Agente sem certificado.", http.StatusUnauthorized)
		return
	}
	name, ok := h.Reg.Known(Fingerprint(r.TLS.PeerCertificates[0].Raw))
	if !ok {
		// Removed from the panel (or joined again elsewhere): the old certificate is worthless.
		http.Error(w, "Servidor removido do painel.", http.StatusForbidden)
		return
	}
	hj, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "sem suporte a túnel", http.StatusInternalServerError)
		return
	}
	conn, rw, err := hj.Hijack()
	if err != nil {
		return
	}
	_ = conn.SetDeadline(time.Time{})
	if _, err := io.WriteString(conn, "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: "+TunnelProto+"\r\n\r\n"); err != nil {
		conn.Close()
		return
	}
	cfg := yamux.DefaultConfig()
	cfg.LogOutput = io.Discard
	cfg.KeepAliveInterval = 20 * time.Second
	// A server short of memory (an emulator using all of it) can take well over yamux's default
	// 10 s to answer a keepalive; it is slow, not gone. The tunnel only drops after this.
	cfg.ConnectionWriteTimeout = TunnelWriteTimeout
	// Only the panel opens streams and nothing here accepts one. A stream the (possibly compromised)
	// server opens waits in this queue holding up to a receive window of data, and past the queue
	// yamux resets it: the default of 256 would let one server park 64 MiB in the panel.
	cfg.AcceptBacklog = tunnelBacklog
	sess, err := yamux.Client(&bufConn{Conn: conn, r: rw.Reader}, cfg)
	if err != nil {
		conn.Close()
		return
	}
	ip := clientIP(r)
	h.attach(name, &tunnel{sess: sess, ip: ip})
	go h.heartbeat(name, sess, ip)
	if h.OnConnect != nil {
		go h.OnConnect(name)
	}
}

// bufConn reads first what the HTTP server already buffered after the request.
type bufConn struct {
	net.Conn
	r *bufio.Reader
}

func (c *bufConn) Read(p []byte) (int, error) { return c.r.Read(p) }

func (h *Hub) attach(name string, t *tunnel) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.sessions == nil {
		h.sessions = map[string]*tunnel{}
	}
	if old := h.sessions[name]; old != nil {
		_ = old.sess.Close() // the agent reconnected: the newest tunnel wins
	}
	h.sessions[name] = t
	h.dropIdle(name)
}

func (h *Hub) detach(name string, sess *yamux.Session) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if t := h.sessions[name]; t != nil && t.sess == sess {
		delete(h.sessions, name)
	}
	_ = sess.Close()
	h.dropIdle(name)
}

// dropIdle forgets the kept-alive connections of the server's client: they are streams of the
// tunnel that just closed, and reusing one would fail the first call after the agent is back.
// Called with h.mu held.
func (h *Hub) dropIdle(name string) {
	if r := h.remotes[name]; r != nil {
		r.CloseIdle()
	}
}

func (h *Hub) closeAll() {
	h.mu.Lock()
	defer h.mu.Unlock()
	for name, t := range h.sessions {
		_ = t.sess.Close()
		delete(h.sessions, name)
	}
}

func (h *Hub) heartbeat(name string, sess *yamux.Session, ip string) {
	r := h.Node(name).(*node.Remote)
	misses := 0
	t := time.NewTicker(heartbeatEvery)
	defer t.Stop()
	for {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		start := time.Now()
		hello, err := r.Hello(ctx)
		cancel()
		switch {
		case err == nil:
			h.setRTT(name, time.Since(start))
			misses = 0
			h.Reg.Seen(name, ip, hello)
		case alive(sess):
			// The agent is too busy to answer (a server out of memory swaps for minutes) but the
			// tunnel itself still answers: closing it would only cut the work in progress, such as
			// a deploy, and the agent would have to reconnect into the same slow machine.
			misses = 0
		default:
			if misses++; misses >= heartbeatMiss {
				h.detach(name, sess)
				return
			}
		}
		select {
		case <-sess.CloseChan():
			h.detach(name, sess)
			return
		case <-t.C:
		}
	}
}

// alive pings the tunnel itself (no agent code involved); yamux bounds it by TunnelWriteTimeout.
func alive(sess *yamux.Session) bool {
	_, err := sess.Ping()
	return err == nil
}

func (h *Hub) setRTT(name string, d time.Duration) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.rtt == nil {
		h.rtt = map[string]time.Duration{}
	}
	h.rtt[name] = d
}

// RTT is the round trip of the server's last heartbeat through the tunnel (0 = none yet).
func (h *Hub) RTT(name string) time.Duration {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.rtt[name]
}

// Online reports whether the server's agent has a tunnel open right now.
func (h *Hub) Online(name string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	t := h.sessions[name]
	return t != nil && !t.sess.IsClosed()
}

// Disconnect closes the server's tunnel (after it was removed from the panel).
func (h *Hub) Disconnect(name string) {
	h.mu.Lock()
	t := h.sessions[name]
	delete(h.sessions, name)
	h.mu.Unlock()
	if t != nil {
		_ = t.sess.Close()
	}
}

// Node returns the server called name. Calls fail with node.ErrUnreachable while it has no tunnel.
func (h *Hub) Node(name string) node.Node {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.remotes == nil {
		h.remotes = map[string]*node.Remote{}
	}
	if r := h.remotes[name]; r != nil {
		return r
	}
	r := node.NewRemote(name, func(ctx context.Context) (net.Conn, error) {
		h.mu.Lock()
		t := h.sessions[name]
		h.mu.Unlock()
		if t == nil || t.sess.IsClosed() {
			return nil, node.ErrUnreachable
		}
		return t.sess.Open()
	})
	h.remotes[name] = r
	return r
}

var archRe = regexp.MustCompile(`^(amd64|arm64)$`)

func (h *Hub) handleBinary(w http.ResponseWriter, r *http.Request) {
	arch := r.URL.Query().Get("arch")
	if !archRe.MatchString(arch) || h.Binary == nil {
		http.Error(w, "arquitetura não suportada", http.StatusNotFound)
		return
	}
	f, err := h.Binary(arch)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	defer f.Close()
	// Anyone can ask for the program: a client that stops reading must not keep the file open.
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(binaryTimeout))
	w.Header().Set("Content-Type", "application/octet-stream")
	_, _ = io.Copy(w, f)
}

// installScript is what the install command runs on the new server. POSIX sh, no bashisms: it is
// piped into sh. The invitation token comes as $1 and goes to the agent on stdin, never in argv.
var installScript = template.Must(template.New("install").Parse(`#!/bin/sh
# BR Panel: liga este servidor ao painel em {{.Panel}}.
set -eu
PANEL='{{.Panel}}'
PIN='{{.Pin}}'
TOKEN="${1:-}"
fail() { echo "ERRO: $*" >&2; exit 1; }
[ -n "$TOKEN" ] || fail "falta o convite. Copie o comando de novo no painel."
[ "$(id -u)" = 0 ] || fail "rode como root (com sudo)."
command -v systemctl >/dev/null 2>&1 || fail "este servidor não usa systemd."
command -v curl >/dev/null 2>&1 || fail "instale o curl e rode de novo."
case "$(uname -m)" in
  x86_64|amd64) ARCH=amd64 ;;
  aarch64|arm64) ARCH=arm64 ;;
  *) fail "processador $(uname -m) não suportado." ;;
esac
echo "==> Baixando o agente do BR Panel ($ARCH)"
TMP=$(mktemp)
trap 'rm -f "$TMP"' EXIT
curl -fsS -k --pinnedpubkey "$PIN" -o "$TMP" "https://$PANEL/agent/brpanel-agent?arch=$ARCH" \
  || fail "não foi possível baixar o agente do painel (a porta está aberta no firewall?)."
install -m 0755 "$TMP" /usr/local/bin/brpanel-agent
echo "==> Ligando ao painel"
printf '%s' "$TOKEN" | /usr/local/bin/brpanel-agent agent join --panel "$PANEL" --pin "$PIN"
`))

var hostPortRe = regexp.MustCompile(`^[A-Za-z0-9.\-]+:[0-9]{2,5}$|^\[[0-9a-fA-F:]+\]:[0-9]{2,5}$`)

func (h *Hub) handleScript(w http.ResponseWriter, r *http.Request) {
	if !hostPortRe.MatchString(r.Host) { // it ends up inside a shell script
		http.Error(w, "endereço inválido", http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "text/x-shellscript; charset=utf-8")
	_ = installScript.Execute(w, map[string]string{"Panel": r.Host, "Pin": h.ID.Pin()})
}

// InstallCommandRoot is the same command for a shell that is already root, or that the caller wraps
// in sudo itself (the SSH install): without the `sudo` in the pipe, whose stdin is the script and
// so could never read a password.
func (h *Hub) InstallCommandRoot(addr, token string) string {
	return fmt.Sprintf("curl -fsSk --pinnedpubkey '%s' https://%s/agent/install.sh | sh -s -- %s", h.ID.Pin(), addr, token)
}

// InstallCommand is what the user pastes on the new server (addr is host:port of the listener).
func (h *Hub) InstallCommand(addr, token string) string {
	return fmt.Sprintf("curl -fsSk --pinnedpubkey '%s' https://%s/agent/install.sh | sudo sh -s -- %s", h.ID.Pin(), addr, token)
}
