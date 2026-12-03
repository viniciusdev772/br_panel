package dbengine

import (
	"encoding/base64"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/viniciusdev772/br_panel/internal/store"
)

func joinNode(t *testing.T, st *store.Store, name string) {
	t.Helper()
	if err := st.AddNode(store.Node{Name: name, CertFP: "fp-" + name, Created: time.Now(), LastSeen: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AssignWGIP(name); err != nil {
		t.Fatal(err)
	}
	if err := st.SetNodeWGKey(name, base64.StdEncoding.EncodeToString(make([]byte, 32))); err != nil {
		t.Fatal(err)
	}
}

func TestExposeOnHubWritesRestrictedForwarder(t *testing.T) {
	calls := fakeSystemctl(t, "")
	m := newTestManager(t)
	m.Proxyd = "/usr/lib/systemd/systemd-socket-proxyd"
	d := store.Database{Name: "pg", Kind: "postgres", Port: 5433, Username: "u", Password: "p", DBName: "app"}
	if err := m.Store.CreateDatabase(d); err != nil {
		t.Fatal(err)
	}

	// No server joined yet: there is no private network to open the database to.
	if err := m.ExposeOnHub("pg"); err == nil || !strings.Contains(err.Error(), "rede privada") {
		t.Fatalf("sem rede privada: %v", err)
	}
	if m.HubExposed(d) {
		t.Fatal("nada deveria existir")
	}

	joinNode(t, m.Store, "srv2")
	if err := m.ExposeOnHub("pg"); err != nil {
		t.Fatal(err)
	}
	sock, err := os.ReadFile(m.hubFile("pg", ".socket"))
	if err != nil {
		t.Fatal(err)
	}
	svc, _ := os.ReadFile(m.hubFile("pg", ".service"))
	for _, want := range []string{
		"ListenStream=10.77.0.1:5433", // the panel's address in the private network, the database's own port
		"BindToDevice=brpanel",        // only what arrives on the WireGuard interface
		"FreeBind=true",               // may start before the interface is up
		"IPAddressDeny=any", "IPAddressAllow=10.77.0.0/24",
		"After=wg-quick@brpanel.service",
	} {
		if !strings.Contains(string(sock), want) {
			t.Errorf("socket sem %q:\n%s", want, sock)
		}
	}
	for _, want := range []string{"ExecStart=/usr/lib/systemd/systemd-socket-proxyd 127.0.0.1:5433", "Requires=brpaneldb-pg.service", "IPAddressAllow=10.77.0.0/24 127.0.0.0/8"} {
		if !strings.Contains(string(svc), want) {
			t.Errorf("service sem %q:\n%s", want, svc)
		}
	}
	if strings.Contains(string(sock), "0.0.0.0") {
		t.Errorf("nunca em todas as interfaces:\n%s", sock)
	}
	if b, _ := os.ReadFile(calls); !strings.Contains(string(b), "enable --now brpanelfwdw-pg.socket") {
		t.Errorf("systemctl: %s", b)
	}
	if !m.HubExposed(d) {
		t.Error("deveria constar como aberto")
	}

	// A container database has no unit to depend on.
	dd := store.Database{Name: "rd", Kind: "redis", Port: 6380, Password: "p", Runtime: store.RuntimeDocker}
	_ = m.Store.CreateDatabase(dd)
	if err := m.ExposeOnHub("rd"); err != nil {
		t.Fatal(err)
	}
	if svc, _ := os.ReadFile(m.hubFile("rd", ".service")); strings.Contains(string(svc), "Requires=") {
		t.Errorf("contêiner não tem unit:\n%s", svc)
	}

	// Exposing is idempotent, and undone with the database.
	if err := m.ExposeOnHub("pg"); err != nil {
		t.Fatal(err)
	}
	m.UnexposeOnHub("pg")
	if m.HubExposed(d) {
		t.Error("deveria ter sido fechado")
	}
	if _, err := os.Stat(m.hubFile("pg", ".service")); err == nil {
		t.Error("o service deveria sumir")
	}
	// A database that is not on this server is not this server's to open.
	_ = m.Store.CreateDatabase(store.Database{Name: "far", Kind: "redis", Port: 6381, Password: "p", Node: "srv2"})
	if err := m.ExposeOnHub("far"); err == nil {
		t.Error("banco de outro servidor não se abre aqui")
	}
	if err := m.ExposeOnHub("nao-existe"); err == nil {
		t.Error("banco inexistente")
	}
}
