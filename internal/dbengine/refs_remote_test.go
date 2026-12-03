package dbengine

import (
	"encoding/base64"
	"strings"
	"testing"

	"github.com/viniciusdev772/br_panel/internal/store"
)

func TestRefsToADatabaseOnAnotherServer(t *testing.T) {
	key := base64.StdEncoding.EncodeToString(make([]byte, 32))
	nodes := []store.Node{
		{Name: "srv2", WGIP: "10.77.0.2", WGPubKey: key},
		{Name: "srv3", WGIP: "10.77.0.3", WGPubKey: key},
		{Name: "novo", WGIP: "10.77.0.4"}, // no key yet: not in the network
	}
	redis := store.Database{Name: "cache", Kind: "redis", Port: 6380, Password: "pw", Node: "srv2"}
	maria := store.Database{Name: "maria", Kind: "mysql", Port: 3307, Username: "root", Password: "pw", DBName: "app", Node: "srv2"}
	local := store.Database{Name: "pg", Kind: "postgres", Port: 5433, Username: "postgres", Password: "pw", DBName: "app"}
	dbs := []store.Database{redis, maria, local}

	cases := []struct {
		name, reader, text, want string
	}{
		{"app no centro", "", "${{cache.URL}}", "redis://default:pw@10.77.0.2:6380"},
		{"app no mesmo servidor do banco", "srv2", "${{cache.URL}}", "redis://default:pw@127.0.0.1:6380"},
		{"app em outro servidor remoto (passa pelo centro)", "srv3", "${{cache.HOST}}:${{cache.PORT}}", "10.77.0.2:6380"},
		{"mariadb só escuta na rede privada, até no próprio servidor", "srv2", "${{maria.HOST}}", "10.77.0.2"},
		{"banco local continua em 127.0.0.1", "", "${{pg.HOST}}", "127.0.0.1"},
	}
	for _, c := range cases {
		got, unknown := ResolveFor(c.text, dbs, TargetForNode(c.reader, nodes))
		if got != c.want || len(unknown) != 0 {
			t.Errorf("%s: %q %v (queria %q)", c.name, got, unknown, c.want)
		}
	}

	// Without an address in the network the reference is reported, never pointed at loopback.
	if got, unknown := ResolveFor("${{cache.URL}}", dbs, TargetForNode("", nodes[2:])); len(unknown) != 1 || !strings.Contains(got, "${{") {
		t.Errorf("sem rede privada: %q %v", got, unknown)
	}
	if got, unknown := ResolveFor("${{cache.URL}}", dbs, Target{}); len(unknown) != 1 {
		t.Errorf("sem alvo de servidor: %q %v", got, unknown)
	}
	// A database of the panel's server listens on its loopback: from another server, 127.0.0.1
	// would be that server itself, so it is reached at the panel's address of the private network
	// (where ExposeOnHub puts a forwarder).
	if got, unknown := ResolveFor("${{pg.HOST}}:${{pg.PORT}}", dbs, TargetForNode("srv2", nodes)); len(unknown) != 0 || got != "10.77.0.1:5433" {
		t.Errorf("banco do painel visto de outro servidor: %q %v", got, unknown)
	}
	// Docker app on another server reads it the same way.
	dt := TargetForNode("srv2", nodes)
	dt.Docker = true
	if got, _ := ResolveFor("${{pg.HOST}}", dbs, dt); got != "10.77.0.1" {
		t.Errorf("app Docker em outro servidor: %q", got)
	}
	// Without the private network (no server joined) the reference is still reported.
	if got, unknown := ResolveFor("${{pg.HOST}}", dbs, Target{Node: "srv9"}); len(unknown) != 1 || got != "${{pg.HOST}}" {
		t.Errorf("sem rede privada: %q %v", got, unknown)
	}

	// The existence check does not depend on where the reader runs.
	if err := CheckRefs("${{cache.URL}} ${{maria.PORT}}", dbs); err != nil {
		t.Errorf("CheckRefs: %v", err)
	}
	if err := CheckRefs("${{cache.NADA}} ${{outro.URL}}", dbs); err == nil || !strings.Contains(err.Error(), "cache.NADA") || !strings.Contains(err.Error(), "outro.URL") {
		t.Errorf("CheckRefs deveria listar as inexistentes: %v", err)
	}
}

func TestInstanceBindingOnAnotherServer(t *testing.T) {
	remote := Instance{Database: store.Database{Kind: "postgres", Node: "srv2"}, BindIP: "10.77.0.2"}
	if got := remote.BindAddr(); got != "10.77.0.2" {
		t.Errorf("bind do banco remoto: %q (nunca 0.0.0.0 por padrão)", got)
	}
	if got := strings.Join(remote.BindAddrs(), ","); got != "127.0.0.1,10.77.0.2" {
		t.Errorf("endereços: %q", got)
	}
	remote.Public = true
	if remote.BindAddr() != "0.0.0.0" || strings.Join(remote.BindAddrs(), ",") != "0.0.0.0" {
		t.Error("acesso externo é opt-in e escuta em 0.0.0.0")
	}
	if (Instance{}).BindAddr() != "127.0.0.1" {
		t.Error("o banco local continua em loopback")
	}
	pg := pgEngine{}
	remote.Public = false
	if cmd := pg.execStart(remote, pgBins{dir: "/usr/lib/postgresql/16/bin"}); !strings.Contains(cmd, "listen_addresses=127.0.0.1,10.77.0.2 ") {
		t.Errorf("postgres: %s", cmd)
	}
	if cmd := (mysqlEngine{}).execStart(Instance{Database: store.Database{Kind: "mysql"}, BindIP: "10.77.0.2"}, mysqlBins{server: "/usr/sbin/mariadbd"}); !strings.Contains(cmd, "--bind-address=10.77.0.2 ") {
		t.Errorf("mariadb: %s", cmd)
	}
}
