package cluster

import (
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestIdentityIsStable(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "cluster")
	a, err := LoadOrCreate(dir)
	if err != nil {
		t.Fatal(err)
	}
	b, err := LoadOrCreate(dir)
	if err != nil {
		t.Fatal(err)
	}
	if a.Pin() != b.Pin() || !strings.HasPrefix(a.Pin(), "sha256//") {
		t.Fatalf("o pin precisa sobreviver a um reinício: %s %s", a.Pin(), b.Pin())
	}
	for _, f := range []string{"ca.key", "server.key", "ca.pem"} {
		if st, err := os.Stat(filepath.Join(dir, f)); err != nil || st.Mode().Perm() != 0o600 {
			t.Errorf("%s: %v %v", f, st, err)
		}
	}
}

func TestSignAgent(t *testing.T) {
	id, err := LoadOrCreate(filepath.Join(t.TempDir(), "c"))
	if err != nil {
		t.Fatal(err)
	}
	_, key, _ := ed25519.GenerateKey(rand.Reader)
	csr, _ := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{Subject: pkix.Name{CommonName: "qualquer"}}, key)
	der, err := id.SignAgent("srv2", csr)
	if err != nil {
		t.Fatal(err)
	}
	c, _ := x509.ParseCertificate(der)
	if c.Subject.CommonName != "srv2" {
		t.Fatalf("o nome vem do convite, não do agente: %q", c.Subject.CommonName)
	}
	if _, err := c.Verify(x509.VerifyOptions{Roots: id.CAPool(), KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}); err != nil {
		t.Fatalf("certificado do agente não verifica com a CA: %v", err)
	}

	tampered := append([]byte{}, csr...)
	tampered[len(tampered)-5] ^= 0xff
	if _, err := id.SignAgent("srv2", tampered); err == nil {
		t.Fatal("pedido com assinatura adulterada deveria ser recusado")
	}
	ek, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	ecsr, _ := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{}, ek)
	if _, err := id.SignAgent("srv2", ecsr); err == nil {
		t.Fatal("só chaves ed25519")
	}
}

func TestInstallScript(t *testing.T) {
	id, err := LoadOrCreate(filepath.Join(t.TempDir(), "c"))
	if err != nil {
		t.Fatal(err)
	}
	h := (&Hub{ID: id}).Handler()
	r := httptest.NewRequest("GET", "/agent/install.sh", nil)
	r.Host = "192.0.2.10:7443"
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	body := w.Body.String()
	if w.Code != 200 || !strings.Contains(body, "PANEL='192.0.2.10:7443'") || !strings.Contains(body, id.Pin()) {
		t.Fatalf("script: %d %s", w.Code, body)
	}
	if strings.Contains(body, "--token") {
		t.Fatal("o convite não pode ir no argv do agente")
	}
	for _, host := range []string{"x';rm -rf /;'", "a b:1", "host"} {
		r := httptest.NewRequest("GET", "/agent/install.sh", nil)
		r.Host = host
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 400 {
			t.Errorf("Host %q deveria ser recusado: %d", host, w.Code)
		}
	}
	cmd := (&Hub{ID: id}).InstallCommand("192.0.2.10:7443", "brj_x")
	if !strings.Contains(cmd, "--pinnedpubkey '"+id.Pin()+"'") || !strings.HasSuffix(cmd, "sudo sh -s -- brj_x") {
		t.Fatalf("comando: %s", cmd)
	}
}
