package dbengine

import (
	"context"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/viniciusdev772/br_panel/internal/docker"
	"github.com/viniciusdev772/br_panel/internal/docker/dockertest"
	"github.com/viniciusdev772/br_panel/internal/settings"
	"github.com/viniciusdev772/br_panel/internal/store"
)

func pfx(s string) netip.Prefix { return netip.MustParsePrefix(s) }

func TestPickHostSupernet(t *testing.T) {
	if p, ok := PickHostSupernet(nil); !ok || p != pfx("10.250.0.0/20") {
		t.Errorf("sem rotas: %v %v", p, ok)
	}
	// a host route inside the first candidate and an interface on the second push the pick forward
	used := []netip.Prefix{pfx("10.250.4.0/24"), pfx("10.251.0.0/16"), pfx("192.168.0.0/24")}
	if p, ok := PickHostSupernet(used); !ok || p != pfx("10.252.0.0/20") {
		t.Errorf("com rotas: %v %v", p, ok)
	}
	// a supernet route (10.0.0.0/8 is what a VPN pushes) covers every candidate
	if _, ok := PickHostSupernet([]netip.Prefix{pfx("10.0.0.0/8")}); ok {
		t.Error("10/8 ocupa todos os candidatos")
	}
	for _, c := range supernetCandidates() { // never public, never the daemon.json pools
		if !c.Addr().IsPrivate() || c.Overlaps(pfx("10.200.0.0/12")) && c.Addr().As4()[1] < 240 {
			t.Errorf("candidato inválido %v", c)
		}
	}
}

func TestCarveHostNet(t *testing.T) {
	super := pfx("10.250.0.0/20")
	p, ok := carveHostNet(super, nil)
	if !ok || p != pfx("10.250.0.0/29") || gatewayOf(p).String() != "10.250.0.1" {
		t.Fatalf("%v %v", p, ok)
	}
	p2, _ := carveHostNet(super, []netip.Prefix{p, pfx("10.250.0.8/29"), pfx("10.250.0.16/28")})
	if p2 != pfx("10.250.0.32/29") {
		t.Errorf("pulou os ocupados: %v", p2)
	}
	if _, ok := carveHostNet(pfx("10.250.0.0/29"), []netip.Prefix{pfx("10.250.0.0/29")}); ok {
		t.Error("faixa cheia")
	}
}

type hostFixture struct {
	m     *Manager
	dk    *dockertest.Server
	log   string
	saved *string
}

func newHostFixture(t *testing.T) hostFixture {
	t.Helper()
	log := fakeSystemctl(t, "")
	m := newTestManager(t)
	set := settings.Default()
	set.UnitDir = t.TempDir()
	saved := ""
	m.Settings = func() settings.Settings { s := set; s.DockerHostSubnet = saved; return s }
	m.SaveHostSubnet = func(c string) error { saved = c; return nil }
	m.HostPrefixes = func() []netip.Prefix { return []netip.Prefix{pfx("10.250.1.0/24")} } // taken: forces 10.251
	m.Proxyd = "/usr/lib/systemd/systemd-socket-proxyd"
	dk := dockertest.New(t)
	m.Docker = func() *docker.Client { return dk.Client() }
	return hostFixture{m: m, dk: dk, log: log, saved: &saved}
}

func (f hostFixture) db(t *testing.T, name string, port int) store.Database {
	t.Helper()
	d := store.Database{Name: name, Kind: string(Postgres), Port: port, Username: "u", Password: "p", DBName: "d"}
	if err := f.m.Store.CreateDatabase(d); err != nil {
		t.Fatal(err)
	}
	return d
}

func TestEnsureHostNetPersistsAndIsStable(t *testing.T) {
	f := newHostFixture(t)
	ctx := context.Background()
	a, err := f.m.EnsureHostNet(ctx, "pg")
	if err != nil {
		t.Fatal(err)
	}
	if *f.saved != "10.251.0.0/20" {
		t.Errorf("faixa persistida = %q", *f.saved)
	}
	if a.Name != "brpanel-hostdb-pg" || a.Subnet != "10.251.0.0/29" || a.Gateway != "10.251.0.1" {
		t.Errorf("%+v", a)
	}
	b, err := f.m.EnsureHostNet(ctx, "other")
	if err != nil {
		t.Fatal(err)
	}
	if b.Subnet != "10.251.0.8/29" {
		t.Errorf("segunda rede reutilizou faixa: %+v", b)
	}
	again, _ := f.m.EnsureHostNet(ctx, "pg") // existing network keeps its address
	if again != a {
		t.Errorf("mudou: %+v -> %+v", a, again)
	}
	// the persisted supernet is used from now on (the first pick is not repeated)
	if n := len(f.dk.CallsTo("POST /networks/create")); n != 2 {
		t.Errorf("redes criadas = %d", n)
	}
}

func TestEnsureHostNetNeverReusesInUseRange(t *testing.T) {
	f := newHostFixture(t)
	ctx := context.Background()
	// Docker already has a network inside the candidate supernet: the picker must move on
	dk := f.dk.Client()
	if _, err := dk.EnsureNetwork(ctx, docker.NetworkSpec{Name: "outra", Subnet: "10.251.8.0/24"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.m.EnsureHostNet(ctx, "pg"); err != nil {
		t.Fatal(err)
	}
	if *f.saved != "10.252.0.0/20" {
		t.Errorf("supernet = %q", *f.saved)
	}
}

func TestEnsureHostNetRecreatedKeepsGateway(t *testing.T) {
	f := newHostFixture(t)
	ctx := context.Background()
	d := f.db(t, "pg", 5433)
	f.db(t, "other", 5434)
	first, err := f.m.EnsureHostForward(ctx, d)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.m.EnsureHostNet(ctx, "other"); err != nil { // takes the next /29
		t.Fatal(err)
	}
	// a prune removes pg's network; another network is created meanwhile and would get the hole
	if err := f.dk.Client().RemoveNetwork(ctx, "brpanel-hostdb-pg"); err != nil {
		t.Fatal(err)
	}
	again, err := f.m.EnsureHostNet(ctx, "pg")
	if err != nil {
		t.Fatal(err)
	}
	if again.Gateway != first.Gateway || again.Subnet != first.Subnet {
		t.Errorf("gateway mudou depois de recriar: %+v -> %+v", first, again)
	}
}

func TestEnsureHostForwardWritesUnits(t *testing.T) {
	f := newHostFixture(t)
	ctx := context.Background()
	d := f.db(t, "pg", 5433)
	hn, err := f.m.EnsureHostForward(ctx, d)
	if err != nil {
		t.Fatal(err)
	}
	sock, _ := os.ReadFile(f.m.hostFwdFile("pg", ".socket"))
	svc, _ := os.ReadFile(f.m.hostFwdFile("pg", ".service"))
	for _, want := range []string{"ListenStream=" + hn.Gateway + ":5433", "FreeBind=true", "After=docker.service"} {
		if !strings.Contains(string(sock), want) {
			t.Errorf("socket sem %q:\n%s", want, sock)
		}
	}
	for _, want := range []string{"IPAddressDeny=any", "IPAddressAllow=" + hn.Subnet + " 127.0.0.0/8", "Requires=brpaneldb-pg.service", "After=docker.service", "ExecStart=/usr/lib/systemd/systemd-socket-proxyd 127.0.0.1:5433"} {
		if !strings.Contains(string(svc), want) {
			t.Errorf("service sem %q:\n%s", want, svc)
		}
	}
	got, _ := os.ReadFile(f.log)
	if !strings.Contains(string(got), "enable --now brpanelfwdh-pg.socket") {
		t.Errorf("systemctl:\n%s", got)
	}
	// unchanged units: a second call does not touch systemd again for the write
	before := strings.Count(string(got), "daemon-reload")
	if _, err := f.m.EnsureHostForward(ctx, d); err != nil {
		t.Fatal(err)
	}
	after, _ := os.ReadFile(f.log)
	if strings.Count(string(after), "daemon-reload") != before {
		t.Error("units iguais não devem recarregar o systemd")
	}

	// a container joins the host network (the app side of the feature)
	dk := f.dk.Client()
	if err := dk.ConnectNetwork(ctx, hn.Name, "nope", nil); err == nil {
		t.Log("o fake aceitou contêiner inexistente") // behaviour of the fake, not asserted
	}

	f.m.RemoveHostForward(ctx, "pg")
	if f.m.HostForwardActive("pg") {
		t.Error("units deveriam ter sido removidas")
	}
	if _, err := dk.InspectNetwork(ctx, hn.Name); !docker.IsNotFound(err) {
		t.Errorf("rede deveria ter sido removida: %v", err)
	}
	f.m.RemoveHostForward(ctx, "pg") // idempotent
}

func TestEnsureHostForwardRefusesDockerDB(t *testing.T) {
	f := newHostFixture(t)
	d := store.Database{Name: "pgc", Kind: string(Postgres), Port: 5435, Runtime: store.RuntimeDocker}
	if _, err := f.m.EnsureHostForward(context.Background(), d); err == nil {
		t.Error("banco em contêiner não usa repasse do host")
	}
}

func TestEnsureHostForwardNeedsDocker(t *testing.T) {
	m := newTestManager(t)
	if _, err := m.EnsureHostNet(context.Background(), "pg"); err == nil {
		t.Error("sem Docker deveria falhar")
	}
}

func TestEnsureHostForwardRollsBackWhenSystemdFails(t *testing.T) {
	f := newHostFixture(t)
	fakeSystemctl(t, "enable")
	d := f.db(t, "pg", 5433)
	if _, err := f.m.EnsureHostForward(context.Background(), d); err == nil {
		t.Fatal("deveria falhar")
	}
	if f.m.HostForwardActive("pg") {
		t.Error("não pode sobrar unit")
	}
}

func TestUfwRuleOnlyWhenActive(t *testing.T) {
	f := newHostFixture(t)
	dir := t.TempDir()
	calls := filepath.Join(dir, "ufw.calls")
	script := "#!/bin/sh\necho \"$@\" >> '" + calls + "'\n[ \"$1\" = status ] && echo 'Status: active'\nexit 0\n"
	if err := os.WriteFile(filepath.Join(dir, "ufw"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	d := f.db(t, "pg", 5433)
	hn, err := f.m.EnsureHostForward(context.Background(), d)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(calls)
	want := "allow from " + hn.Subnet + " to " + hn.Gateway + " port 5433 proto tcp comment brpanel"
	if !strings.Contains(string(got), want) {
		t.Errorf("ufw:\n%s\nquero %q", got, want)
	}
}
