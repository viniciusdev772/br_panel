package agent

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/hashicorp/yamux"

	"github.com/viniciusdev772/br_panel/internal/cluster"
	"github.com/viniciusdev772/br_panel/internal/node"
)

// Config is what the agent keeps in <dir>/agent.json after joining. It holds no secret: the
// private key is in agent.key (0600) and never leaves this machine.
type Config struct {
	Panel string   `json:"panel"` // host:port of the panel's listener
	Pin   string   `json:"pin"`   // sha256//… of the listener's public key
	Name  string   `json:"name"`  // this server's name in the panel
	Roots []string `json:"roots"`
}

func paths(dir string) (cfg, key, cert string) {
	return filepath.Join(dir, "agent.json"), filepath.Join(dir, "agent.key"), filepath.Join(dir, "agent.pem")
}

// pinned returns a TLS config that trusts exactly the listener whose key matches pin. The panel's
// address may be a bare IP and its certificate is self-issued, so the pin replaces the usual chain
// and host name checks.
func pinned(pin string, certs ...tls.Certificate) *tls.Config {
	return &tls.Config{
		MinVersion:         tls.VersionTLS13,
		ServerName:         cluster.ServerName,
		InsecureSkipVerify: true, // replaced by VerifyPeerCertificate below
		Certificates:       certs,
		NextProtos:         []string{"http/1.1"},
		VerifyPeerCertificate: func(raw [][]byte, _ [][]*x509.Certificate) error {
			if len(raw) == 0 {
				return errors.New("o painel não apresentou certificado")
			}
			leaf, err := x509.ParseCertificate(raw[0])
			if err != nil {
				return err
			}
			if cluster.SPKIPin(leaf) != pin {
				return errors.New("a chave do painel não confere com a do convite (endereço errado ou alguém no meio do caminho)")
			}
			return nil
		},
	}
}

// Join redeems the invitation token at the panel, creating this server's key and certificate in dir.
func Join(ctx context.Context, dir, panel, pin, token string, hello node.Hello) (Config, error) {
	return enroll(ctx, dir, panel, pin, "/join", func(csr []byte) any {
		return cluster.JoinRequest{Token: strings.TrimSpace(token), CSR: csr, Hello: hello}
	})
}

// enroll posts the request built by mk to path at the panel and saves the key, the certificate and
// the configuration it answers with. Join and Adopt differ only in what they send.
func enroll(ctx context.Context, dir, panel, pin, path string, mk func(csr []byte) any) (Config, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return Config{}, err
	}
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return Config{}, err
	}
	csr, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{Subject: pkix.Name{CommonName: "brpanel-agent"}}, key)
	if err != nil {
		return Config{}, err
	}
	body, _ := json.Marshal(mk(csr))
	hc := &http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{TLSClientConfig: pinned(pin)}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://"+panel+path, bytes.NewReader(body))
	if err != nil {
		return Config{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := hc.Do(req)
	if err != nil {
		return Config{}, fmt.Errorf("não foi possível falar com o painel em %s: %w", panel, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
		return Config{}, errors.New(strings.TrimSpace(string(msg)))
	}
	var rep cluster.JoinReply
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&rep); err != nil {
		return Config{}, fmt.Errorf("resposta inesperada do painel: %w", err)
	}
	cfg := Config{Panel: panel, Pin: pin, Name: rep.Name, Roots: rep.Roots}
	cfgPath, keyPath, certPath := paths(dir)
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return Config{}, err
	}
	cfgJSON, _ := json.MarshalIndent(cfg, "", "  ")
	for _, f := range []struct {
		path string
		data []byte
	}{
		{keyPath, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})},
		{certPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: rep.Cert})},
		{cfgPath, cfgJSON},
	} {
		if err := os.WriteFile(f.path, f.data, 0o600); err != nil {
			return Config{}, err
		}
	}
	return cfg, nil
}

// Load reads the configuration and the client certificate saved by Join.
func Load(dir string) (Config, tls.Certificate, error) {
	cfgPath, keyPath, certPath := paths(dir)
	b, err := os.ReadFile(cfgPath)
	if err != nil {
		return Config{}, tls.Certificate{}, fmt.Errorf("este servidor ainda não entrou num painel (%w)", err)
	}
	var cfg Config
	if err := json.Unmarshal(b, &cfg); err != nil {
		return Config{}, tls.Certificate{}, err
	}
	cert, err := tls.LoadX509KeyPair(certPath, keyPath)
	if err != nil { // a renewal that stopped between its two renames (see swapIdentity)
		if c2, err2 := tls.LoadX509KeyPair(certPath+".new", keyPath); err2 == nil {
			return cfg, c2, nil
		}
	}
	return cfg, cert, err
}

// Backoff between reconnections: quick at first, at most a minute, with jitter so a panel restart
// is not hit by every agent in the same second.
func backoff(attempt int) time.Duration {
	d := time.Second << min(attempt, 6)
	d = min(d, time.Minute)
	j, _ := rand.Int(rand.Reader, big.NewInt(int64(d/2)+1))
	return d/2 + time.Duration(j.Int64())
}

// Run keeps the tunnel to the panel open and serves h over it until ctx ends.
func Run(ctx context.Context, dir string, h func(Config) http.Handler) error {
	return RunWith(ctx, dir, h, nil)
}

// RunWith is Run that also calls healthy once a tunnel has stayed up for ConfirmAfter: the sign
// that a program just installed by an update works (see ConfirmUpdate).
func RunWith(ctx context.Context, dir string, h func(Config) http.Handler, healthy func()) error {
	cfg, _, err := Load(dir)
	if err != nil {
		return err
	}
	handler := h(cfg)
	for attempt := 0; ; attempt++ {
		start := time.Now()
		_, cert, lerr := Load(dir) // read again every time: a renewal replaced the files
		var err error
		if lerr != nil {
			err = lerr
		} else {
			err = serveOnce(ctx, dir, cfg, cert, handler, healthy)
		}
		if ctx.Err() != nil {
			return nil
		}
		if errors.Is(err, errRemoved) {
			return err
		}
		if time.Since(start) > time.Minute {
			attempt = 0 // it was up for a while: this is a fresh outage
		}
		wait := backoff(attempt)
		log.Printf("sem contato com o painel (%v); tentando de novo em %s", err, wait.Round(time.Second))
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(wait):
		}
	}
}

var errRemoved = errors.New("este servidor foi removido do painel; rode o comando de convite de novo para religar")

// serveOnce dials the panel, upgrades to the tunnel and serves until it drops.
func serveOnce(ctx context.Context, dir string, cfg Config, cert tls.Certificate, h http.Handler, healthy func()) error {
	d := &tls.Dialer{NetDialer: &net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}, Config: pinned(cfg.Pin, cert)}
	raw, err := d.DialContext(ctx, "tcp", cfg.Panel)
	if err != nil {
		return err
	}
	conn := raw.(*tls.Conn)
	_ = conn.SetDeadline(time.Now().Add(30 * time.Second))
	if _, err := io.WriteString(conn, "GET /tunnel HTTP/1.1\r\nHost: "+cluster.ServerName+"\r\nConnection: Upgrade\r\nUpgrade: "+cluster.TunnelProto+"\r\n\r\n"); err != nil {
		conn.Close()
		return err
	}
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, nil)
	if err != nil {
		conn.Close()
		return err
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<10))
		conn.Close()
		if resp.StatusCode == http.StatusForbidden {
			return errRemoved
		}
		return fmt.Errorf("o painel recusou o túnel: %d %s", resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	_ = conn.SetDeadline(time.Time{})
	ycfg := yamux.DefaultConfig()
	ycfg.LogOutput = io.Discard
	ycfg.KeepAliveInterval = 20 * time.Second
	ycfg.ConnectionWriteTimeout = cluster.TunnelWriteTimeout // slow is not gone (see the hub)
	sess, err := yamux.Server(&readerConn{Conn: conn, r: br}, ycfg)
	if err != nil {
		conn.Close()
		return err
	}
	log.Printf("ligado ao painel em %s como %q", cfg.Panel, cfg.Name)
	wctx, wcancel := context.WithCancel(ctx)
	srv := &http.Server{Handler: h, ReadHeaderTimeout: 30 * time.Second, ErrorLog: log.New(io.Discard, "", 0)}
	go watchRenewal(wctx, dir, func() { _ = sess.Close() })
	if healthy != nil {
		go func() {
			select {
			case <-time.After(confirmAfter):
				healthy()
			case <-wctx.Done():
			case <-sess.CloseChan():
			}
		}()
	}
	go func() {
		select {
		case <-ctx.Done():
		case <-sess.CloseChan():
		}
		wcancel()
		_ = srv.Close()
		_ = sess.Close()
	}()
	err = srv.Serve(sess)
	if errors.Is(err, http.ErrServerClosed) || sess.IsClosed() {
		return errors.New("túnel fechado")
	}
	return err
}

type readerConn struct {
	net.Conn
	r *bufio.Reader
}

func (c *readerConn) Read(p []byte) (int, error) { return c.r.Read(p) }
