package deploy

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/viniciusdev772/br_panel/internal/githubapp"
	"github.com/viniciusdev772/br_panel/internal/node"
	"github.com/viniciusdev772/br_panel/internal/settings"
	"github.com/viniciusdev772/br_panel/internal/store"
	"github.com/viniciusdev772/br_panel/internal/sysinfo"
)

// memNode reports a fixed memory (total zero = no answer, or a hang when block is set).
type memNode struct {
	node.Local
	name        string
	total, used int64
	block       chan struct{}
}

func (m memNode) Name() string { return m.name }
func (m memNode) Host(string) sysinfo.HostStats {
	if m.block != nil {
		<-m.block
	}
	return sysinfo.HostStats{MemTotal: m.total, MemUsed: m.used}
}

func placementDeployer(t *testing.T, local memNode, others ...memNode) *Deployer {
	t.Helper()
	st := openTestStore(t)
	set := settings.Default()
	d := New(st, t.TempDir(), func() settings.Settings { return set }, func() *githubapp.Client { return nil })
	d.Server = local
	byName := map[string]node.Node{}
	for _, o := range others {
		if err := st.AddNode(store.Node{Name: o.name, CertFP: "fp-" + o.name, Created: time.Now(), LastSeen: time.Now()}); err != nil {
			t.Fatal(err)
		}
		byName[o.name] = o
	}
	d.Servers = func(name string) node.Node { return byName[name] }
	return d
}

const gb = int64(1) << 30

func TestPickServerChoosesMostFreeMemory(t *testing.T) {
	d := placementDeployer(t,
		memNode{name: "local", total: 4 * gb, used: 3 * gb},
		memNode{name: "servidor-2", total: 8 * gb, used: 2 * gb},
		memNode{name: "servidor-3", total: 16 * gb, used: 15 * gb},
	)
	p := d.PickServer(context.Background(), true, false)
	if p.Node != "servidor-2" || p.FreeMB != 6144 {
		t.Fatalf("%+v", p)
	}
	if m := p.Message(); !strings.Contains(m, "Vai rodar em servidor servidor-2, o que tem mais memória livre agora") {
		t.Errorf("mensagem: %q", m)
	}
	// Docker (or no app user): only this server.
	if p := d.PickServer(context.Background(), false, false); p.Node != "" || !strings.Contains(p.Message(), "este servidor") {
		t.Errorf("só local: %+v", p)
	}
}

func TestPickServerSkipsServersWithoutContact(t *testing.T) {
	hang := make(chan struct{})
	t.Cleanup(func() { close(hang) })
	d := placementDeployer(t,
		memNode{name: "local", total: 4 * gb, used: 3 * gb},
		memNode{name: "mudo", total: 0},                       // answers with zeros
		memNode{name: "travado", total: 64 * gb, block: hang}, // never answers
	)
	start := time.Now()
	p := d.PickServer(context.Background(), true, false)
	if p.Node != "" || p.Name != node.LocalName {
		t.Fatalf("sem contato nunca é escolhido: %+v", p)
	}
	if time.Since(start) > 2*hostWait {
		t.Error("esperou demais pelo servidor travado")
	}
}

// An app with a domain is served by nginx here through the private network: a server that has not
// joined it yet cannot take the app, however much memory it has free.
func TestPickServerWithDomainNeedsPrivateNetwork(t *testing.T) {
	d := placementDeployer(t,
		memNode{name: "local", total: 4 * gb, used: 3 * gb},
		memNode{name: "fora-da-rede", total: 32 * gb, used: 1 * gb},
		memNode{name: "na-rede", total: 8 * gb, used: 2 * gb},
	)
	for _, n := range []string{"na-rede", "fora-da-rede"} { // both get an address at join
		if _, err := d.Store.AssignWGIP(n); err != nil {
			t.Fatal(err)
		}
	}
	// Only na-rede finished setting up WireGuard (its key is known); fora-da-rede only has the
	// address reserved and must not be chosen.
	if err := d.Store.SetNodeWGKey("na-rede", "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="); err != nil {
		t.Fatal(err)
	}
	if p := d.PickServer(context.Background(), true, true); p.Node != "na-rede" {
		t.Fatalf("com domínio, só servidor na rede privada: %+v", p)
	}
	if p := d.PickServer(context.Background(), true, false); p.Node != "fora-da-rede" {
		t.Fatalf("sem domínio, vale o com mais memória: %+v", p)
	}
}

func TestPickServerTieGoesToLocal(t *testing.T) {
	d := placementDeployer(t,
		memNode{name: "local", total: 4 * gb, used: 2 * gb},
		memNode{name: "servidor-2", total: 4 * gb, used: 2 * gb},
	)
	if p := d.PickServer(context.Background(), true, false); p.Node != "" {
		t.Fatalf("empate fica neste servidor: %+v", p)
	}
}
