package monitor

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/viniciusdev772/br_panel/internal/docker"
	"github.com/viniciusdev772/br_panel/internal/docker/dockertest"
	"github.com/viniciusdev772/br_panel/internal/store"
)

type crig struct {
	t    *testing.T
	st   *store.Store
	srv  *dockertest.Server
	dk   *docker.Client
	sm   *sampler
	proc string
	cg   string
}

func newCRig(t *testing.T) *crig {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if err := st.Create(store.App{Name: "web", Repo: "r", Branch: "main", Runtime: store.RuntimeDocker, Docker: store.DockerSpec{Source: "image", Image: "x:1"}}); err != nil {
		t.Fatal(err)
	}
	srv := dockertest.New(t)
	srv.AddImage("x:1", dockertest.ImageSpec{})
	r := &crig{t: t, st: st, srv: srv, dk: srv.Client(), proc: t.TempDir(), cg: t.TempDir()}
	r.sm = &sampler{store: st, cgRoot: t.TempDir(), prev: map[string]cpuPrev{}, dk: func() *docker.Client { return r.dk },
		procRoot: r.proc, cgMount: r.cg, cgByID: map[string]docker.Cgroup{}, viaAPI: map[string]int{}}
	return r
}

// start runs a container labelled as an instance of app and returns its id and host PID.
func (r *crig) start(app, name string) (id string, pid int) {
	r.t.Helper()
	ctx := context.Background()
	c, err := r.dk.CreateContainer(ctx, docker.ContainerSpec{Name: name, Image: "x:1", Cmd: []string{"sleep", "1000"},
		Labels: map[string]string{"brpanel.managed": "1", "brpanel.app": app}})
	if err != nil {
		r.t.Fatal(err)
	}
	if err := r.dk.StartContainer(ctx, c.ID); err != nil {
		r.t.Fatal(err)
	}
	info, err := r.dk.InspectContainer(ctx, c.ID)
	if err != nil || info.State.Pid == 0 {
		r.t.Fatalf("inspect: %+v %v", info.State, err)
	}
	return c.ID, info.State.Pid
}

func write(t *testing.T, p, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// v2 lays out the /proc entry and the unified cgroup files of a container.
func (r *crig) v2(pid int, path string, usec, mem, inactive int) {
	write(r.t, filepath.Join(r.proc, strconv.Itoa(pid), "cgroup"), "0::"+path+"\n")
	d := filepath.Join(r.cg, path)
	write(r.t, filepath.Join(d, "cpu.stat"), "usage_usec "+strconv.Itoa(usec)+"\n")
	write(r.t, filepath.Join(d, "memory.current"), strconv.Itoa(mem)+"\n")
	write(r.t, filepath.Join(d, "memory.stat"), "inactive_file "+strconv.Itoa(inactive)+"\n")
}

func (r *crig) point(app string, n int) store.Point {
	r.t.Helper()
	pts := r.st.Metrics(app, time.Unix(0, 0), 1)
	if len(pts) != n {
		r.t.Fatalf("pontos de %s = %+v, quero %d", app, pts, n)
	}
	return pts[n-1]
}

func inspects(r *crig) int { return len(r.srv.CallsTo("GET /containers/")) }

func TestContainerMetricsFromCgroupV2(t *testing.T) {
	r := newCRig(t)
	id, pid := r.start("web", "brp-web-r1-0")
	r.v2(pid, "/system.slice/docker-"+id+".scope", 1_000_000, 50<<20, 10<<20)
	t0 := time.Unix(1_800_000_000, 0)
	r.sm.sample(t0)
	r.v2(pid, "/system.slice/docker-"+id+".scope", 8_500_000, 60<<20, 10<<20)
	r.sm.sample(t0.Add(15 * time.Second))
	p := r.point("web", 2)
	if p.CPU != 50 || p.Mem != 50<<20 {
		t.Errorf("ponto = %+v, quero 50%% e 50 MB (memória sem o cache inativo)", p)
	}
	if len(r.srv.CallsTo("GET /containers/"+id+"/stats")) != 0 {
		t.Error("com o cgroup legível não se usa a API de stats")
	}
}

func TestContainerMetricsFromCgroupV1(t *testing.T) {
	r := newCRig(t)
	id, pid := r.start("web", "brp-web-r1-0")
	write(t, filepath.Join(r.proc, strconv.Itoa(pid), "cgroup"),
		"12:memory:/docker/"+id+"\n11:cpu,cpuacct:/docker/"+id+"\n1:name=systemd:/docker/"+id+"\n0::/docker/"+id+"\n")
	mem := filepath.Join(r.cg, "memory", "docker", id)
	cpu := filepath.Join(r.cg, "cpu,cpuacct", "docker", id)
	lay := func(ns, usage int) {
		write(t, filepath.Join(cpu, "cpuacct.usage"), strconv.Itoa(ns)+"\n")
		write(t, filepath.Join(mem, "memory.usage_in_bytes"), strconv.Itoa(usage)+"\n")
		write(t, filepath.Join(mem, "memory.stat"), "cache 1\ntotal_inactive_file "+strconv.Itoa(4<<20)+"\n")
	}
	lay(2_000_000_000, 40<<20)
	t0 := time.Unix(1_800_000_000, 0)
	r.sm.sample(t0)
	lay(2_000_000_000+3_000_000_000, 44<<20) // 3 s of CPU in 15 s
	r.sm.sample(t0.Add(15 * time.Second))
	p := r.point("web", 2)
	if p.CPU != 20 || p.Mem != 40<<20 {
		t.Errorf("ponto = %+v, quero 20%% e 40 MB", p)
	}
	if len(r.srv.CallsTo("GET /containers/"+id+"/stats")) != 0 {
		t.Error("o cgroup v1 é lido direto, sem a API")
	}
}

func TestContainerMetricsFallBackToStats(t *testing.T) {
	r := newCRig(t)
	id, _ := r.start("web", "brp-web-r1-0") // no /proc tree: the cgroup cannot be found
	r.sm.sample(time.Unix(1_800_000_000, 0))
	p := r.point("web", 1)
	if p.Mem != 8<<20 { // the fake reports 10 MB usage with 2 MB of inactive file
		t.Errorf("memória = %d, quero %d", p.Mem, 8<<20)
	}
	if len(r.srv.CallsTo("GET /containers/"+id+"/stats")) != 1 {
		t.Error("o fallback pede uma amostra à API")
	}
	// A container known to need the API is not inspected again every tick.
	before := inspects(r)
	r.sm.sample(time.Unix(1_800_000_015, 0))
	if got := inspects(r) - before; got != 2 { // the list and one stats call, no inspect
		t.Errorf("segunda rodada fez %d chamadas, quero 2 (lista + stats)", got)
	}
	r.point("web", 2)
}

func TestContainerCgroupCachedByIDAndResolvedAgainWhenItMoves(t *testing.T) {
	r := newCRig(t)
	id, pid := r.start("web", "brp-web-r1-0")
	first := "/system.slice/docker-" + id + ".scope"
	r.v2(pid, first, 1_000_000, 50<<20, 0)
	t0 := time.Unix(1_800_000_000, 0)
	r.sm.sample(t0)
	if len(r.sm.cgByID) != 1 {
		t.Fatalf("cache = %v", r.sm.cgByID)
	}
	// The /proc entry disappears: the cached cgroup still answers without an inspect.
	_ = os.RemoveAll(filepath.Join(r.proc, strconv.Itoa(pid)))
	r.v2(pid, first, 2_000_000, 50<<20, 0)
	_ = os.RemoveAll(filepath.Join(r.proc, strconv.Itoa(pid)))
	before := len(r.srv.CallsTo("GET /containers/" + id + "/json"))
	r.sm.sample(t0.Add(15 * time.Second))
	if got := len(r.srv.CallsTo("GET /containers/"+id+"/json")) - before; got != 0 {
		t.Errorf("o cache por ID evita %d inspeção(ões)", got)
	}
	// The container restarts: the old cgroup is gone and the PID file names the new one.
	_ = os.RemoveAll(filepath.Join(r.cg, first))
	second := "/system.slice/docker-" + id + "-novo.scope"
	r.v2(pid, second, 9_000_000, 70<<20, 0)
	r.sm.sample(t0.Add(30 * time.Second))
	p := r.point("web", 3)
	if p.Mem != 70<<20 {
		t.Errorf("depois do reinício = %+v", p)
	}
	if r.sm.cgByID[id].Dir != filepath.Join(r.cg, second) {
		t.Errorf("cgroup novo não guardado: %+v", r.sm.cgByID[id])
	}
}

func TestContainerGroupsSumInstancesAndIgnoreForeign(t *testing.T) {
	r := newCRig(t)
	id0, pid0 := r.start("web", "brp-web-r1-0")
	id1, pid1 := r.start("web", "brp-web-r1-1")
	r.v2(pid0, "/s/"+id0, 1_000_000, 10<<20, 0)
	r.v2(pid1, "/s/"+id1, 2_000_000, 30<<20, 0)
	// A container of someone else is not a panel container and never listed.
	if _, err := r.dk.CreateContainer(context.Background(), docker.ContainerSpec{Name: "outro", Image: "x:1"}); err != nil {
		t.Fatal(err)
	}
	r.sm.sample(time.Unix(1_800_000_000, 0))
	if p := r.point("web", 1); p.Mem != 40<<20 {
		t.Errorf("a soma das instâncias = %+v", p)
	}
}

func TestStoppedOrMissingDaemonLeavesAGap(t *testing.T) {
	r := newCRig(t)
	id, pid := r.start("web", "brp-web-r1-0")
	r.v2(pid, "/s/"+id, 1_000_000, 10<<20, 0)
	if err := r.dk.StopContainer(context.Background(), id, 0); err != nil {
		t.Fatal(err)
	}
	r.sm.sample(time.Unix(1_800_000_000, 0))
	if pts := r.st.Metrics("web", time.Unix(0, 0), 1); len(pts) != 0 {
		t.Errorf("contêiner parado não gera ponto: %+v", pts)
	}
	r.sm.dk = func() *docker.Client { return docker.New(filepath.Join(t.TempDir(), "nenhum.sock")) }
	r.sm.sample(time.Unix(1_800_000_015, 0))
	r.sm.dk = nil
	r.sm.sample(time.Unix(1_800_000_030, 0))
	if pts := r.st.Metrics("web", time.Unix(0, 0), 1); len(pts) != 0 || len(r.sm.prev) != 0 {
		t.Errorf("sem daemon, só um buraco no gráfico: %+v", pts)
	}
}

// Real daemon: a running container is sampled through the cgroup files of the host or, where they
// cannot be read (the dev box is cgroup v1 inside a sandbox), through the Stats fallback.
func TestRealContainerIsSampled(t *testing.T) {
	dk := dockertest.RequireDaemon(t)
	dockertest.RealImage(t, dk, dockertest.Alpine)
	dockertest.Cleanup(t, dk)
	st, err := store.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	app := dockertest.Unique("wp7mon")
	if err := st.Create(store.App{Name: app, Repo: "r", Branch: "main", Runtime: store.RuntimeDocker, Docker: store.DockerSpec{Source: "image", Image: dockertest.Alpine}}); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	c, err := dk.CreateContainer(ctx, docker.ContainerSpec{Name: app, Image: dockertest.Alpine, Cmd: []string{"sleep", "120"},
		Labels: map[string]string{"brpanel.managed": "1", "brpanel.app": app, "brpanel.test": "1"}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = dk.RemoveContainer(context.Background(), c.ID, true, true) })
	if err := dk.StartContainer(ctx, c.ID); err != nil {
		t.Fatal(err)
	}
	sm := &sampler{store: st, cgRoot: t.TempDir(), prev: map[string]cpuPrev{}, dk: func() *docker.Client { return dk },
		procRoot: "/proc", cgMount: cgroupMount, cgByID: map[string]docker.Cgroup{}, viaAPI: map[string]int{}}
	sm.sample(time.Now())
	pts := st.Metrics(app, time.Unix(0, 0), 1)
	if len(pts) != 1 || pts[0].Mem <= 0 {
		t.Fatalf("amostra real = %+v (cgroup em cache: %v, via API: %v)", pts, sm.cgByID, sm.viaAPI)
	}
	t.Logf("memória %d KB, lida por %s", pts[0].Mem>>10, map[bool]string{true: "cgroup", false: "API de stats"}[len(sm.cgByID) > 0])
}
