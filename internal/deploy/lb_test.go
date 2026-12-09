package deploy

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/viniciusdev772/br_panel/internal/githubapp"
	"github.com/viniciusdev772/br_panel/internal/node"
	"github.com/viniciusdev772/br_panel/internal/settings"
	"github.com/viniciusdev772/br_panel/internal/store"
)

func newLBTestDeployer(t *testing.T) (*Deployer, *store.Store, map[string]*fakeEdgeNode) {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "lb.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })

	nodes := map[string]*fakeEdgeNode{}
	for _, spec := range []struct {
		name, ip string
	}{
		{"srv1", "192.0.2.10"},
		{"srv2", "192.0.2.20"},
		{"srv3", "192.0.2.30"},
	} {
		if err := st.AddNode(store.Node{Name: spec.name, CertFP: "fp-" + spec.name, PublicIP: spec.ip}); err != nil {
			t.Fatal(err)
		}
		nodes[spec.name] = &fakeEdgeNode{
			name:   spec.name,
			status: node.NginxStatus{Nginx: true, Certbot: true},
		}
	}

	set := settings.Default()
	set.NginxDir = filepath.Join(dir, "nginx")
	set.AcmeRoot = filepath.Join(dir, "acme")
	set.CertDir = filepath.Join(dir, "certs")
	set.AcmeEmail = "ops@example.com"
	set.PublicIP = "192.0.2.1"

	d := New(st, dir, func() settings.Settings { return set }, func() *githubapp.Client { return nil })
	d.Servers = func(name string) node.Node {
		if fn, ok := nodes[name]; ok {
			return fn
		}
		return nil
	}

	for _, a := range []store.App{
		{
			Name: "api", Domain: "api.example.com", Node: "srv1", Edge: store.EdgeNode,
			Runtime: store.RuntimeDocker, Repo: "https://github.com/o/r.git", Branch: "main",
			Port: 3100, Replicas: 1,
			Web: store.Web{Domains: []store.WebDomain{{Name: "www.example.com"}}},
		},
		{
			Name: "api-srv2", Node: "srv2", Edge: store.EdgeNode, ClonedFrom: "api",
			Runtime: store.RuntimeDocker, Repo: "https://github.com/o/r.git", Branch: "main",
			Port: 3200, Replicas: 1,
		},
		{
			Name: "api-srv3", Node: "srv3", Edge: store.EdgeNode, ClonedFrom: "api",
			Runtime: store.RuntimeDocker, Repo: "https://github.com/o/r.git", Branch: "main",
			Port: 3300, Replicas: 1,
		},
		{
			Name: "api-dup", Node: "srv2", Edge: store.EdgeNode, ClonedFrom: "api",
			Runtime: store.RuntimeDocker, Repo: "https://github.com/o/r.git", Branch: "main",
			Port: 3400, Replicas: 1,
		},
		{
			Name: "other", Domain: "other.example.com", Node: "srv3", Edge: store.EdgeNode,
			Runtime: store.RuntimeDocker, Repo: "https://github.com/o/r.git", Branch: "main",
			Port: 3500, Replicas: 1,
		},
	} {
		if err := st.Create(a); err != nil {
			t.Fatalf("Create(%s): %v", a.Name, err)
		}
	}
	return d, st, nodes
}

func TestLBAddRemoveAndStatus(t *testing.T) {
	d, st, nodes := newLBTestDeployer(t)
	ctx := context.Background()

	dnsState := map[string][]string{}
	d.SetDNS = func(_ context.Context, domain string, ips, _ []string) (string, []string, error) {
		dnsState[domain] = slices.Clone(ips)
		return "atualizado", nil, nil
	}
	d.ListDNS = func(_ context.Context, domain string) ([]string, error) {
		return slices.Clone(dnsState[domain]), nil
	}

	// Adding clone configures vhost on srv2 with leader's domain + extra domain and sets both IPs in DNS.
	status, err := d.LBAdd(ctx, "api.example.com", "api-srv2")
	if err != nil {
		t.Fatalf("LBAdd: %v", err)
	}
	if status.Domain != "api.example.com" || status.Leader != "api" || len(status.Members) != 2 {
		t.Fatalf("status inesperado: %+v", status)
	}
	if !status.DNSConfigured || !slices.Equal(status.DNSRecords, []string{"192.0.2.10", "192.0.2.20"}) {
		t.Errorf("DNSRecords = %v (configured=%v)", status.DNSRecords, status.DNSConfigured)
	}
	if !slices.Equal(dnsState["www.example.com"], []string{"192.0.2.10", "192.0.2.20"}) {
		t.Errorf("domínio extra não atualizado no DNS: %v", dnsState["www.example.com"])
	}
	if len(nodes["srv2"].applied) != 1 || nodes["srv2"].applied[0].Domain != "api.example.com" || len(nodes["srv2"].applied[0].Extras) != 1 {
		t.Errorf("vhost em srv2 inesperado: %+v", nodes["srv2"].applied)
	}
	if len(nodes["srv2"].certs) != 2 {
		t.Errorf("esperava pedido de cert para principal e extra em srv2: %+v", nodes["srv2"].certs)
	}
	// Leader still owns api.example.com in SQLite and its vhost was never removed.
	if leader, _ := st.Get("api"); leader.Domain != "api.example.com" {
		t.Errorf("líder perdeu o domínio: %+v", leader)
	}
	if clone, _ := st.Get("api-srv2"); clone.Domain != "" {
		t.Errorf("clone não deve gravar domain em apps: %+v", clone)
	}

	// Rejections: unrelated app and same server.
	if _, err := d.LBAdd(ctx, "api.example.com", "other"); err == nil || !strings.Contains(err.Error(), "clone") {
		t.Errorf("app alheia deveria falhar: %v", err)
	}
	if _, err := d.LBAdd(ctx, "api.example.com", "api-dup"); err == nil || !strings.Contains(err.Error(), "srv2") {
		t.Errorf("mesmo servidor deveria falhar: %v", err)
	}

	// Leader cannot be removed while clone remains.
	if err := d.LBRemove(ctx, "api.example.com", "api"); err == nil || !strings.Contains(err.Error(), "líder") {
		t.Errorf("remover líder deveria falhar: %v", err)
	}

	// Removing clone deletes its remote vhost and takes its IP out of DNS.
	if err := d.LBRemove(ctx, "api.example.com", "api-srv2"); err != nil {
		t.Fatalf("LBRemove clone: %v", err)
	}
	if !slices.Equal(nodes["srv2"].removed, []string{"api-srv2"}) {
		t.Errorf("vhost em srv2 não removido: %v", nodes["srv2"].removed)
	}
	if !slices.Equal(dnsState["api.example.com"], []string{"192.0.2.10"}) {
		t.Errorf("DNS após remover clone = %v", dnsState["api.example.com"])
	}

	// Now leader is alone and can be removed cleanly.
	if err := d.LBRemove(ctx, "api.example.com", "api"); err != nil {
		t.Fatalf("LBRemove líder sozinho: %v", err)
	}
	if list := d.LBList(ctx); len(list) != 0 {
		t.Errorf("LBList após remover tudo = %+v", list)
	}
}

func TestLBAddWithoutDNSIntegrationLogsManualRecords(t *testing.T) {
	d, st, _ := newLBTestDeployer(t)
	d.SetDNS = func(context.Context, string, []string, []string) (string, []string, error) { return "", nil, nil }
	d.ListDNS = func(context.Context, string) ([]string, error) { return nil, nil }

	status, err := d.LBAdd(context.Background(), "api.example.com", "api-srv2")
	if err != nil {
		t.Fatalf("sem DNS configurado não deve falhar: %v", err)
	}
	if status.DNSConfigured {
		t.Error("DNSConfigured deveria ser false")
	}
	foundManual := false
	for _, ev := range st.Events(20) {
		if strings.Contains(ev.Message, "192.0.2.10") && strings.Contains(ev.Message, "192.0.2.20") {
			foundManual = true
			break
		}
	}
	if !foundManual {
		t.Errorf("esperava evento com a lista manual de registros A; eventos = %+v", st.Events(20))
	}
}

func TestLBSetDNSPassesAdoptAndWarnsForeignIPs(t *testing.T) {
	d, st, _ := newLBTestDeployer(t)
	var gotAdopt []string
	d.SetDNS = func(_ context.Context, domain string, ips, adopt []string) (string, []string, error) {
		if domain == "api.example.com" {
			gotAdopt = slices.Clone(adopt)
			return "atualizado", []string{"192.0.2.99", "192.0.2.100"}, nil
		}
		return "atualizado", nil, nil
	}
	d.ListDNS = func(context.Context, string) ([]string, error) { return nil, nil }

	if _, err := d.LBAdd(context.Background(), "api.example.com", "api-srv2"); err != nil {
		t.Fatalf("LBAdd: %v", err)
	}
	slices.Sort(gotAdopt)
	wantAdopt := []string{"192.0.2.1", "192.0.2.10", "192.0.2.20", "192.0.2.30"}
	if !slices.Equal(gotAdopt, wantAdopt) {
		t.Errorf("adopt = %v, want %v", gotAdopt, wantAdopt)
	}

	wantMsg := "Registros A que o painel não conhece continuam no DNS de api.example.com: 192.0.2.99, 192.0.2.100. Eles recebem tráfego fora da verificação de saúde; remova-os se não forem seus."
	found := false
	for _, ev := range st.Events(20) {
		if ev.Topic == "lb" && ev.Level == "warn" && ev.Resource == "api.example.com" && ev.Message == wantMsg {
			found = true
			break
		}
	}
	if !found {
		t.Errorf("esperava evento de aviso de IPs estranhos %q; eventos = %+v", wantMsg, st.Events(20))
	}
}
