package agent

import (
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
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/viniciusdev772/br_panel/internal/cluster"
)

// renewCheckEvery is how often a connected agent looks at the age of its certificate; tests shorten it.
var renewCheckEvery = time.Hour

// Renew asks the panel for a new client certificate when the current one is past two thirds of its
// validity, and replaces the files in dir. It reports whether it did. The private key of the new
// certificate is generated here and never leaves this machine.
func Renew(ctx context.Context, dir string, now time.Time) (bool, error) {
	cfg, cert, err := Load(dir)
	if err != nil {
		return false, err
	}
	leaf, err := x509.ParseCertificate(cert.Certificate[0])
	if err != nil {
		return false, err
	}
	if !cluster.RenewDue(leaf, now) {
		return false, nil
	}
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return false, err
	}
	csr, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{Subject: pkix.Name{CommonName: "brpanel-agent"}}, key)
	if err != nil {
		return false, err
	}
	body, _ := json.Marshal(cluster.RenewRequest{CSR: csr})
	hc := &http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{TLSClientConfig: pinned(cfg.Pin, cert)}}
	defer hc.CloseIdleConnections()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://"+cfg.Panel+cluster.PathRenew, bytes.NewReader(body))
	if err != nil {
		return false, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := hc.Do(req)
	if err != nil {
		return false, fmt.Errorf("renovação do certificado: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
		return false, errors.New(strings.TrimSpace(string(msg)))
	}
	var rep cluster.RenewReply
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&rep); err != nil {
		return false, err
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return false, err
	}
	if err := swapIdentity(dir, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: rep.Cert})); err != nil {
		return false, err
	}
	return true, nil
}

// swapIdentity writes the new key and certificate next to the old ones and renames them into
// place. A crash between the two renames leaves a new key with an old certificate; Load then finds
// the pair in the ".new" files, so the agent never ends up unable to connect.
func swapIdentity(dir string, keyPEM, certPEM []byte) error {
	_, keyPath, certPath := paths(dir)
	for _, f := range []struct {
		path string
		data []byte
	}{{keyPath + ".new", keyPEM}, {certPath + ".new", certPEM}} {
		if err := os.WriteFile(f.path, f.data, 0o600); err != nil {
			return err
		}
	}
	if _, err := tls.LoadX509KeyPair(certPath+".new", keyPath+".new"); err != nil {
		return fmt.Errorf("certificado novo não confere com a chave: %w", err)
	}
	if err := os.Rename(keyPath+".new", keyPath); err != nil {
		return err
	}
	return os.Rename(certPath+".new", certPath)
}

// watchRenewal renews the certificate when due and then calls closeTunnel so the agent reconnects
// with the new one. It returns when ctx ends.
func watchRenewal(ctx context.Context, dir string, closeTunnel func()) {
	t := time.NewTicker(renewCheckEvery)
	defer t.Stop()
	for {
		rctx, cancel := context.WithTimeout(ctx, time.Minute)
		renewed, err := Renew(rctx, dir, time.Now())
		cancel()
		switch {
		case err != nil:
			log.Printf("certificado do agente: %v", err)
		case renewed:
			log.Printf("certificado do agente renovado; reconectando")
			closeTunnel()
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
