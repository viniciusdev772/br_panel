package server

import (
	"context"
	"errors"
	"io"
	"slices"
	"testing"

	"github.com/viniciusdev772/br_panel/internal/node"
)

// noNginxServer is this machine without nginx nor certbot; installing stops the test there.
type noNginxServer struct {
	node.Local
	installed []string
}

func (*noNginxServer) NginxStatus(context.Context, string) (node.NginxStatus, error) {
	return node.NginxStatus{}, nil
}

func (f *noNginxServer) InstallPackages(_ context.Context, _ io.Writer, names []string) error {
	f.installed = names
	return errors.New("parou na instalação")
}

// A panel server without nginx used to fail with `exec: "nginx": executable file not found`, and
// the panel domain never got its A record: publishing the panel now points the DNS at this server
// through the saved integration and installs nginx and certbot before using them.
func TestPublishPanelPointsDNSAndInstallsNginx(t *testing.T) {
	s, _ := newTestServer(t)
	set := s.settings()
	set.PanelDomain, set.CertDir, set.NginxDir = "p.example.com", t.TempDir(), t.TempDir()
	set.PublicIP = "192.0.2.10"
	if err := s.applySettings(set); err != nil {
		t.Fatal(err)
	}
	fake := &noNginxServer{}
	s.dep.Server = fake
	var dns string
	s.dep.EnsureDNS = func(_ context.Context, domain, ip string) (string, error) {
		dns = domain + " -> " + ip
		return "criado", nil
	}
	err := s.publishPanelNow()
	if dns != "p.example.com -> 192.0.2.10" {
		t.Errorf("DNS do painel = %q, quero p.example.com -> 192.0.2.10", dns)
	}
	if err == nil || !slices.Equal(fake.installed, []string{"nginx", "certbot"}) {
		t.Fatalf("deveria instalar nginx e certbot antes de publicar: err=%v instalados=%v", err, fake.installed)
	}
}
