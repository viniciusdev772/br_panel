package deploy

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/viniciusdev772/br_panel/internal/store"
)

func TestLBHealthThresholdsFailoverAndRecovery(t *testing.T) {
	d, st, _ := newLBTestDeployer(t)
	ctx := context.Background()

	dnsCalls := [][]string{}
	dnsCurrent := []string{}
	d.SetDNS = func(_ context.Context, domain string, ips, _ []string) (string, []string, error) {
		if domain == "api.example.com" {
			dnsCalls = append(dnsCalls, slices.Clone(ips))
			dnsCurrent = slices.Clone(ips)
		}
		return "atualizado", nil, nil
	}
	d.ListDNS = func(_ context.Context, domain string) ([]string, error) {
		if domain == "api.example.com" {
			return slices.Clone(dnsCurrent), nil
		}
		return nil, nil
	}

	if _, err := d.LBAdd(ctx, "api.example.com", "api-srv2"); err != nil {
		t.Fatal(err)
	}
	dnsCalls = nil

	// Injectable fake clock.
	clock := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	d.lb.now = func() time.Time { return clock }

	// Subscribe to events to verify notifications receive TopicUnhealthy transitions.
	var evMu sync.Mutex
	var events []store.Event
	st.Subscribe(func(ev store.Event) {
		evMu.Lock()
		events = append(events, ev)
		evMu.Unlock()
	})

	failByIP := map[string]error{}
	d.lb.probe = func(_ context.Context, domain, ip, path string, _ bool) error {
		return failByIP[ip]
	}

	// 2 consecutive failures on srv2 (192.0.2.20): NOT removed yet.
	failByIP["192.0.2.20"] = errors.New("HTTP 503")
	for i := 0; i < 2; i++ {
		clock = clock.Add(LBHealthInterval)
		d.CheckLBOnce(ctx)
	}
	if len(dnsCalls) != 0 {
		t.Fatalf("2 falhas não devem mexer no DNS: %v", dnsCalls)
	}

	// 3rd consecutive failure removes 192.0.2.20 from DNS and emits TopicUnhealthy event.
	clock = clock.Add(LBHealthInterval)
	d.CheckLBOnce(ctx)
	if len(dnsCalls) != 1 || !slices.Equal(dnsCalls[0], []string{"192.0.2.10"}) {
		t.Fatalf("após 3 falhas esperava DNS só com líder: %v", dnsCalls)
	}
	status, err := d.LBStatus(ctx, "api.example.com")
	if err != nil {
		t.Fatal(err)
	}
	if status.Members[1].Healthy || status.Members[1].InDNS || status.Members[1].Fails != 3 || status.Members[1].LastError != "HTTP 503" || !status.Members[1].LastCheck.Equal(clock) {
		t.Errorf("estado de api-srv2 inesperado: %+v", status.Members[1])
	}

	// 1 success is not enough to return to DNS.
	delete(failByIP, "192.0.2.20")
	clock = clock.Add(LBHealthInterval)
	d.CheckLBOnce(ctx)
	if len(dnsCalls) != 1 {
		t.Fatalf("1 sucesso não deve devolver ao DNS: %v", dnsCalls)
	}

	// 2nd consecutive success returns 192.0.2.20 to DNS.
	clock = clock.Add(LBHealthInterval)
	d.CheckLBOnce(ctx)
	if len(dnsCalls) != 2 || !slices.Equal(dnsCalls[1], []string{"192.0.2.10", "192.0.2.20"}) {
		t.Fatalf("após 2 sucessos esperava os dois IPs no DNS: %v", dnsCalls)
	}

	// Verify both down and recovery events carried TopicUnhealthy (so notify dispatches them).
	time.Sleep(20 * time.Millisecond)
	evMu.Lock()
	var sawDown, sawUp bool
	for _, ev := range events {
		if ev.Topic == store.TopicUnhealthy && strings.Contains(ev.Message, "retirado do DNS") {
			sawDown = true
		}
		if ev.Topic == store.TopicUnhealthy && strings.Contains(ev.Message, "devolvido ao DNS") {
			sawUp = true
		}
	}
	evMu.Unlock()
	if !sawDown || !sawUp {
		t.Errorf("esperava eventos TopicUnhealthy de queda e retorno; sawDown=%v sawUp=%v", sawDown, sawUp)
	}
}

func TestLBHealthNeverRemovesLastHealthyMember(t *testing.T) {
	d, st, _ := newLBTestDeployer(t)
	ctx := context.Background()

	dnsCalls := 0
	d.SetDNS = func(_ context.Context, domain string, ips, _ []string) (string, []string, error) {
		if domain == "api.example.com" {
			dnsCalls++
		}
		return "atualizado", nil, nil
	}
	if _, err := d.LBAdd(ctx, "api.example.com", "api-srv2"); err != nil {
		t.Fatal(err)
	}
	dnsCalls = 0

	// Both members fail 4 times in a row.
	d.lb.probe = func(_ context.Context, _, _, _ string, _ bool) error {
		return errors.New("connection refused")
	}
	for i := 0; i < 4; i++ {
		d.CheckLBOnce(ctx)
	}
	if dnsCalls != 0 {
		t.Fatalf("quando todos falham não pode mexer no DNS: dnsCalls=%d", dnsCalls)
	}

	// Alert event emitted once (not repeated on the 4th check).
	alerts := 0
	for _, ev := range st.Events(20) {
		if ev.Topic == store.TopicUnhealthy && ev.Level == "error" && strings.Contains(ev.Message, "todos os") {
			alerts++
		}
	}
	if alerts != 1 {
		t.Errorf("esperava exatamente 1 evento de alerta todos-fora, obteve %d", alerts)
	}
}

func testSelfSignedCert(t *testing.T, dnsName string) (tls.Certificate, *x509.CertPool) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: dnsName},
		DNSNames:     []string{dnsName},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(cert)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, pool
}

func TestProbeLBHTTPSForcesIPChecksSNIHostCertAndDiscardsBody(t *testing.T) {
	d, _, _ := newLBTestDeployer(t)
	cert, pool := testSelfSignedCert(t, "api.example.com")

	var gotHost, gotSNI, gotPath string
	var status int = http.StatusOK
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotHost = r.Host
		if r.TLS != nil {
			gotSNI = r.TLS.ServerName
		}
		gotPath = r.URL.Path
		w.Header().Set("Set-Cookie", "session=segredo-cookie")
		w.WriteHeader(status)
		_, _ = w.Write([]byte("SECRET_TOKEN_12345"))
	}))
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
	srv.StartTLS()
	defer srv.Close()

	host, port, err := net.SplitHostPort(srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	d.lb.probePort = port
	d.lb.rootCAs = pool

	// Valid SNI + Host + trusted cert returns nil.
	if err := d.probeLBHTTPS(context.Background(), "api.example.com", host, "/healthz", false); err != nil {
		t.Fatalf("probeLBHTTPS válido falhou: %v", err)
	}
	if gotHost != "api.example.com" || gotSNI != "api.example.com" || gotPath != "/healthz" {
		t.Errorf("host=%q sni=%q path=%q", gotHost, gotSNI, gotPath)
	}

	// 500 error returns only status, never response body or secret headers.
	status = http.StatusInternalServerError
	err = d.probeLBHTTPS(context.Background(), "api.example.com", host, "/healthz", false)
	if err == nil || strings.Contains(err.Error(), "SECRET_TOKEN") || strings.Contains(err.Error(), "segredo") {
		t.Errorf("erro 500 inesperado ou vazou corpo/segredo: %v", err)
	}

	// Wrong domain fails normal TLS certificate verification (never skips verification).
	status = http.StatusOK
	if err := d.probeLBHTTPS(context.Background(), "other.example.com", host, "/healthz", false); err == nil {
		t.Error("certificado para outro domínio deveria falhar na verificação TLS")
	}
}
