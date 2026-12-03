package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/viniciusdev772/br_panel/internal/auth"
	"github.com/viniciusdev772/br_panel/internal/cluster"
	"github.com/viniciusdev772/br_panel/internal/sshinstall"
)

// Add a server over SSH (docs/adr/0010). The panel logs into the new machine with the password or
// key the user typed, runs the same invitation command and forgets the credential: it lives in
// memory for the length of the request and is never stored or logged.
//
// Progress is plain text in a chunked response, like the app console (POST /apps/{name}/exec):
// the browser reads it with fetch + ReadableStream. SSE would add nothing, because EventSource
// cannot POST a form and the credential must not travel in a URL.

const (
	sshInstallTimeout = 5 * time.Minute
	maxSSHForm        = 64 << 10
	maxSSHKey         = 16 << 10
	maxSSHPassword    = 1 << 10
)

var (
	sshHostRe = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9.\-]{0,251}[A-Za-z0-9])?$|^[0-9a-fA-F:]{2,45}$`)
	sshUserRe = regexp.MustCompile(`^[a-z_][a-z0-9_\-]{0,31}$`)
	sshFPRe   = regexp.MustCompile(`^SHA256:[A-Za-z0-9+/]{43}$`)
)

// sshCheckResult is the answer of POST /servers/ssh/check.
type sshCheckResult struct {
	OK          bool   `json:"ok"`
	Step        string `json:"step,omitempty"` // "host_key": confirm the fingerprint; "system": credentials worked
	Fingerprint string `json:"fingerprint,omitempty"`
	System      string `json:"system,omitempty"`
	Distro      string `json:"distro,omitempty"`
	Arch        string `json:"arch,omitempty"`
	Systemd     bool   `json:"systemd"`
	Root        bool   `json:"root"`
	Sudo        bool   `json:"sudo"`
	Ready       bool   `json:"ready"` // can install: systemd, supported processor, root or working sudo
	// NeedPassphrase: the key pasted is encrypted and key_passphrase is missing or was not enough.
	NeedPassphrase bool   `json:"need_passphrase,omitempty"`
	Warning        string `json:"warning,omitempty"`
	Error          string `json:"error,omitempty"`
}

// sshTarget reads and validates the form. The caller must Wipe the target.
func sshTarget(w http.ResponseWriter, r *http.Request) (t sshinstall.Target, msg string) {
	r.Body = http.MaxBytesReader(w, r.Body, maxSSHForm)
	if err := r.ParseForm(); err != nil {
		return t, "Formulário grande demais."
	}
	host := strings.TrimSpace(r.PostFormValue("host"))
	if !sshHostRe.MatchString(host) {
		return t, "Endereço do servidor inválido: informe um IP ou um nome como servidor.example.com."
	}
	port := 22
	if v := strings.TrimSpace(r.PostFormValue("port")); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 65535 {
			return t, "Porta SSH inválida: use um número de 1 a 65535."
		}
		port = n
	}
	user := strings.TrimSpace(r.PostFormValue("user"))
	if user == "" {
		user = "root"
	}
	if !sshUserRe.MatchString(user) {
		return t, "Usuário inválido."
	}
	pass, key := r.PostFormValue("password"), r.PostFormValue("key")
	if len(pass) > maxSSHPassword || len(key) > maxSSHKey || len(r.PostFormValue("key_passphrase")) > maxSSHPassword {
		return t, "Senha ou chave grande demais."
	}
	fp := strings.TrimSpace(r.PostFormValue("fingerprint"))
	if fp != "" && !sshFPRe.MatchString(fp) {
		return t, "Impressão digital inválida: ela começa com SHA256:."
	}
	t = sshinstall.Target{Host: host, Port: port, User: user, Password: []byte(pass), Key: []byte(strings.TrimSpace(key)), KeyPassphrase: []byte(r.PostFormValue("key_passphrase")), HostKeyFP: fp}
	return t, ""
}

// sshKeys are the lockout counters an attempt belongs to: the destination (so many sessions cannot
// together guess one machine's password), this login session and this client address. They reuse
// the login lockout (5 failures, one minute).
func (s *Server) sshKeys(r *http.Request, t sshinstall.Target) []string {
	csrf, _ := s.auth.Session(r)
	sum := sha256.Sum256([]byte(csrf))
	return []string{
		"ssh-dst:" + net.JoinHostPort(strings.ToLower(t.Host), strconv.Itoa(t.Port)),
		"ssh-ses:" + hex.EncodeToString(sum[:8]),
		"ssh-ip:" + auth.ClientIP(r),
	}
}

func (s *Server) sshLocked(keys []string) bool {
	for _, k := range keys {
		if s.auth.Locked(k) {
			return true
		}
	}
	return false
}

func (s *Server) sshFail(keys []string) {
	for _, k := range keys {
		s.auth.Fail(k)
	}
}

// sshMessage turns an error of the install package into what the screen shows.
func sshMessage(err error) string {
	var re *sshinstall.RemoteError
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "Tempo esgotado. O servidor não respondeu a tempo; tente de novo."
	case errors.Is(err, context.Canceled):
		return "Cancelado."
	case errors.Is(err, sshinstall.ErrAuth):
		return "Senha, usuário ou chave recusados pelo servidor. Confira os dados e tente de novo."
	case errors.Is(err, sshinstall.ErrUnreachable):
		return "Não foi possível conectar. Confira o endereço e se a porta SSH está aberta no firewall do servidor."
	case errors.As(err, &re):
		return err.Error()
	case errors.Is(err, sshinstall.ErrHostKeyMismatch), errors.Is(err, sshinstall.ErrNoSystemd),
		errors.Is(err, sshinstall.ErrArch), errors.Is(err, sshinstall.ErrNoSudo), errors.Is(err, sshinstall.ErrSudoPassword),
		errors.Is(err, sshinstall.ErrKey), errors.Is(err, sshinstall.ErrNeedPassphrase), errors.Is(err, sshinstall.ErrNoFingerprint):
		m := err.Error()
		return strings.ToUpper(m[:1]) + m[1:] + "."
	}
	return "Falha na conexão SSH: " + err.Error()
}

// handleSSHCheck is the two-step check (POST /servers/ssh/check: host, port, user, password|key,
// fingerprint). Without fingerprint it only reads the host key, never authenticating, and returns
// it for the user to confirm; with it, it logs in and describes the machine.
func (s *Server) handleSSHCheck(w http.ResponseWriter, r *http.Request) {
	t, msg := sshTarget(w, r)
	defer t.Wipe()
	if msg != "" {
		writeJSONStatus(w, http.StatusUnprocessableEntity, sshCheckResult{Error: msg})
		return
	}
	keys := s.sshKeys(r, t)
	if s.sshLocked(keys) {
		writeJSONStatus(w, http.StatusTooManyRequests, sshCheckResult{Error: "Muitas tentativas de SSH. Aguarde um minuto."})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	if t.HostKeyFP == "" {
		fp, err := sshinstall.HostFingerprint(ctx, t.Host, t.Port)
		if err != nil {
			writeJSONStatus(w, http.StatusBadGateway, sshCheckResult{Error: sshMessage(err)})
			return
		}
		res := sshCheckResult{OK: true, Step: "host_key", Fingerprint: fp}
		if len(t.Key) > 0 {
			need, kerr := sshinstall.KeyNeedsPassphrase(t.Key)
			if kerr != nil {
				writeJSONStatus(w, http.StatusUnprocessableEntity, sshCheckResult{Error: sshMessage(kerr)})
				return
			}
			res.NeedPassphrase = need && len(t.KeyPassphrase) == 0
		}
		writeJSON(w, res)
		return
	}
	if len(t.Password) == 0 && len(t.Key) == 0 {
		writeJSONStatus(w, http.StatusUnprocessableEntity, sshCheckResult{Error: "Informe a senha ou cole a chave privada."})
		return
	}
	info, err := sshinstall.Check(ctx, t)
	if err != nil {
		code := http.StatusBadGateway
		if errors.Is(err, sshinstall.ErrAuth) {
			s.sshFail(keys)
			code = http.StatusUnauthorized
		}
		if errors.Is(err, sshinstall.ErrNeedPassphrase) || errors.Is(err, sshinstall.ErrKey) {
			code = http.StatusUnprocessableEntity
		}
		writeJSONStatus(w, code, sshCheckResult{Error: sshMessage(err), NeedPassphrase: errors.Is(err, sshinstall.ErrNeedPassphrase)})
		return
	}
	res := sshCheckResult{OK: true, Step: "system", Fingerprint: info.Fingerprint, System: info.System, Distro: info.Distro,
		Arch: info.Arch, Systemd: info.Systemd, Root: info.Root, Sudo: info.Sudo}
	res.Ready = info.Systemd && (info.Arch == "amd64" || info.Arch == "arm64") && (info.Root || info.Sudo)
	switch {
	case !info.Systemd:
		res.Warning = sshMessage(sshinstall.ErrNoSystemd)
	case info.Arch != "amd64" && info.Arch != "arm64":
		res.Warning = sshMessage(sshinstall.ErrArch)
	case !info.Root && !info.Sudo:
		res.Warning = sshMessage(sshinstall.ErrNoSudo)
	}
	writeJSON(w, res)
}

// handleSSHInstall creates the invitation and runs the installation on the machine, streaming the
// output as text (POST /servers/ssh/install: name + the check's fields, fingerprint required).
// Failures before the stream starts are JSON {error} with a 4xx/5xx status; once it started, the
// last line is "[ok] …" or "[erro] …".
func (s *Server) handleSSHInstall(w http.ResponseWriter, r *http.Request) {
	t, msg := sshTarget(w, r)
	defer t.Wipe()
	bad := func(code int, m string) { writeJSONStatus(w, code, map[string]any{"ok": false, "error": m}) }
	if msg != "" {
		bad(http.StatusUnprocessableEntity, msg)
		return
	}
	if t.HostKeyFP == "" {
		bad(http.StatusUnprocessableEntity, sshMessage(sshinstall.ErrNoFingerprint))
		return
	}
	if len(t.Password) == 0 && len(t.Key) == 0 {
		bad(http.StatusUnprocessableEntity, "Informe a senha ou cole a chave privada.")
		return
	}
	keys := s.sshKeys(r, t)
	if s.sshLocked(keys) {
		bad(http.StatusTooManyRequests, "Muitas tentativas de SSH. Aguarde um minuto.")
		return
	}
	name := strings.TrimSpace(r.PostFormValue("name"))
	inv, code, m := s.newInvite(r, name)
	if m != "" {
		bad(code, m)
		return
	}
	cmd := s.currentHub().InstallCommandRoot(inv.addr, inv.token)

	// Detached from the request: a closed tab must not cut the installation halfway (the agent
	// half-installed, the invitation spent); only the time limit ends it.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), sshInstallTimeout)
	defer cancel()
	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Now().Add(sshInstallTimeout + 10*time.Second))
	h := w.Header()
	h.Set("Content-Type", "text/plain; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	out := &flushWriter{w: w, rc: rc}
	err := sshinstall.Install(ctx, t, cmd, out)
	if err != nil {
		if errors.Is(err, sshinstall.ErrAuth) {
			s.sshFail(keys)
		}
		fmt.Fprintf(w, "\n[erro] %s\n", sshMessage(err))
		_ = rc.Flush()
		// The invitation this attempt created must not outlive it: a command nobody runs is
		// still a credential until it expires.
		s.store.RevokeInviteHash(cluster.TokenHash(inv.token))
		s.store.AddEvent("app", name, "Instalação por SSH falhou")
		return
	}
	s.store.AddEvent("app", name, "Agente instalado por SSH")
	fmt.Fprintf(w, "\n[ok] Instalação concluída. O servidor %q aparece em Servidores assim que o agente se ligar ao painel.\n", name)
	_ = rc.Flush()
}

// flushWriter sends every chunk to the browser at once; a client that left is not an error for the
// installation, which keeps running until the context ends.
type flushWriter struct {
	w  http.ResponseWriter
	rc *http.ResponseController
}

func (f *flushWriter) Write(p []byte) (int, error) {
	if _, err := f.w.Write(p); err == nil {
		_ = f.rc.Flush()
	}
	return len(p), nil
}
