package mailcheck

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"fmt"
	"math/big"
	"net"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// fakeDNS is an in-memory resolver. Anything not listed is "not found".
type fakeDNS struct {
	txt   map[string][]string
	mx    map[string][]*net.MX
	host  map[string][]string
	addr  map[string][]string
	cname map[string]string
	srv   map[string][]*net.SRV // key "service.proto.name"
	err   error                 // returned for every TXT lookup when set
}

func nf(name string) error { return &net.DNSError{Err: "no such host", Name: name, IsNotFound: true} }

func (f *fakeDNS) LookupTXT(_ context.Context, n string) ([]string, error) {
	if f.err != nil {
		return nil, f.err
	}
	if v, ok := f.txt[n]; ok {
		return v, nil
	}
	return nil, nf(n)
}
func (f *fakeDNS) LookupMX(_ context.Context, n string) ([]*net.MX, error) {
	if v, ok := f.mx[n]; ok {
		return v, nil
	}
	return nil, nf(n)
}
func (f *fakeDNS) LookupHost(_ context.Context, n string) ([]string, error) {
	if v, ok := f.host[n]; ok {
		return v, nil
	}
	return nil, nf(n)
}
func (f *fakeDNS) LookupAddr(_ context.Context, a string) ([]string, error) {
	if v, ok := f.addr[a]; ok {
		return v, nil
	}
	return nil, nf(a)
}
func (f *fakeDNS) LookupCNAME(_ context.Context, n string) (string, error) {
	if v, ok := f.cname[n]; ok {
		return v, nil
	}
	return n + ".", nil
}
func (f *fakeDNS) LookupSRV(_ context.Context, s, p, n string) (string, []*net.SRV, error) {
	if v, ok := f.srv[s+"."+p+"."+n]; ok {
		return "", v, nil
	}
	return "", nil, nf(n)
}

// testPKI makes a CA and a certificate for names valid from -1h to +validFor.
var (
	caOnce sync.Once
	caKey  *ecdsa.PrivateKey
	caCert *x509.Certificate
)

func testPKI(t *testing.T, validFor time.Duration, names ...string) (*x509.CertPool, tls.Certificate) {
	t.Helper()
	caOnce.Do(func() { // one CA for the whole test run, so every certificate chains to the same pool
		caKey, _ = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		tpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test ca"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(240 * time.Hour),
			IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
		der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &caKey.PublicKey, caKey)
		if err != nil {
			panic(err)
		}
		caCert, _ = x509.ParseCertificate(der)
	})
	ca := caCert
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tpl := &x509.Certificate{SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: names[0]}, DNSNames: names, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(validFor),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, tpl, ca, &key.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(ca)
	return pool, tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

// mailSrv is a tiny SMTP server for the fake dialer.
type mailSrv struct {
	banner    string // greeting host
	ehlo      string
	starttls  bool
	implicit  bool
	cert      tls.Certificate
	openRelay bool
}

func (m mailSrv) serve(l net.Listener) {
	for {
		c, err := l.Accept()
		if err != nil {
			return
		}
		go m.handle(c)
	}
}

func (m mailSrv) handle(c net.Conn) {
	defer c.Close()
	cfg := &tls.Config{Certificates: []tls.Certificate{m.cert}}
	if m.implicit {
		c = tls.Server(c, cfg)
		if err := c.(*tls.Conn).Handshake(); err != nil {
			return
		}
	}
	r := bufio.NewReader(c)
	fmt.Fprintf(c, "220 %s ESMTP test\r\n", m.banner)
	for {
		l, err := r.ReadString('\n')
		if err != nil {
			return
		}
		u := strings.ToUpper(strings.TrimSpace(l))
		switch {
		case strings.HasPrefix(u, "EHLO"):
			if m.starttls {
				fmt.Fprintf(c, "250-%s hello\r\n250-STARTTLS\r\n250 8BITMIME\r\n", m.ehlo)
			} else {
				fmt.Fprintf(c, "250 %s hello\r\n", m.ehlo)
			}
		case u == "STARTTLS":
			fmt.Fprint(c, "220 go ahead\r\n")
			tc := tls.Server(c, cfg)
			if tc.Handshake() != nil {
				return
			}
			c = tc
			r = bufio.NewReader(c)
		case strings.HasPrefix(u, "MAIL FROM"):
			fmt.Fprint(c, "250 ok\r\n")
		case strings.HasPrefix(u, "RCPT TO"):
			if m.openRelay {
				fmt.Fprint(c, "250 ok\r\n")
			} else {
				fmt.Fprint(c, "550 5.7.1 relay denied\r\n")
			}
		case u == "RSET":
			fmt.Fprint(c, "250 ok\r\n")
		case u == "QUIT":
			fmt.Fprint(c, "221 bye\r\n")
			return
		default:
			fmt.Fprint(c, "502 no\r\n")
		}
	}
}

// fakeDialer maps "host:port" to local listeners; anything else fails as the given error.
type fakeDialer struct {
	routes map[string]string
	fail   error
	dialed []string
	mu     sync.Mutex
}

func (d *fakeDialer) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	d.mu.Lock()
	d.dialed = append(d.dialed, addr)
	d.mu.Unlock()
	if to, ok := d.routes[addr]; ok {
		return (&net.Dialer{}).DialContext(ctx, "tcp", to)
	}
	if d.fail != nil {
		return nil, d.fail
	}
	return nil, fmt.Errorf("dial %s: %w", addr, syscall.ECONNREFUSED)
}

func listen(t *testing.T, m mailSrv) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go m.serve(l)
	return l.Addr().String()
}
