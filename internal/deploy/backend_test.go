package deploy

import (
	"bytes"
	"context"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/viniciusdev772/br_panel/internal/docker"
	"github.com/viniciusdev772/br_panel/internal/store"
)

// calls reads what the fake scripts logged, one invocation per line.
func calls(t *testing.T, log string) []string {
	t.Helper()
	b, _ := os.ReadFile(log)
	if len(b) == 0 {
		return nil
	}
	return strings.Split(strings.TrimRight(string(b), "\n"), "\n")
}

const fakeSystemctl = `echo "$@" >> "$(dirname "$0")/calls"
case "$1" in
is-active) echo active ;;
show) printf 'ActiveState=active\nSubState=running\nNRestarts=2\nMainPID=42\n' ;;
esac
exit 0`

func TestSystemdFacadeUsesTheUnitsOfEveryInstance(t *testing.T) {
	d, st := mountDeployer(t)
	log := fakeBin(t, map[string]string{
		"systemctl":  fakeSystemctl,
		"journalctl": `echo "journalctl $@" >> "$(dirname "$0")/calls"; echo linha-do-journal`,
	})
	a, _ := st.Get("web")
	a.Replicas = 2

	if got := d.State(a); got != "active" {
		t.Errorf("State = %q", got)
	}
	s := d.Status(a)
	if s.State != "active" || s.Info.Restarts != 4 || s.Info.PID != 42 { // restarts summed over both instances
		t.Errorf("Status = %+v", s)
	}
	if out := d.Logs(a, 50); !strings.Contains(out, "linha-do-journal") {
		t.Errorf("Logs = %q", out)
	}
	if out, err := d.Control(a, "restart"); err != nil {
		t.Fatalf("Control: %v %s", err, out)
	}
	if _, err := d.Control(a, "rm -rf"); err == nil {
		t.Error("ação desconhecida deve ser recusada")
	}
	all := strings.Join(calls(t, log), "\n")
	for _, want := range []string{
		"is-active brpanel-web.service", "is-active brpanelr1-web.service",
		"journalctl -n 50 --no-pager -o short-iso -u brpanel-web.service -u brpanelr1-web.service",
		"restart brpanel-web.service brpanelr1-web.service",
	} {
		if !strings.Contains(all, want) {
			t.Errorf("faltou a chamada %q em:\n%s", want, all)
		}
	}
	if strings.Contains(all, "rm -rf") {
		t.Error("uma ação inválida não pode chegar ao systemctl")
	}
}

func TestStopForMaintenanceAndStartAfter(t *testing.T) {
	d, st := mountDeployer(t)
	log := fakeBin(t, map[string]string{"systemctl": fakeSystemctl})
	a, _ := st.Get("web")
	if err := d.StopForMaintenance(a); err != nil {
		t.Fatal(err)
	}
	if err := d.StartAfter(a); err != nil {
		t.Fatal(err)
	}
	if got := calls(t, log); len(got) != 2 || got[0] != "stop brpanel-web.service" || got[1] != "start brpanel-web.service" {
		t.Errorf("chamadas = %q", got)
	}

	fakeBin(t, map[string]string{"systemctl": `echo "Unit not found" ; exit 5`})
	err := d.StartAfter(a)
	if err == nil || !strings.Contains(err.Error(), "Unit not found") {
		t.Errorf("o erro deve trazer a saída do systemctl: %v", err)
	}
}

// A docker app must never fall through to systemd, even with no daemon to talk to.
func TestDockerAppNeverReachesSystemd(t *testing.T) {
	d, st := mountDeployer(t)
	d.Docker = func() *docker.Client { return docker.New(filepath.Join(t.TempDir(), "sem-daemon.sock")) }
	log := fakeBin(t, map[string]string{"systemctl": fakeSystemctl, "journalctl": `echo x >> "$(dirname "$0")/calls"`})
	a := store.App{Name: "site", Repo: "-", Branch: "main", Port: 3100, Runtime: store.RuntimeDocker}
	if err := st.Create(a); err != nil {
		t.Fatal(err)
	}
	if d.State(a) != "unknown" || d.Status(a).State != "unknown" {
		t.Error("sem o backend Docker o estado é desconhecido, nunca o de um unit systemd")
	}
	if _, err := d.Control(a, "stop"); err == nil {
		t.Error("Control em app Docker deve falhar até o runtime existir")
	}
	if err := d.Restart(a); err == nil {
		t.Error("Restart em app Docker deve falhar até o runtime existir")
	}
	if err := d.Scale(context.Background(), a, 2, &bytes.Buffer{}); err == nil {
		t.Error("Scale em app Docker deve falhar até o runtime existir")
	}
	if _, err := d.Exec(context.Background(), a, 0, "", []string{"ls"}, &bytes.Buffer{}); err == nil {
		t.Error("Exec")
	}
	if !strings.Contains(d.Logs(a, 10), "Docker") {
		t.Error("o log explica que o runtime não existe")
	}
	if err := d.Remove("site"); err != nil {
		t.Fatalf("excluir um app Docker deve funcionar: %v", err)
	}
	if got := calls(t, log); len(got) != 0 {
		t.Errorf("nenhum systemctl/journalctl deveria ter rodado: %q", got)
	}
}

func TestExecIsDockerOnly(t *testing.T) {
	d, st := mountDeployer(t)
	a, _ := st.Get("web")
	_, err := d.Exec(context.Background(), a, 0, "", []string{"ls"}, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "só para apps Docker") {
		t.Errorf("err = %v", err)
	}
}

func TestScaleRefusesDockerAppWhileDeploying(t *testing.T) {
	d, st := mountDeployer(t)
	a := store.App{Name: "site", Repo: "-", Branch: "main", Port: 3100, Runtime: store.RuntimeDocker}
	if err := st.Create(a); err != nil {
		t.Fatal(err)
	}
	if _, ok := st.BeginDeploy("site"); !ok {
		t.Fatal("BeginDeploy")
	}
	err := d.Scale(context.Background(), a, 2, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "deploy está em andamento") {
		t.Errorf("err = %v", err)
	}
}

func TestLockAppSerializesAndHonoursContext(t *testing.T) {
	d, _ := mountDeployer(t)
	unlock, err := d.lockApp(context.Background(), "web")
	if err != nil {
		t.Fatal(err)
	}
	// Another app is independent.
	other, err := d.lockApp(context.Background(), "api")
	if err != nil {
		t.Fatal(err)
	}
	other()

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := d.lockApp(ctx, "web"); err == nil {
		t.Fatal("a segunda trava deveria esperar e desistir com o contexto")
	}
	got := make(chan struct{})
	go func() {
		u, err := d.lockApp(context.Background(), "web")
		if err == nil {
			u()
		}
		close(got)
	}()
	select {
	case <-got:
		t.Fatal("entrou com a trava ocupada")
	case <-time.After(50 * time.Millisecond):
	}
	unlock()
	select {
	case <-got:
	case <-time.After(5 * time.Second):
		t.Fatal("não entrou depois de liberar")
	}
}

// Control, Restart and Scale wait for an activation in progress instead of racing it.
func TestControlWaitsForTheAppLock(t *testing.T) {
	d, st := mountDeployer(t)
	log := fakeBin(t, map[string]string{"systemctl": fakeSystemctl})
	a, _ := st.Get("web")
	unlock, _ := d.lockApp(context.Background(), "web")
	done := make(chan struct{})
	go func() {
		_, _ = d.Control(a, "stop")
		close(done)
	}()
	select {
	case <-done:
		t.Fatal("Control não esperou a trava")
	case <-time.After(100 * time.Millisecond):
	}
	if len(calls(t, log)) != 0 {
		t.Error("nada deveria ter rodado ainda")
	}
	unlock()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Control não terminou")
	}
}

func TestSiteForUsesTheLiveBlock(t *testing.T) {
	a := store.App{Name: "site", Domain: "site.exemplo.com", Port: 3100, Replicas: 2, PortOff: 2, ActiveN: 2, Runtime: store.RuntimeDocker, Docker: store.DockerSpec{Stride: 2}}
	site := siteFor(a)
	if site.Upstream != "127.0.0.1:3102" || len(site.Upstreams) != 2 || site.Upstreams[0] != "127.0.0.1:3102" || site.Upstreams[1] != "127.0.0.1:3103" {
		t.Errorf("upstreams = %q %q", site.Upstream, site.Upstreams)
	}
	plain := siteFor(store.App{Name: "web", Domain: "w.exemplo.com", Port: 3000, Replicas: 2})
	if plain.Upstream != "127.0.0.1:3000" || plain.Upstreams[1] != "127.0.0.1:3001" {
		t.Errorf("systemd mudou: %q", plain.Upstreams)
	}
}

func TestPortConflictCountsTheLiveBlockOutsideTheReservation(t *testing.T) {
	d, st := mountDeployer(t) // "web" owns 3001
	dock := store.App{Name: "site", Repo: "-", Branch: "main", Port: 3100, Replicas: 2, Runtime: store.RuntimeDocker,
		Docker: store.DockerSpec{Source: "image", Image: "x", Stride: 2, Strategy: "recreate"}}
	if err := st.Create(dock); err != nil {
		t.Fatal(err)
	}
	r, err := st.BeginRelease("site", "t", "", "", store.ReleaseSnapshot{})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.FinishRelease(r.ID, store.ReleaseRetired, "i", "id", ""); err != nil {
		t.Fatal(err)
	}
	// The app was blue/green and its live block is the second color; the strategy was then edited
	// to recreate, so the reservation is [3100,3101] while the containers listen on 3102-3103.
	if err := st.ActivateRelease("site", r.ID, 2, 2, 2); err != nil {
		t.Fatal(err)
	}
	other := store.App{Name: "outro", Port: 3102, Replicas: 1}
	if msg := d.PortConflict(other); !strings.Contains(msg, `"site"`) || !strings.Contains(msg, "3102 a 3103") {
		t.Errorf("a porta do bloco vivo deve conflitar: %q", msg)
	}
	if msg := d.PortConflict(store.App{Name: "outro", Port: 3104, Replicas: 1}); msg != "" {
		t.Errorf("3104 está livre: %q", msg)
	}
	// And the allocator does not hand them out.
	if p := d.PickPortRange("outro", 1); p == 3102 || p == 3103 || p == 3100 || p == 3101 {
		t.Errorf("PickPortRange devolveu uma porta do app Docker: %d", p)
	}
}

func TestIdleOffsetTable(t *testing.T) {
	g := func(port, stride, off, active int) store.App { // blue/green docker app with a live block
		return store.App{Port: port, Runtime: store.RuntimeDocker, PortOff: off, ActiveN: active, Replicas: 1,
			Docker: store.DockerSpec{Stride: stride}}
	}
	cases := []struct {
		name   string
		app    store.App
		n      int
		off    int
		wantOK bool
	}{
		{"primeiro deploy usa o bloco 0", g(3000, 2, 0, 0), 2, 0, true},
		{"vivo no bloco 0, o novo vai para o 1", g(3000, 2, 0, 2), 2, 2, true},
		{"vivo no bloco 1, o novo volta ao 0", g(3000, 2, 2, 2), 2, 0, true},
		{"vivo com 1 de 2 no bloco 0", g(3000, 2, 0, 1), 2, 2, true},
		{"mais instâncias que o stride: 4 em stride 2, vivo no 0 -> recreate", g(3000, 2, 0, 2), 4, 0, false},
		{"mais instâncias que o stride, primeiro deploy cabe no 0", g(3000, 2, 0, 0), 4, 0, true},
		{"mais instâncias que o stride, vivo no 1 -> recreate", g(3000, 2, 2, 2), 4, 0, false},
		{"vivo atravessa os dois blocos (4 em stride 2) -> recreate", g(3000, 2, 0, 4), 2, 0, false},
		{"stride 1, vivo no 0", g(3000, 1, 0, 1), 1, 1, true},
		{"stride 1, vivo no 1", g(3000, 1, 1, 1), 1, 0, true},
		{"stride 3, 2 instâncias, vivo 3-4", g(3000, 3, 3, 2), 2, 0, true},
		{"instâncias zero conta como uma", g(3000, 2, 0, 0), 0, 0, true},
		{"recreate sempre usa 0 e nunca cai no fallback", store.App{Port: 3000, Runtime: store.RuntimeDocker, PortOff: 0, ActiveN: 2, Replicas: 2,
			Docker: store.DockerSpec{Stride: 2, Strategy: "recreate"}}, 2, 0, true},
		{"systemd sempre 0", store.App{Port: 3000, Replicas: 2, ActiveN: 0}, 2, 0, true},
	}
	for _, c := range cases {
		off, ok := idleOffset(c.app, c.n)
		if off != c.off || ok != c.wantOK {
			t.Errorf("%s: idleOffset = (%d, %v), quero (%d, %v)", c.name, off, ok, c.off, c.wantOK)
		}
	}
}

// Whatever sequence of deploys, replica edits and stride growth, the block a deploy picks never
// touches the live block, and always stays inside the app's reservation. This is the invariant
// that "derive the idle block from the current replica count" broke.
func TestIdleOffsetNeverOverlapsTheLiveBlock(t *testing.T) {
	rng := rand.New(rand.NewSource(7))
	for run := 0; run < 400; run++ {
		a := store.App{Port: 3000, Runtime: store.RuntimeDocker, Replicas: 1 + rng.Intn(3),
			Docker: store.DockerSpec{Stride: 1 + rng.Intn(3)}}
		if rng.Intn(5) == 0 {
			a.Docker.Strategy = "recreate"
		}
		for step := 0; step < 30; step++ {
			switch rng.Intn(4) {
			case 0: // edit the replica count (the stride stays)
				a.Replicas = 1 + rng.Intn(5)
			case 1: // stride grows at the next deploy, as the edit handler will do
				a.Docker.Stride = max(a.Docker.Stride, a.Replicas)
			case 2: // scale the live set within what the stride allows
				if a.ActiveN > 0 {
					a.ActiveN = 1 + rng.Intn(a.Stride())
				}
			default: // deploy
				n := a.Replicas
				off, ok := idleOffset(a, n)
				if !ok && off != 0 {
					t.Fatalf("o fallback usa o bloco 0, veio %d", off)
				}
				lo, hi := a.Port+off, a.Port+off+n
				if a.Docker.IsBlueGreen() && ok {
					if off+n > a.Slots() {
						t.Fatalf("run %d: bloco [%d,%d) fora da reserva de %d portas: %+v", run, lo, hi, a.Slots(), a)
					}
					if a.ActiveN > 0 && lo < a.InstancePort(0)+a.ActiveN && a.InstancePort(0) < hi {
						t.Fatalf("run %d: o bloco novo [%d,%d) toca o vivo [%d,%d): %+v", run, lo, hi, a.InstancePort(0), a.InstancePort(0)+a.ActiveN, a)
					}
				}
				a.PortOff, a.ActiveN = off, n // the new set becomes the live one
			}
		}
	}
}

// The sequence the design calls out: replicas 2 -> 4, scale, deploy, deploy.
func TestIdleOffsetReplicasTwoToFour(t *testing.T) {
	a := store.App{Port: 3000, Runtime: store.RuntimeDocker, Replicas: 2, Docker: store.DockerSpec{Stride: 2}}
	off, ok := idleOffset(a, 2)
	if off != 0 || !ok {
		t.Fatalf("deploy 1: %d %v", off, ok)
	}
	a.PortOff, a.ActiveN = off, 2

	a.Replicas = 4 // edit: more replicas than the stride
	off, ok = idleOffset(a, 4)
	if ok || off != 0 {
		t.Fatalf("deploy 2 com 4 réplicas em stride 2 deve cair em recreate, veio %d %v", off, ok)
	}
	a.PortOff, a.ActiveN = 0, 4 // recreate: 4 containers on 3000-3003
	a.Docker.Stride = 4         // the edit grew the stride after PortConflict accepted it

	off, ok = idleOffset(a, 4) // next deploy: the live block is [3000,3004), the other color starts at 3004
	if off != 4 || !ok {
		t.Fatalf("deploy 3: %d %v", off, ok)
	}
	a.PortOff, a.ActiveN = off, 4
	off, ok = idleOffset(a, 4)
	if off != 0 || !ok {
		t.Fatalf("deploy 4 volta ao bloco 0: %d %v", off, ok)
	}
}
