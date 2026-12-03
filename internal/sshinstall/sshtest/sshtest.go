// Package sshtest is an in-process SSH server for tests: it listens on 127.0.0.1, accepts one
// password and/or one public key, records every command with what came on its stdin and answers
// through a handler. No network beyond loopback.
package sshtest

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"

	"golang.org/x/crypto/ssh"
)

// Call is one exec request received.
type Call struct {
	Cmd   string
	Stdin string
}

// Handler answers a command: what it prints and its exit status.
type Handler func(c Call) (out string, code int)

// Server is a running fake SSH server.
type Server struct {
	Addr          string // 127.0.0.1:port
	Host          string
	Port          int
	Fingerprint   string // SHA256:… of its host key
	Password      string
	AuthorizedKey ssh.PublicKey // optional
	Handler       Handler

	mu    sync.Mutex
	calls []Call
	auths int // password/key attempts that reached authentication
}

var errDenied = errors.New("denied")

// New starts the server; it stops when the test ends.
func New(t *testing.T, password string, h Handler) *Server {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{Password: password, Handler: h, Fingerprint: ssh.FingerprintSHA256(signer.PublicKey())}
	s.Addr = ln.Addr().String()
	host, port, _ := net.SplitHostPort(s.Addr)
	s.Host = host
	s.Port, _ = strconv.Atoi(port)
	cfg := &ssh.ServerConfig{
		PasswordCallback: func(_ ssh.ConnMetadata, pw []byte) (*ssh.Permissions, error) {
			s.mu.Lock()
			s.auths++
			s.mu.Unlock()
			if s.Password != "" && string(pw) == s.Password {
				return nil, nil
			}
			return nil, errDenied
		},
		PublicKeyCallback: func(_ ssh.ConnMetadata, k ssh.PublicKey) (*ssh.Permissions, error) {
			s.mu.Lock()
			s.auths++
			s.mu.Unlock()
			if s.AuthorizedKey != nil && string(k.Marshal()) == string(s.AuthorizedKey.Marshal()) {
				return nil, nil
			}
			return nil, errDenied
		},
	}
	cfg.AddHostKey(signer)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go s.serve(c, cfg)
		}
	}()
	t.Cleanup(func() { _ = ln.Close() })
	return s
}

// Calls returns the commands received so far.
func (s *Server) Calls() []Call {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Call(nil), s.calls...)
}

// AuthAttempts is how many password or key attempts reached the server.
func (s *Server) AuthAttempts() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.auths
}

func (s *Server) serve(c net.Conn, cfg *ssh.ServerConfig) {
	defer c.Close()
	sc, chans, reqs, err := ssh.NewServerConn(c, cfg)
	if err != nil {
		return
	}
	defer sc.Close()
	go ssh.DiscardRequests(reqs)
	for nc := range chans {
		if nc.ChannelType() != "session" {
			_ = nc.Reject(ssh.UnknownChannelType, "no")
			continue
		}
		ch, creqs, err := nc.Accept()
		if err != nil {
			continue
		}
		go s.session(ch, creqs)
	}
}

func (s *Server) session(ch ssh.Channel, reqs <-chan *ssh.Request) {
	defer ch.Close()
	for r := range reqs {
		if r.Type != "exec" {
			_ = r.Reply(false, nil)
			continue
		}
		var p struct{ Cmd string }
		if err := ssh.Unmarshal(r.Payload, &p); err != nil {
			_ = r.Reply(false, nil)
			continue
		}
		_ = r.Reply(true, nil)
		stdin, _ := io.ReadAll(io.LimitReader(ch, 1<<20)) // the client closes stdin after writing
		call := Call{Cmd: p.Cmd, Stdin: string(stdin)}
		s.mu.Lock()
		s.calls = append(s.calls, call)
		s.mu.Unlock()
		out, code := "", 0
		if s.Handler != nil {
			out, code = s.Handler(call)
		}
		_, _ = io.WriteString(ch, out)
		_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Code uint32 }{uint32(code)}))
		return
	}
}

// Linux is a Handler that behaves like a healthy machine with systemd on amd64: the probe says
// who the user is (uid), a sudo check succeeds and any other command prints a short log.
func Linux(uid int) Handler {
	return func(c Call) (string, int) {
		switch {
		case strings.Contains(c.Cmd, "uname -sm"):
			u := "uid=0"
			if uid != 0 {
				u = "uid=1000"
			}
			return "sys=Linux x86_64\n" + u + "\nsystemd=yes\ndistro=Debian GNU/Linux 12\nsudo=yes\n", 0
		case strings.HasSuffix(strings.TrimSpace(c.Cmd), "true"):
			return "", 0
		}
		return "==> Baixando o agente\nOK: instalado\n", 0
	}
}
