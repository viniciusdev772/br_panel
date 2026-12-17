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

// A panel server without nginx used to fail with `exec: "nginx": executable file not found`:
// publishing the panel now installs nginx and certbot first.
func TestPublishPanelInstallsNginxWhenMissing(t *testing.T) {
	s, _ := newTestServer(t)
	set := s.settings()
	set.PanelDomain, set.CertDir, set.NginxDir = "p.example.com", t.TempDir(), t.TempDir()
	if err := s.applySettings(set); err != nil {
		t.Fatal(err)
	}
	fake := &noNginxServer{}
	s.dep.Server = fake
	err := s.publishPanelNow()
	if err == nil || !slices.Equal(fake.installed, []string{"nginx", "certbot"}) {
		t.Fatalf("deveria instalar nginx e certbot antes de publicar: err=%v instalados=%v", err, fake.installed)
	}
}
