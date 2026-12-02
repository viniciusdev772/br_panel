package nginx

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// An automatic sslip.io address is published over HTTP and never reaches certbot: the shared
// Let's Encrypt limit of sslip.io would make it fail, and every failure costs a slow retry.
func TestEnsureSkipsCertificateForAutoDomain(t *testing.T) {
	bin := t.TempDir()
	calls := filepath.Join(bin, "certbot-calls")
	for name, body := range map[string]string{"nginx": "exit 0", "systemctl": "exit 0", "certbot": "echo \"$@\" >> " + calls} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	dir := t.TempDir()
	m := &Manager{Dir: filepath.Join(dir, "conf.d"), AcmeRoot: filepath.Join(dir, "acme"), CertDir: filepath.Join(dir, "live"), Email: "admin@example.com"}

	var log bytes.Buffer
	if err := m.Ensure(context.Background(), &log, Site{Key: "loja", Domain: "loja.192-0-2-10.sslip.io", Upstream: "127.0.0.1:3000"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(calls); err == nil {
		t.Error("o certbot foi chamado para um endereço sslip.io")
	}
	if !strings.Contains(log.String(), "fica em HTTP") {
		t.Errorf("log sem explicação:\n%s", log.String())
	}
	vhost, err := os.ReadFile(m.vhostPath("loja"))
	if err != nil || !strings.Contains(string(vhost), "server_name loja.192-0-2-10.sslip.io") || strings.Contains(string(vhost), "listen 443") {
		t.Fatalf("vhost: %v\n%s", err, vhost)
	}
}
