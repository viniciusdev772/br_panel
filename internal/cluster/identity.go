// Package cluster is the panel's side of the other servers (docs/adr/0010): its own certificate
// authority, the invitations, the TLS listener the agents dial and the tunnels they keep open.
//
// Trust works without a domain or a public CA. The install command carries the SHA-256 of the
// listener's public key (the same "pin" curl's --pinnedpubkey takes); the agent checks it before
// sending the one-time invitation, then gets a client certificate signed by the panel's CA. From
// then on both sides authenticate every connection: the agent by the pin, the panel by the CA and
// the certificate fingerprint it recorded.
package cluster

import (
	"crypto"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"time"
)

// ServerName is the name in the listener's certificate; agents verify it instead of an IP or a
// domain, which may change.
const ServerName = "brpanel-cluster"

// ClientCertLife is how long an agent certificate lasts; the agent renews it well before.
const ClientCertLife = 365 * 24 * time.Hour

// Identity is the panel's CA and the listener's certificate, kept in <data>/cluster (0600).
type Identity struct {
	ca     *x509.Certificate
	caKey  ed25519.PrivateKey
	server tls.Certificate
	pin    string
}

// Pin is the SHA-256 of the listener's public key, in curl's --pinnedpubkey form (sha256//BASE64).
func (id *Identity) Pin() string { return id.pin }

// CAPool returns the pool that verifies agent certificates.
func (id *Identity) CAPool() *x509.CertPool {
	p := x509.NewCertPool()
	p.AddCert(id.ca)
	return p
}

// ServerCert is the listener's certificate.
func (id *Identity) ServerCert() tls.Certificate { return id.server }

// SPKIPin computes the pin of a certificate.
func SPKIPin(c *x509.Certificate) string {
	sum := sha256.Sum256(c.RawSubjectPublicKeyInfo)
	return "sha256//" + base64.StdEncoding.EncodeToString(sum[:])
}

// Fingerprint is the SHA-256 of a certificate, the identity of an agent in the store.
func Fingerprint(der []byte) string {
	sum := sha256.Sum256(der)
	return hex.EncodeToString(sum[:])
}

// LoadOrCreate opens the identity in dir, creating it on first use.
func LoadOrCreate(dir string) (*Identity, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	caPEM, keyPEM := filepath.Join(dir, "ca.pem"), filepath.Join(dir, "ca.key")
	srvPEM, srvKey := filepath.Join(dir, "server.pem"), filepath.Join(dir, "server.key")
	if _, err := os.Stat(caPEM); errors.Is(err, os.ErrNotExist) {
		if err := create(caPEM, keyPEM, srvPEM, srvKey); err != nil {
			return nil, fmt.Errorf("criando a autoridade dos servidores: %w", err)
		}
	}
	ca, caKey, err := readPair(caPEM, keyPEM)
	if err != nil {
		return nil, err
	}
	srv, err := tls.LoadX509KeyPair(srvPEM, srvKey)
	if err != nil {
		return nil, err
	}
	leaf, err := x509.ParseCertificate(srv.Certificate[0])
	if err != nil {
		return nil, err
	}
	srv.Certificate = append(srv.Certificate, ca.Raw) // the agent sees the chain
	return &Identity{ca: ca, caKey: caKey, server: srv, pin: SPKIPin(leaf)}, nil
}

func serial() *big.Int {
	n, _ := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 126))
	return n
}

func create(caPEM, caKeyPath, srvPEM, srvKeyPath string) error {
	_, caKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	now := time.Now()
	caTpl := &x509.Certificate{
		SerialNumber: serial(), Subject: pkix.Name{CommonName: "BR Panel - servidores"},
		NotBefore: now.Add(-time.Hour), NotAfter: now.AddDate(20, 0, 0),
		IsCA: true, BasicConstraintsValid: true, MaxPathLenZero: true,
		KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTpl, caTpl, caKey.Public(), caKey)
	if err != nil {
		return err
	}
	ca, _ := x509.ParseCertificate(caDER)
	_, srvKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	srvTpl := &x509.Certificate{
		SerialNumber: serial(), Subject: pkix.Name{CommonName: ServerName}, DNSNames: []string{ServerName},
		NotBefore: now.Add(-time.Hour), NotAfter: now.AddDate(20, 0, 0),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	srvDER, err := x509.CreateCertificate(rand.Reader, srvTpl, ca, srvKey.Public(), caKey)
	if err != nil {
		return err
	}
	for _, f := range []struct {
		path, typ string
		der       []byte
		key       crypto.PrivateKey
	}{{caPEM, "CERTIFICATE", caDER, nil}, {caKeyPath, "", nil, caKey}, {srvPEM, "CERTIFICATE", srvDER, nil}, {srvKeyPath, "", nil, srvKey}} {
		var block *pem.Block
		if f.key != nil {
			der, err := x509.MarshalPKCS8PrivateKey(f.key)
			if err != nil {
				return err
			}
			block = &pem.Block{Type: "PRIVATE KEY", Bytes: der}
		} else {
			block = &pem.Block{Type: f.typ, Bytes: f.der}
		}
		if err := os.WriteFile(f.path, pem.EncodeToMemory(block), 0o600); err != nil {
			return err
		}
	}
	return nil
}

func readPair(certPath, keyPath string) (*x509.Certificate, ed25519.PrivateKey, error) {
	cb, err := os.ReadFile(certPath)
	if err != nil {
		return nil, nil, err
	}
	kb, err := os.ReadFile(keyPath)
	if err != nil {
		return nil, nil, err
	}
	cblk, _ := pem.Decode(cb)
	kblk, _ := pem.Decode(kb)
	if cblk == nil || kblk == nil {
		return nil, nil, errors.New("certificado ou chave da autoridade ilegível")
	}
	c, err := x509.ParseCertificate(cblk.Bytes)
	if err != nil {
		return nil, nil, err
	}
	k, err := x509.ParsePKCS8PrivateKey(kblk.Bytes)
	if err != nil {
		return nil, nil, err
	}
	ek, ok := k.(ed25519.PrivateKey)
	if !ok {
		return nil, nil, errors.New("chave da autoridade de tipo inesperado")
	}
	return c, ek, nil
}

// SignAgent signs a client certificate for the server called name from its certificate request,
// after checking the request's own signature (the agent proves it holds the private key).
func (id *Identity) SignAgent(name string, csrDER []byte) ([]byte, error) {
	return id.SignAgentFor(name, csrDER, 0)
}

// parseCSR reads a certificate request and checks what SignAgentFor requires of it: its own
// signature (the agent holds the private key) and an ed25519 key.
func parseCSR(csrDER []byte) (*x509.CertificateRequest, error) {
	csr, err := x509.ParseCertificateRequest(csrDER)
	if err != nil {
		return nil, fmt.Errorf("pedido de certificado inválido: %w", err)
	}
	if err := csr.CheckSignature(); err != nil {
		return nil, fmt.Errorf("pedido de certificado com assinatura inválida: %w", err)
	}
	if _, ok := csr.PublicKey.(ed25519.PublicKey); !ok {
		return nil, errors.New("o agente deve usar uma chave ed25519")
	}
	return csr, nil
}

// checkCSR reports whether SignAgentFor would accept the request.
func checkCSR(csrDER []byte) error {
	_, err := parseCSR(csrDER)
	return err
}

// SignAgentFor is SignAgent with an explicit validity (zero means ClientCertLife).
func (id *Identity) SignAgentFor(name string, csrDER []byte, life time.Duration) ([]byte, error) {
	if life <= 0 {
		life = ClientCertLife
	}
	csr, err := parseCSR(csrDER)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	tpl := &x509.Certificate{
		SerialNumber: serial(), Subject: pkix.Name{CommonName: name},
		NotBefore: now.Add(-min(time.Hour, life/100)), NotAfter: now.Add(life),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}
	return x509.CreateCertificate(rand.Reader, tpl, id.ca, csr.PublicKey, id.caKey)
}
