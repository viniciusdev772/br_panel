package deploy

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/viniciusdev772/br_panel/internal/githubapp"
	"github.com/viniciusdev772/br_panel/internal/nginx"
	"github.com/viniciusdev772/br_panel/internal/node"
	"github.com/viniciusdev772/br_panel/internal/settings"
	"github.com/viniciusdev772/br_panel/internal/store"
)

// fakeEdgeNode implements node.Node, node.Edge and node.Packager for remote edge deploy tests.
type fakeEdgeNode struct {
	node.Local
	name     string
	status   node.NginxStatus
	certErr  error
	certMade bool
	// installErr and applyErr make InstallPackages and NginxApply fail.
	installErr, applyErr error

	events    []string
	installed [][]string
	applied   []nginx.Site
	removed   []string
	certs     [][2]string
}

func (f *fakeEdgeNode) Name() string { return f.name }

func (f *fakeEdgeNode) InstallPackages(_ context.Context, _ io.Writer, names []string) error {
	f.events = append(f.events, "install:"+strings.Join(names, ","))
	f.installed = append(f.installed, slices.Clone(names))
	if f.installErr != nil {
		return f.installErr
	}
	f.status.Nginx = true
	f.status.Certbot = true
	return nil
}

func (f *fakeEdgeNode) NginxApply(_ context.Context, _ io.Writer, site nginx.Site) error {
	f.events = append(f.events, "apply:"+site.Domain)
	f.applied = append(f.applied, site)
	return f.applyErr
}

func (f *fakeEdgeNode) NginxRemove(_ context.Context, _ io.Writer, key string) error {
	f.events = append(f.events, "remove:"+key)
	f.removed = append(f.removed, key)
	return nil
}

func (f *fakeEdgeNode) NginxCert(_ context.Context, _ io.Writer, domain, email string) (bool, error) {
	f.events = append(f.events, "cert:"+domain)
	f.certs = append(f.certs, [2]string{domain, email})
	if f.certErr != nil {
		return false, f.certErr
	}
	return f.certMade, nil
}

func (f *fakeEdgeNode) NginxStatus(_ context.Context, _ string) (node.NginxStatus, error) {
	return f.status, nil
}

func fakeNginxTools(t *testing.T) {
	t.Helper()
	bin := t.TempDir()
	for _, tool := range []string{"nginx", "systemctl"} {
		if err := os.WriteFile(filepath.Join(bin, tool), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func newEdgeTestDeployer(t *testing.T, pubIP string) (*Deployer, *store.Store, *fakeEdgeNode, *settings.Settings, string) {
	t.Helper()
	fakeNginxTools(t)
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if err := st.AddNode(store.Node{Name: "srv3", CertFP: "fp3", PublicIP: pubIP}); err != nil {
		t.Fatal(err)
	}
	wgIP, err := st.AssignWGIP("srv3")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetNodeWGKey("srv3", "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="); err != nil {
		t.Fatal(err)
	}

	set := settings.Default()
	set.NginxDir = filepath.Join(dir, "nginx")
	set.AcmeRoot = filepath.Join(dir, "acme")
	set.CertDir = filepath.Join(dir, "certs")
	set.AcmeEmail = "ops@example.com"
	set.PublicIP = "192.0.2.1"

	fn := &fakeEdgeNode{name: "srv3", certMade: true}
	d := New(st, dir, func() settings.Settings { return set }, func() *githubapp.Client { return nil })
	d.Servers = func(name string) node.Node {
		if name == "srv3" {
			return fn
		}
		return nil
	}
	return d, st, fn, &set, wgIP
}

func TestPublishSiteRemoteEdgeNode(t *testing.T) {
	d, _, fn, set, wgIP := newEdgeTestDeployer(t, "192.0.2.30")
	a := store.App{
		Name: "loja", Domain: "loja.example.com", Port: 3001, Replicas: 2,
		Node: "srv3", Edge: store.EdgeNode, Runtime: store.RuntimeDocker,
	}

	// With Edge == "node" and no vhost left on the panel, the app binds to 127.0.0.1 on its own server.
	if got := d.listenHost(a); got != "127.0.0.1" {
		t.Fatalf("listenHost = %q, quero 127.0.0.1", got)
	}
	if got := d.publishIP(a); got != "127.0.0.1" {
		t.Fatalf("publishIP = %q, quero 127.0.0.1", got)
	}
	if got := d.site(a).Upstream; got != "127.0.0.1:3001" {
		t.Fatalf("site.Upstream = %q, quero 127.0.0.1:3001", got)
	}

	// Simulate an old panel vhost that must be removed when moving edge to node.
	if err := os.MkdirAll(set.NginxDir, 0o755); err != nil {
		t.Fatal(err)
	}
	panelVhost := filepath.Join(set.NginxDir, "brpanel-loja.conf")
	if err := os.WriteFile(panelVhost, []byte("server {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// While the panel's vhost exists, the containers answer on the private network too.
	if got := d.publishIPs(a); !slices.Equal(got, []string{wgIP, "127.0.0.1"}) {
		t.Fatalf("publishIPs durante a troca = %v", got)
	}

	var dnsCalls [][2]string
	d.EnsureDNS = func(_ context.Context, domain, ip string) (string, error) {
		fn.events = append(fn.events, "dns:"+domain+"->"+ip)
		dnsCalls = append(dnsCalls, [2]string{domain, ip})
		return "atualizado", nil
	}

	var log bytes.Buffer
	if err := d.publishSite(context.Background(), &log, a); err != nil {
		t.Fatalf("publishSite: %v\n%s", err, log.String())
	}

	if len(fn.installed) != 1 || !slices.Equal(fn.installed[0], []string{"nginx", "certbot"}) {
		t.Fatalf("InstallPackages = %v, quero [[nginx certbot]]", fn.installed)
	}
	if _, err := os.Stat(panelVhost); !os.IsNotExist(err) {
		t.Fatalf("vhost antigo do painel deveria ter sido removido: %v", err)
	}
	if len(dnsCalls) != 1 || dnsCalls[0] != [2]string{"loja.example.com", "192.0.2.30"} {
		t.Fatalf("DNS = %v, quero [[loja.example.com 192.0.2.30]]", dnsCalls)
	}
	if len(fn.certs) != 1 || fn.certs[0] != [2]string{"loja.example.com", "ops@example.com"} {
		t.Fatalf("NginxCert = %v", fn.certs)
	}
	// Order must be: install -> apply (HTTP) -> dns -> cert -> apply (HTTPS).
	wantOrder := []string{"install:nginx,certbot", "apply:loja.example.com", "dns:loja.example.com->192.0.2.30", "cert:loja.example.com", "apply:loja.example.com"}
	if !slices.Equal(fn.events, wantOrder) {
		t.Fatalf("ordem das etapas = %v, quero %v", fn.events, wantOrder)
	}
	if got := d.publishIPs(a); !slices.Equal(got, []string{"127.0.0.1"}) {
		t.Fatalf("publishIPs depois da troca = %v, quero só 127.0.0.1", got)
	}
}

// writePanelVhost simulates the vhost the panel kept while the app's edge was on the panel.
func writePanelVhost(t *testing.T, set *settings.Settings, name string) string {
	t.Helper()
	if err := os.MkdirAll(set.NginxDir, 0o755); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(set.NginxDir, "brpanel-"+name+".conf")
	if err := os.WriteFile(p, []byte("server {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// The incident: switching to Edge == "node" on a server where installing nginx (or applying its
// vhost) fails must leave the domain where it was: the panel's vhost stays, the containers (also
// the previous version a failed deploy restores) keep answering on the private network, and DNS
// is not touched.
func TestSwitchToNodeEdgeFailureKeepsThePanelRoute(t *testing.T) {
	for name, fail := range map[string]func(*fakeEdgeNode){
		"instalação": func(f *fakeEdgeNode) { f.installErr = errors.New("exit status 100") },
		"apply":      func(f *fakeEdgeNode) { f.applyErr = errors.New("configuração nginx inválida (revertida)") },
	} {
		t.Run(name, func(t *testing.T) {
			d, _, fn, set, wgIP := newEdgeTestDeployer(t, "192.0.2.30")
			fail(fn)
			panelVhost := writePanelVhost(t, set, "loja")
			d.EnsureDNS = func(_ context.Context, domain, ip string) (string, error) {
				t.Errorf("o DNS não pode mudar antes da borda do servidor funcionar: %s -> %s", domain, ip)
				return "", nil
			}
			a := store.App{Name: "loja", Domain: "loja.example.com", Port: 3001, Node: "srv3", Edge: store.EdgeNode, Runtime: store.RuntimeDocker}
			var log bytes.Buffer
			if err := d.publishSite(context.Background(), &log, a); err == nil {
				t.Fatal("publishSite deveria falhar")
			}
			if _, err := os.Stat(panelVhost); err != nil {
				t.Fatalf("o vhost do painel deveria continuar: %v", err)
			}
			if got := d.publishIPs(a); !slices.Equal(got, []string{wgIP, "127.0.0.1"}) {
				t.Fatalf("publishIPs = %v: a app precisa seguir alcançável pelo vhost do painel (%s)", got, wgIP)
			}
			if got := d.InternalURL(a); got != "http://"+wgIP+":3001" {
				t.Fatalf("InternalURL = %q", got)
			}
		})
	}
}

// A systemd instance listens on one address: during the switch it stays on the private network,
// the vhost on the server proxies there and the panel's vhost is kept until the deploy moves the
// instances to loopback (moveToNodeEdge).
func TestSwitchToNodeEdgeSystemdStaysOnThePrivateNetwork(t *testing.T) {
	d, _, fn, set, wgIP := newEdgeTestDeployer(t, "192.0.2.30")
	panelVhost := writePanelVhost(t, set, "loja")
	d.EnsureDNS = func(context.Context, string, string) (string, error) { return "atualizado", nil }
	a := store.App{Name: "loja", Domain: "loja.example.com", Port: 3001, Node: "srv3", Edge: store.EdgeNode}
	if got := d.listenHost(a); got != wgIP {
		t.Fatalf("listenHost = %q, quero %s", got, wgIP)
	}
	if err := d.publishSite(context.Background(), io.Discard, a); err != nil {
		t.Fatal(err)
	}
	if len(fn.applied) == 0 || fn.applied[0].Upstream != wgIP+":3001" {
		t.Fatalf("o vhost do servidor deveria apontar para %s:3001: %+v", wgIP, fn.applied)
	}
	if _, err := os.Stat(panelVhost); err != nil {
		t.Fatalf("o vhost do painel deveria continuar até as instâncias saírem da rede privada: %v", err)
	}
}

// Back to the panel: the containers answer on loopback too, so the vhost still on the server keeps
// working until DNS moves.
func TestSwitchBackToPanelKeepsLoopback(t *testing.T) {
	d, _, _, _, wgIP := newEdgeTestDeployer(t, "192.0.2.30")
	a := store.App{Name: "loja", Domain: "loja.example.com", Port: 3001, Node: "srv3", Edge: store.EdgePanel, Runtime: store.RuntimeDocker}
	if got := d.publishIPs(a); !slices.Equal(got, []string{wgIP, "127.0.0.1"}) {
		t.Fatalf("publishIPs = %v", got)
	}
}

func TestPublishSiteRemoteEdgeNodeRequiresPublicIP(t *testing.T) {
	for _, badIP := range []string{"", "10.0.0.5", "127.0.0.1"} {
		d, _, _, _, _ := newEdgeTestDeployer(t, badIP)
		a := store.App{Name: "loja", Domain: "loja.example.com", Port: 3001, Node: "srv3", Edge: store.EdgeNode}
		var log bytes.Buffer
		if err := d.publishSite(context.Background(), &log, a); err == nil {
			t.Errorf("PublicIP=%q deveria retornar erro claro", badIP)
		}
	}
}

func TestPublishSiteRemoteEdgeNodeWithoutDNSIntegrationLogsRecord(t *testing.T) {
	d, _, fn, _, _ := newEdgeTestDeployer(t, "192.0.2.30")
	fn.status = node.NginxStatus{Nginx: true, Certbot: true}
	fn.certMade = false
	d.EnsureDNS = func(context.Context, string, string) (string, error) { return "", nil }

	a := store.App{Name: "loja", Domain: "loja.example.com", Port: 3001, Node: "srv3", Edge: store.EdgeNode}
	var log bytes.Buffer
	if err := d.publishSite(context.Background(), &log, a); err != nil {
		t.Fatalf("sem DNS não deve falhar: %v", err)
	}
	if !strings.Contains(log.String(), "loja.example.com -> 192.0.2.30") {
		t.Fatalf("log deveria orientar o registro A manual:\n%s", log.String())
	}
}

func TestPublishSiteRemoteEdgeNodeCertFailureDoesNotFailDeploy(t *testing.T) {
	d, _, fn, _, _ := newEdgeTestDeployer(t, "192.0.2.30")
	fn.status = node.NginxStatus{Nginx: true, Certbot: true}
	fn.certErr = errors.New("NXDOMAIN")
	d.EnsureDNS = func(context.Context, string, string) (string, error) { return "criado", nil }

	a := store.App{Name: "loja", Domain: "loja.example.com", Port: 3001, Node: "srv3", Edge: store.EdgeNode}
	var log bytes.Buffer
	if err := d.publishSite(context.Background(), &log, a); err != nil {
		t.Fatalf("falha no certificado não deve derrubar o deploy: %v", err)
	}
	if !strings.Contains(log.String(), "segue em HTTP") {
		t.Fatalf("log deveria avisar que o site segue em HTTP:\n%s", log.String())
	}
}

func TestPublishSiteSwitchFromNodeToPanel(t *testing.T) {
	d, _, fn, set, wgIP := newEdgeTestDeployer(t, "192.0.2.30")
	set.AcmeEmail = "" // skip certbot on panel so only vhost + DNS + remote cleanup run
	var dnsCalls [][2]string
	d.EnsureDNS = func(_ context.Context, domain, ip string) (string, error) {
		dnsCalls = append(dnsCalls, [2]string{domain, ip})
		return "atualizado", nil
	}

	a := store.App{Name: "loja", Domain: "loja.example.com", Port: 3001, Node: "srv3", Edge: store.EdgePanel}
	if got := d.listenHost(a); got != wgIP {
		t.Fatalf("listenHost com edge=panel = %q, quero %s", got, wgIP)
	}
	var log bytes.Buffer
	if err := d.publishSite(context.Background(), &log, a); err != nil {
		t.Fatalf("publishSite(panel): %v", err)
	}
	if len(dnsCalls) != 1 || dnsCalls[0] != [2]string{"loja.example.com", "192.0.2.1"} {
		t.Fatalf("DNS ao voltar para panel = %v, quero [[loja.example.com 192.0.2.1]]", dnsCalls)
	}
	if len(fn.removed) != 1 || fn.removed[0] != "loja" {
		t.Fatalf("vhost no servidor remoto deveria ser removido: %v", fn.removed)
	}
	if !d.nginx().Published("loja") {
		t.Fatal("vhost deveria existir no painel")
	}
}
