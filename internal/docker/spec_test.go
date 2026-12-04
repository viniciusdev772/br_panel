package docker_test

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/viniciusdev772/br_panel/internal/docker"
	"github.com/viniciusdev772/br_panel/internal/docker/dockertest"
)

func createBody(t *testing.T, srv *dockertest.Server) map[string]any {
	t.Helper()
	calls := srv.CallsTo("POST /containers/create")
	if len(calls) == 0 {
		t.Fatal("no create call")
	}
	var m map[string]any
	if err := json.Unmarshal(calls[len(calls)-1].Body, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestContainerSpecWireFormat(t *testing.T) {
	srv := dockertest.New(t)
	srv.AddImage("app:1", dockertest.ImageSpec{})
	dk := srv.Client()
	mount := t.TempDir()
	zero, stop := int64(0), 30
	_, err := dk.CreateContainer(context.Background(), docker.ContainerSpec{
		Name: "wire", Image: "app:1", Cmd: []string{"run", "--x"}, Env: []string{"A=1"}, User: "1000:1000", WorkingDir: "/app",
		Labels:      map[string]string{"brpanel.app": "x"},
		Publish:     []docker.PortBinding{{HostIP: "127.0.0.1", HostPort: 10001, ContainerPort: 3000}, {HostIP: "127.0.0.1", HostPort: 10002, ContainerPort: 53, Proto: "udp"}},
		Restart:     "unless-stopped",
		StopTimeout: &stop, StopSignal: "SIGINT",
		Memory: 512 << 20, MemorySwap: 512 << 20, NanoCPUs: 1_500_000_000, PidsLimit: &zero,
		CapDrop: []string{"ALL"}, CapAdd: []string{"NET_BIND_SERVICE"}, SecurityOpt: []string{"no-new-privileges:true"},
		Init: true, ReadOnly: true, Tmpfs: map[string]string{"/tmp": "rw,nosuid,size=64m"},
		Mounts:  []docker.Mount{{Source: mount, Target: "/data"}, {Type: "volume", Source: "v", Target: "/v", ReadOnly: true}},
		Ulimits: []docker.Ulimit{{Name: "nofile", Soft: 65536, Hard: 65536}},
		LogType: "local", LogOpts: map[string]string{"max-size": "10m", "max-file": "3"},
		Healthcheck: &docker.Healthcheck{Test: []string{"CMD-SHELL", "true"}, Interval: 10 * time.Second, Timeout: 3 * time.Second, StartPeriod: 15 * time.Second, Retries: 3},
		Network:     "bridge", Aliases: []string{"web"},
		ExtraHosts: []string{"host.docker.internal:host-gateway"},
	})
	if err != nil {
		t.Fatal(err)
	}
	// the volume mount of the fake's "v" is irrelevant: only the request body matters here
	body := createBody(t, srv)
	get := func(path ...string) any {
		var cur any = body
		for _, p := range path {
			m, ok := cur.(map[string]any)
			if !ok {
				t.Fatalf("path %v: %v is not an object", path, cur)
			}
			cur = m[p]
		}
		return cur
	}
	// StopTimeout is a Config field, not a HostConfig one
	if get("StopTimeout") != float64(30) || get("HostConfig", "StopTimeout") != nil || get("StopSignal") != "SIGINT" {
		t.Fatalf("StopTimeout placement: %v", body)
	}
	// ExposedPorts matches PortBindings, udp is kept distinct
	exposed, _ := get("ExposedPorts").(map[string]any)
	bindings, _ := get("HostConfig", "PortBindings").(map[string]any)
	if len(exposed) != 2 || len(bindings) != 2 {
		t.Fatalf("exposed=%v bindings=%v", exposed, bindings)
	}
	for k := range bindings {
		if _, ok := exposed[k]; !ok {
			t.Fatalf("binding %s not exposed", k)
		}
	}
	b := bindings["3000/tcp"].([]any)[0].(map[string]any)
	if b["HostIp"] != "127.0.0.1" || b["HostPort"] != "10001" || bindings["53/udp"] == nil {
		t.Fatalf("bindings = %v", bindings)
	}
	// a PidsLimit of 0 is sent (0 = unlimited is meaningful), absence is not
	if v, ok := get("HostConfig").(map[string]any)["PidsLimit"]; !ok || v != float64(0) {
		t.Fatalf("PidsLimit missing: %v", get("HostConfig"))
	}
	if get("HostConfig", "Memory") != float64(512<<20) || get("HostConfig", "MemorySwap") != float64(512<<20) || get("HostConfig", "NanoCpus") != float64(1_500_000_000) {
		t.Fatalf("limits: %v", get("HostConfig"))
	}
	if get("HostConfig", "RestartPolicy").(map[string]any)["Name"] != "unless-stopped" || get("HostConfig", "Init") != true || get("HostConfig", "ReadonlyRootfs") != true {
		t.Fatalf("hostconfig: %v", get("HostConfig"))
	}
	if get("HostConfig", "NetworkMode") != "bridge" || get("NetworkingConfig", "EndpointsConfig", "bridge", "Aliases").([]any)[0] != "web" {
		t.Fatalf("network: %v", body)
	}
	if lc := get("HostConfig", "LogConfig").(map[string]any); lc["Type"] != "local" || lc["Config"].(map[string]any)["max-size"] != "10m" {
		t.Fatalf("log config = %v", lc)
	}
	// healthcheck durations are nanoseconds
	if hc := get("Healthcheck").(map[string]any); hc["Interval"] != float64(10*time.Second) || hc["Timeout"] != float64(3*time.Second) ||
		hc["StartPeriod"] != float64(15*time.Second) || hc["Retries"] != float64(3) {
		t.Fatalf("healthcheck = %v", hc)
	}
	// a bind mount must never create its source on the host
	ms := get("HostConfig", "Mounts").([]any)
	bind := ms[0].(map[string]any)
	if bind["Type"] != "bind" || bind["BindOptions"].(map[string]any)["CreateMountpoint"] != false || bind["Source"] != mount {
		t.Fatalf("bind mount = %v", bind)
	}
	if vol := ms[1].(map[string]any); vol["Type"] != "volume" || vol["ReadOnly"] != true || vol["BindOptions"] != nil {
		t.Fatalf("volume mount = %v", vol)
	}
}

func TestContainerSpecOmitsUnsetLimits(t *testing.T) {
	srv := dockertest.New(t)
	srv.AddImage("app:1", dockertest.ImageSpec{})
	if _, err := srv.Client().CreateContainer(context.Background(), docker.ContainerSpec{Name: "bare", Image: "app:1"}); err != nil {
		t.Fatal(err)
	}
	hc := createBody(t, srv)["HostConfig"].(map[string]any)
	for _, k := range []string{"Memory", "MemorySwap", "NanoCpus", "PidsLimit", "CapDrop", "CapAdd", "PortBindings", "Mounts", "Init", "RestartPolicy", "NetworkMode", "Devices", "ShmSize"} {
		if _, ok := hc[k]; ok {
			t.Errorf("unset %s was sent: %v", k, hc[k])
		}
	}
	if _, ok := createBody(t, srv)["ExposedPorts"]; ok {
		t.Error("ExposedPorts sent without publish")
	}
}

// An emulator gets /dev/kvm at the same path, read-write, and a bigger /dev/shm.
func TestContainerSpecDevicesAndShm(t *testing.T) {
	srv := dockertest.New(t)
	srv.AddImage("app:1", dockertest.ImageSpec{})
	if _, err := srv.Client().CreateContainer(context.Background(), docker.ContainerSpec{Name: "emu", Image: "app:1",
		Devices: []string{"/dev/kvm"}, ShmSize: 1 << 30, GroupAdd: []string{"992"}}); err != nil {
		t.Fatal(err)
	}
	hc := createBody(t, srv)["HostConfig"].(map[string]any)
	ds, _ := hc["Devices"].([]any)
	if len(ds) != 1 {
		t.Fatalf("Devices = %v", hc["Devices"])
	}
	d := ds[0].(map[string]any)
	if d["PathOnHost"] != "/dev/kvm" || d["PathInContainer"] != "/dev/kvm" || d["CgroupPermissions"] != "rwm" {
		t.Errorf("device = %v", d)
	}
	if hc["ShmSize"] != float64(1<<30) {
		t.Errorf("ShmSize = %v", hc["ShmSize"])
	}
	if g, _ := hc["GroupAdd"].([]any); len(g) != 1 || g[0] != "992" {
		t.Errorf("GroupAdd = %v", hc["GroupAdd"])
	}
}

func TestBindMountSourceMustExist(t *testing.T) {
	srv := dockertest.New(t)
	srv.AddImage("app:1", dockertest.ImageSpec{})
	missing := t.TempDir() + "/nope"
	_, err := srv.Client().CreateContainer(context.Background(), docker.ContainerSpec{Name: "m", Image: "app:1",
		Mounts: []docker.Mount{{Source: missing, Target: "/data"}}})
	if err == nil || !strings.Contains(err.Error(), "does not exist") {
		t.Fatalf("err = %v", err)
	}
	if _, err := os.Stat(missing); err == nil {
		t.Fatal("the source was created")
	}
}

func TestCreateWarningsAreReturned(t *testing.T) {
	srv := dockertest.New(t)
	srv.AddImage("app:1", dockertest.ImageSpec{})
	srv.CreateWarnings = []string{"Your kernel does not support swap limit capabilities or the cgroup is not mounted."}
	c, err := srv.Client().CreateContainer(context.Background(), docker.ContainerSpec{Name: "w", Image: "app:1"})
	if err != nil || len(c.Warnings) != 1 || !strings.Contains(c.Warnings[0], "swap limit") {
		t.Fatalf("warnings = %+v %v", c, err)
	}
}

func TestExecOnStoppedContainerAndCancel(t *testing.T) {
	srv := dockertest.New(t)
	srv.AddImage("app:1", dockertest.ImageSpec{})
	dk := srv.Client()
	ctx := context.Background()
	c, _ := dk.CreateContainer(ctx, docker.ContainerSpec{Name: "e", Image: "app:1", Cmd: []string{"sleep", "99"}})
	if _, err := dk.Exec(ctx, c.ID, docker.ExecSpec{Cmd: []string{"echo", "x"}}, nil, nil); !docker.IsConflict(err) {
		t.Fatalf("exec on a created container err = %v", err)
	}
	if _, err := dk.Exec(ctx, c.ID, docker.ExecSpec{}, nil, nil); err == nil {
		t.Fatal("exec without a command must fail")
	}
	if err := dk.StartContainer(ctx, c.ID); err != nil {
		t.Fatal(err)
	}
	// A command that never ends: cancelling must make Exec return the context error and look the
	// process up by PID to kill it (the fake's PIDs are not real processes).
	cctx, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	res, err := dk.Exec(cctx, c.ID, docker.ExecSpec{Cmd: []string{"sleep", "77"}}, nil, nil)
	if err == nil || cctx.Err() == nil || time.Since(start) > 5*time.Second {
		t.Fatalf("Exec after deadline: %+v %v (%v)", res, err, time.Since(start))
	}
	if res.Pid <= 0 {
		t.Fatalf("no PID looked up for the kill: %+v", res)
	}
	if n := len(srv.CallsTo("GET /exec/")); n == 0 {
		t.Fatal("the exec was never inspected for its PID")
	}
}

func TestEventsReplayAndFilter(t *testing.T) {
	srv := dockertest.New(t)
	srv.AddImage("app:1", dockertest.ImageSpec{})
	dk := srv.Client()
	ctx := context.Background()
	c, _ := dk.CreateContainer(ctx, docker.ContainerSpec{Name: "ev", Image: "app:1", Cmd: []string{"sleep", "9"}, Labels: map[string]string{"brpanel.app": "x"}})
	_ = dk.StartContainer(ctx, c.ID)
	_, _ = dk.CreateContainer(ctx, docker.ContainerSpec{Name: "other", Image: "app:1", Labels: map[string]string{"x": "y"}})

	ectx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	var got []docker.Event
	err := dk.Events(ectx, docker.EventFilter{Types: []string{"container"}, Actions: []string{"start", "create"}, Labels: []string{"brpanel.app"},
		Since: time.Now().Add(-time.Minute)}, func(e docker.Event) {
		got = append(got, e)
		if len(got) == 2 {
			cancel()
		}
	})
	if err != nil {
		t.Fatalf("Events: %v", err)
	}
	if len(got) != 2 || got[0].Action != "create" || got[1].Action != "start" || got[0].Actor.Attributes["name"] != "ev" || got[0].At().IsZero() {
		t.Fatalf("events = %+v", got)
	}
}

func TestEventsReportsALostConnection(t *testing.T) {
	srv := dockertest.New(t)
	dk := srv.Client()
	srv.FailNext("GET /events", 500, "daemon exploded")
	if err := dk.Events(context.Background(), docker.EventFilter{}, func(docker.Event) {}); err == nil || !strings.Contains(err.Error(), "daemon exploded") {
		t.Fatalf("err = %v", err)
	}
}

func TestEnsureNetworkRaceIsIdempotent(t *testing.T) {
	srv := dockertest.New(t)
	dk := srv.Client()
	ctx := context.Background()
	// Concurrent creators: the ones that lose the create race get 409 and must inspect instead.
	var wg sync.WaitGroup
	ids := make([]string, 8)
	for i := range ids {
		wg.Add(1)
		go func() {
			defer wg.Done()
			n, err := dk.EnsureNetwork(ctx, docker.NetworkSpec{Name: "brpanel-app-x"})
			if err != nil {
				t.Error(err)
			}
			ids[i] = n.ID
		}()
	}
	wg.Wait()
	for _, id := range ids {
		if id == "" || id != ids[0] {
			t.Fatalf("ids differ: %v", ids)
		}
	}
	var n docker.NetworkInfo
	var err error
	// a pinned subnet is kept and the gateway is the first address
	n, err = dk.EnsureNetwork(ctx, docker.NetworkSpec{Name: "brpanel-hostdb-pg", Subnet: "10.250.0.0/29", Labels: map[string]string{"brpanel.managed": "1"}})
	if err != nil || n.Gateway() != "10.250.0.1" || n.Labels["brpanel.managed"] != "1" {
		t.Fatalf("pinned network: %+v %v", n, err)
	}
}
