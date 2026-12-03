// Package sshinstall installs the BR Panel agent on a new server over SSH (docs/adr/0010).
//
// It uses golang.org/x/crypto/ssh, which the module already depends on through x/crypto: writing
// an SSH client by hand would be far riskier than importing the reference one.
//
// Rules of the package:
//   - the host key is read in a first handshake that never authenticates (HostFingerprint); the
//     credentials are only sent to a host whose SHA256 fingerprint the user confirmed;
//   - the password or private key live only in memory, for the length of one call: nothing is
//     written to disk, to the database or to a log, and the byte buffers are wiped afterwards;
//   - the sudo password goes through stdin (`sudo -S`), never through argv;
//   - everything the remote prints is redacted before it reaches the caller's writer.
package sshinstall

import (
	"bytes"
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"io"
	"net"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
)

// Target is the machine and the credentials for one SSH session. Password and Key are wiped by
// Wipe; they are []byte so that can really happen.
type Target struct {
	Host     string
	Port     int    // 22 when zero
	User     string // root when empty
	Password []byte // login password, also the sudo password for a user that is not root
	Key      []byte // PEM private key; used instead of the password to log in
	// KeyPassphrase unlocks Key when it is encrypted; never stored, wiped by Wipe.
	KeyPassphrase []byte
	// HostKeyFP is the SHA256 fingerprint ("SHA256:…") the user confirmed. Empty is refused by
	// Check and Install: HostFingerprint is the step that discovers it.
	HostKeyFP string
}

// Wipe zeroes the secrets held by the target.
func (t *Target) Wipe() {
	clear(t.Password)
	clear(t.Key)
	clear(t.KeyPassphrase)
	t.KeyPassphrase = nil
	t.Password, t.Key = nil, nil
}

// Info is what Check learns about the machine.
type Info struct {
	Fingerprint string `json:"fingerprint"`
	System      string `json:"system"` // "Linux x86_64"
	Distro      string `json:"distro"` // PRETTY_NAME from /etc/os-release
	Arch        string `json:"arch"`   // amd64 | arm64 | the raw uname -m when unsupported
	Systemd     bool   `json:"systemd"`
	Root        bool   `json:"root"`
	Sudo        bool   `json:"sudo"` // meaningful when not root: sudo works with the given password
}

// Errors the screen turns into messages (their text is already user-facing, in Portuguese).
var (
	ErrHostKeyMismatch = errors.New("a impressão digital do servidor mudou ou não confere com a que você confirmou; nada foi enviado")
	ErrAuth            = errors.New("usuário, senha ou chave recusados pelo servidor")
	ErrUnreachable     = errors.New("não foi possível conectar: confira o endereço e se a porta SSH está aberta no firewall")
	ErrNoSystemd       = errors.New("este servidor não usa systemd, que o BR Panel exige")
	ErrArch            = errors.New("processador não suportado: o agente existe só para amd64 e arm64")
	ErrNoSudo          = errors.New("o usuário não é root e o sudo não está disponível ou não o aceita; use root ou um usuário com sudo")
	ErrSudoPassword    = errors.New("a senha não foi aceita pelo sudo")
	ErrKey             = errors.New("chave ou frase-senha inválida (use uma chave em formato OpenSSH ou PEM)")
	// ErrNeedPassphrase: the key is encrypted and no passphrase came with it.
	ErrNeedPassphrase = errors.New("a chave privada é protegida por senha: informe a frase-senha dela")
	ErrNoFingerprint  = errors.New("falta confirmar a impressão digital do servidor")
)

// RemoteError is a command that ended with a non-zero status after being started.
type RemoteError struct{ Code int }

func (e *RemoteError) Error() string {
	return fmt.Sprintf("a instalação terminou com erro (código %d); veja a saída acima", e.Code)
}

const (
	dialTimeout      = 10 * time.Second
	handshakeTimeout = 15 * time.Second
	probeTimeout     = 30 * time.Second
)

func (t *Target) addr() string {
	p := t.Port
	if p == 0 {
		p = 22
	}
	return net.JoinHostPort(t.Host, strconv.Itoa(p))
}

func (t *Target) user() string {
	if t.User == "" {
		return "root"
	}
	return t.User
}

var errStopHandshake = errors.New("host key read")

// HostFingerprint connects and returns the SHA256 fingerprint of the host key, aborting the
// handshake in the host-key callback: the SSH authentication never starts, so no credential can
// reach a host the user has not vetted yet.
func HostFingerprint(ctx context.Context, host string, port int) (string, error) {
	t := Target{Host: host, Port: port}
	var fp string
	cfg := &ssh.ClientConfig{
		User: "root",
		HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
			fp = ssh.FingerprintSHA256(key)
			return errStopHandshake
		},
		Timeout: dialTimeout,
	}
	conn, err := dial(ctx, t.addr())
	if err != nil {
		return "", err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(handshakeTimeout))
	// The callback always refuses, so the handshake never completes and there is no client to close.
	_, _, _, err = ssh.NewClientConn(conn, t.addr(), cfg)
	if fp != "" {
		return fp, nil
	}
	return "", fmt.Errorf("%w: %v", ErrUnreachable, err)
}

func dial(ctx context.Context, addr string) (net.Conn, error) {
	d := net.Dialer{Timeout: dialTimeout}
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, ErrUnreachable
	}
	return conn, nil
}

// session is an authenticated connection.
type session struct {
	cl *ssh.Client
	t  *Target
}

func (s *session) close() { _ = s.cl.Close() }

// connect checks the host key against t.HostKeyFP and only then authenticates.
func connect(ctx context.Context, t *Target) (*session, error) {
	if t.HostKeyFP == "" {
		return nil, ErrNoFingerprint
	}
	want := strings.TrimPrefix(strings.TrimSpace(t.HostKeyFP), "SHA256:")
	var methods []ssh.AuthMethod
	if len(t.Key) > 0 {
		signer, err := parseKey(t.Key, t.KeyPassphrase)
		if err != nil {
			return nil, err
		}
		methods = append(methods, ssh.PublicKeys(signer))
	} else if len(t.Password) > 0 {
		pw := string(t.Password)
		methods = append(methods, ssh.Password(pw), ssh.KeyboardInteractive(func(_, _ string, qs []string, _ []bool) ([]string, error) {
			ans := make([]string, len(qs))
			for i := range ans {
				ans[i] = pw
			}
			return ans, nil
		}))
	} else {
		return nil, ErrAuth
	}
	mismatch := false
	cfg := &ssh.ClientConfig{
		User: t.user(),
		Auth: methods,
		HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
			got := strings.TrimPrefix(ssh.FingerprintSHA256(key), "SHA256:")
			if subtle.ConstantTimeCompare([]byte(got), []byte(want)) != 1 {
				mismatch = true
				return ErrHostKeyMismatch
			}
			return nil
		},
		Timeout: dialTimeout,
	}
	conn, err := dial(ctx, t.addr())
	if err != nil {
		return nil, err
	}
	_ = conn.SetDeadline(time.Now().Add(handshakeTimeout))
	c, chans, reqs, err := ssh.NewClientConn(conn, t.addr(), cfg)
	if err != nil {
		_ = conn.Close()
		switch {
		case mismatch:
			return nil, ErrHostKeyMismatch
		case strings.Contains(err.Error(), "unable to authenticate"):
			return nil, ErrAuth
		}
		return nil, fmt.Errorf("%w: %v", ErrUnreachable, err)
	}
	_ = conn.SetDeadline(time.Time{})
	cl := ssh.NewClient(c, chans, reqs)
	// A cancelled context (the browser left) must tear the connection down.
	go func() {
		<-ctx.Done()
		_ = cl.Close()
	}()
	return &session{cl: cl, t: t}, nil
}

// run executes one remote command. stdin is written then closed; output goes to out.
func (s *session) run(cmd string, stdin []byte, out io.Writer) error {
	sess, err := s.cl.NewSession()
	if err != nil {
		return err
	}
	defer sess.Close()
	w := &lockedWriter{w: out}
	sess.Stdout, sess.Stderr = w, w
	in, err := sess.StdinPipe()
	if err != nil {
		return err
	}
	if err := sess.Start(cmd); err != nil {
		return err
	}
	if len(stdin) > 0 {
		_, _ = in.Write(stdin)
	}
	_ = in.Close()
	return sess.Wait()
}

type lockedWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (l *lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}

// quote makes s one safe word for a POSIX shell.
func quote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// probeScript prints what Check and Install need to know; it never prints a secret.
const probeScript = `echo "sys=$(uname -sm)"; ` +
	`echo "uid=$(id -u)"; ` +
	`if command -v systemctl >/dev/null 2>&1 && [ -d /run/systemd/system ]; then echo systemd=yes; else echo systemd=no; fi; ` +
	`echo "distro=$(. /etc/os-release 2>/dev/null; echo "$PRETTY_NAME")"; ` +
	`if command -v sudo >/dev/null 2>&1; then echo sudo=yes; else echo sudo=no; fi`

func parseProbe(s, fp string) Info {
	in := Info{Fingerprint: fp}
	for _, line := range strings.Split(s, "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok {
			continue
		}
		switch k {
		case "sys":
			in.System = v
			if f := strings.Fields(v); len(f) == 2 {
				switch f[1] {
				case "x86_64", "amd64":
					in.Arch = "amd64"
				case "aarch64", "arm64":
					in.Arch = "arm64"
				default:
					in.Arch = f[1]
				}
			}
		case "uid":
			in.Root = v == "0"
		case "systemd":
			in.Systemd = v == "yes"
		case "distro":
			in.Distro = v
		case "sudo":
			in.Sudo = v == "yes"
		}
	}
	return in
}

func (s *session) probe() (Info, error) {
	var buf bytes.Buffer
	if err := s.run("sh -c "+quote(probeScript), nil, &buf); err != nil {
		return Info{}, fmt.Errorf("não foi possível ler os dados do servidor: %w", err)
	}
	return parseProbe(buf.String(), ""), nil
}

// sudoCheck confirms the user may run commands as root with the password given.
func (s *session) sudoCheck() error {
	var buf bytes.Buffer
	cmd, stdin := "LC_ALL=C sudo -n -p '' true", []byte(nil)
	if len(s.t.Password) > 0 {
		cmd = "LC_ALL=C sudo -S -p '' true"
		stdin = append(append([]byte{}, s.t.Password...), '\n')
		defer clear(stdin)
	}
	err := s.run(cmd, stdin, &buf)
	if err == nil {
		return nil
	}
	low := strings.ToLower(buf.String())
	switch {
	case strings.Contains(low, "not found"):
		return ErrNoSudo
	case strings.Contains(low, "not in the sudoers"), strings.Contains(low, "may not run sudo"):
		return ErrNoSudo
	case strings.Contains(low, "incorrect password"), strings.Contains(low, "try again"), strings.Contains(low, "a password is required"), strings.Contains(low, "sorry"):
		return ErrSudoPassword
	}
	return ErrNoSudo
}

// Check authenticates (after the host key matched) and reports what the machine is.
func Check(ctx context.Context, t Target) (Info, error) {
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	s, err := connect(ctx, &t)
	if err != nil {
		return Info{}, err
	}
	defer s.close()
	in, err := s.probe()
	if err != nil {
		return Info{}, err
	}
	in.Fingerprint = t.HostKeyFP
	if !in.Root && in.Sudo {
		in.Sudo = s.sudoCheck() == nil
	}
	return in, nil
}

var tokenRe = regexp.MustCompile(`brj_[0-9a-f]{64}`)

// Install runs cmd (the invitation command, without sudo: see cluster.Hub.InstallCommandRoot) on
// the machine and streams its output to out. A user that is not root runs it through
// `sudo -S`, with the password on stdin. The machine is probed first so the usual problems (no
// systemd, unsupported processor, no sudo) come as clear errors instead of a half-run script.
func Install(ctx context.Context, t Target, cmd string, out io.Writer) error {
	defer t.Wipe()
	red := newRedactor(out, redactWords(t, cmd))
	defer red.Flush()
	s, err := connect(ctx, &t)
	if err != nil {
		return err
	}
	defer s.close()
	in, err := s.probe()
	if err != nil {
		return err
	}
	fmt.Fprintf(red, "==> Conectado a %s (%s)\n", t.Host, strings.TrimSpace(in.System+" "+in.Distro))
	switch {
	case !in.Systemd:
		return ErrNoSystemd
	case in.Arch != "amd64" && in.Arch != "arm64":
		return ErrArch
	}
	remote, stdin := cmd, []byte(nil)
	if !in.Root {
		if !in.Sudo {
			return ErrNoSudo
		}
		if err := s.sudoCheck(); err != nil {
			return err
		}
		remote = "LC_ALL=C sudo -n -p '' sh -c " + quote(cmd)
		if len(t.Password) > 0 {
			remote = "LC_ALL=C sudo -S -p '' sh -c " + quote(cmd)
			stdin = append(append([]byte{}, t.Password...), '\n')
			defer clear(stdin)
		}
	}
	err = s.run(remote, stdin, red)
	var ee *ssh.ExitError
	if errors.As(err, &ee) {
		return &RemoteError{Code: ee.ExitStatus()}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

// redactWords lists what must never appear in the output: the password, the invitation token and
// the lines of the private key.
func redactWords(t Target, cmd string) [][]byte {
	var w [][]byte
	if len(t.Password) >= 4 {
		w = append(w, append([]byte{}, t.Password...))
	}
	if tok := tokenRe.FindString(cmd); tok != "" {
		w = append(w, []byte(tok))
	}
	if len(t.KeyPassphrase) >= 4 {
		w = append(w, append([]byte{}, t.KeyPassphrase...))
	}
	for _, l := range bytes.Split(t.Key, []byte("\n")) {
		if l = bytes.TrimSpace(l); len(l) >= 16 && !bytes.HasPrefix(l, []byte("-----")) {
			w = append(w, append([]byte{}, l...))
		}
	}
	return w
}

// redactor replaces the secret words with *** line by line, so a word split between two writes is
// still caught (a line is only released once complete).
type redactor struct {
	mu    sync.Mutex
	out   io.Writer
	words [][]byte
	buf   []byte
}

func newRedactor(out io.Writer, words [][]byte) *redactor { return &redactor{out: out, words: words} }

func (r *redactor) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.buf = append(r.buf, p...)
	for {
		i := bytes.IndexByte(r.buf, '\n')
		if i < 0 {
			if len(r.buf) > 8192 { // a runaway line: release it rather than grow without bound
				r.emit(r.buf)
				r.buf = r.buf[:0]
			}
			break
		}
		r.emit(r.buf[:i+1])
		r.buf = r.buf[i+1:]
	}
	return len(p), nil
}

func (r *redactor) emit(line []byte) {
	for _, w := range r.words {
		line = bytes.ReplaceAll(line, w, []byte("***"))
	}
	_, _ = r.out.Write(line)
}

// Flush releases the last, unfinished line and wipes the buffer.
func (r *redactor) Flush() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.buf) > 0 {
		r.emit(r.buf)
	}
	clear(r.buf)
	r.buf = nil
	for _, w := range r.words {
		clear(w)
	}
}
