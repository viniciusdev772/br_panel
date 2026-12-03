package agent

import (
	"path/filepath"
	"testing"
)

// The certificate files of an app that terminates TLS itself are the only names besides numeric
// ids the agent accepts under <data>/files/<app>/.
func TestFileMountPolicyTLSFiles(t *testing.T) {
	root := t.TempDir()
	p := Policy{Roots: []string{root}}
	f := func(parts ...string) string { return filepath.Join(append([]string{root}, parts...)...) }
	for _, ok := range []string{f("files", "mail", "tls-fullchain.pem"), f("files", "mail", "tls-privkey.pem"), f("files", "mail", "12")} {
		if err := p.fileMountOK(ok); err != nil {
			t.Errorf("recusou %s: %v", ok, err)
		}
		if err := p.bindMountOK(map[string]any{"Source": ok, "Target": "/etc/stalwart/tls/fullchain.pem"}); err != nil {
			t.Errorf("bind recusado %s: %v", ok, err)
		}
	}
	for _, bad := range []string{
		f("files", "mail", "tls-other.pem"), f("files", "mail", "tls-fullchain.pem.bak"), f("files", "mail", "tls-privkey.pem", "x"),
		f("files", "mail", "..", "tls-privkey.pem"), f("files", "..", "tls-privkey.pem"), f("files", "Mail;x", "tls-privkey.pem"),
		f("env", "tls-privkey.pem"), f("apps", "mail", "tls-privkey.pem"), "tls-privkey.pem",
	} {
		if p.fileMountOK(bad) == nil {
			t.Errorf("aceitou %s", bad)
		}
	}
}
