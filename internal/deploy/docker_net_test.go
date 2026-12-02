package deploy

import (
	"bytes"
	"context"
	"net/netip"
	"os"
	"strings"
	"testing"

	"github.com/viniciusdev772/br_panel/internal/dbengine"
	"github.com/viniciusdev772/br_panel/internal/docker"
	"github.com/viniciusdev772/br_panel/internal/docker/dockertest"
	"github.com/viniciusdev772/br_panel/internal/settings"
	"github.com/viniciusdev772/br_panel/internal/store"
)

func TestDockerDBContext(t *testing.T) {
	d, st := mountDeployer(t)
	fakeBin(t, map[string]string{"systemctl": fakeSystemctl})
	fake := dockertest.New(t)
	d.Docker = func() *docker.Client { return fake.Client() }
	saved := ""
	d.DBs = dbengine.New(st, d.DataDir, d.Settings)
	d.DBs.Docker = d.Docker
	d.DBs.Proxyd = "/usr/lib/systemd/systemd-socket-proxyd"
	d.DBs.HostPrefixes = func() []netip.Prefix { return nil }
	d.DBs.SaveHostSubnet = func(c string) error { saved = c; return nil }
	oldSet := d.Settings
	d.Settings = func() settings.Settings { s := oldSet(); s.DockerHostSubnet = saved; return s }
	d.DBs.Settings = d.Settings
	if err := os.MkdirAll(d.Settings().UnitDir, 0o755); err != nil {
		t.Fatal(err)
	}

	for _, db := range []store.Database{
		{Name: "pg", Kind: "postgres", Port: 5433, Username: "u", Password: "p", DBName: "app"},
		{Name: "cache", Kind: "redis", Port: 6380, Username: "default", Password: "r", Runtime: store.RuntimeDocker},
		{Name: "unused", Kind: "mysql", Port: 3307, Username: "u", Password: "p", DBName: "x"},
	} {
		if err := st.CreateDatabase(db); err != nil {
			t.Fatal(err)
		}
	}
	a := store.App{Name: "web", Env: "DB=${{pg.URL}}\nREDIS=${{cache.REDIS_URL}}\nGONE=${{nope.URL}}"}
	var log bytes.Buffer
	c, err := d.dockerDBContext(context.Background(), a, &log)
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Networks) != 2 || c.Networks[0] != "brpanel-hostdb-pg" || c.Networks[1] != "brpanel-db-cache" {
		t.Errorf("redes = %v (só as dos bancos citados)", c.Networks)
	}
	gw := c.Target.Gateways["pg"]
	if gw == "" || !strings.HasPrefix(gw, "10.250.") {
		t.Errorf("gateway = %q", gw)
	}
	pg, _ := c.Resolve("${{pg.URL}}")
	rd, _ := c.Resolve("${{cache.REDIS_URL}}")
	if pg != "postgresql://u:p@"+gw+":5433/app" || rd != "redis://default:r@cache:6379" {
		t.Errorf("pg=%q redis=%q", pg, rd)
	}
	if _, err := fake.Client().InspectNetwork(context.Background(), "brpanel-hostdb-unused"); err == nil {
		t.Error("banco não referenciado não ganha rede")
	}
	if !strings.Contains(log.String(), gw) {
		t.Errorf("log sem o endereço: %q", log.String())
	}
}

func TestDockerDBContextWithoutDockerFails(t *testing.T) {
	d, st := mountDeployer(t)
	d.DBs = dbengine.New(st, d.DataDir, d.Settings) // no Docker client
	if err := st.CreateDatabase(store.Database{Name: "pg", Kind: "postgres", Port: 5433}); err != nil {
		t.Fatal(err)
	}
	fakeBin(t, map[string]string{"systemctl": fakeSystemctl})
	if _, err := d.dockerDBContext(context.Background(), store.App{Env: "A=${{pg.URL}}"}, nil); err == nil {
		t.Error("sem Docker o contêiner não alcança o banco: deve falhar com mensagem")
	}
}
