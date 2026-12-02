package docker_test

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/viniciusdev772/br_panel/internal/docker"
	"github.com/viniciusdev772/br_panel/internal/docker/dockertest"
)

// runContract is the one scenario every docker.Client method goes through. TestContractFake runs it
// against dockertest.Server and TestContractReal against a real daemon (skipped without one), so
// any behaviour the fake invents is caught as soon as it differs from Docker.
func runContract(t *testing.T, dk *docker.Client, image string, fake *dockertest.Server) {
	ctx := context.Background()
	labels := dockertest.Labels(t)
	name := dockertest.Unique("brptest")
	netName := dockertest.Unique("brptest-net")

	// --- daemon information ---
	pi, err := dk.Ping(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if pi.API == "" || pi.DaemonAPI == "" || pi.OSType != "linux" {
		t.Fatalf("ping: %+v", pi)
	}
	if v, err := dk.Version(ctx); err != nil || v.Version == "" || v.APIVersion == "" {
		t.Fatalf("version: %+v %v", v, err)
	}
	info, err := dk.Info(ctx)
	if err != nil || info.ServerVersion == "" || info.DockerRootDir == "" || info.NCPU == 0 {
		t.Fatalf("info: %+v %v", info, err)
	}

	// --- images ---
	if ok, err := dk.ImageExists(ctx, image); err != nil || !ok {
		t.Fatalf("ImageExists(%s) = %v, %v", image, ok, err)
	}
	if ok, err := dk.ImageExists(ctx, "brpanel-test/does-not-exist:1"); err != nil || ok {
		t.Fatalf("ImageExists(missing) = %v, %v", ok, err)
	}
	ii, err := dk.InspectImage(ctx, image)
	if err != nil || ii.ID == "" || len(ii.RepoTags) == 0 {
		t.Fatalf("InspectImage: %+v %v", ii, err)
	}
	if _, err := dk.InspectImage(ctx, "brpanel-test/does-not-exist:1"); !docker.IsNotFound(err) {
		t.Fatalf("InspectImage(missing) err = %v", err)
	}
	repo := "brpanel-test/" + dockertest.Unique("img")
	if err := dk.TagImage(ctx, image, repo, "r1"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = dk.RemoveImage(context.Background(), repo+":r1", true) })
	list, err := dk.ListImages(ctx, map[string][]string{"reference": {repo + ":*"}})
	if err != nil || len(list) != 1 {
		t.Fatalf("ListImages: %v %v", list, err)
	}
	if got, err := dk.InspectImage(ctx, repo+":r1"); err != nil || got.ID != ii.ID {
		t.Fatalf("tagged image differs: %v %v", got.ID, err)
	}
	del, err := dk.RemoveImage(ctx, repo+":r1", false)
	if err != nil || len(del) == 0 || del[0].Untagged == "" {
		t.Fatalf("RemoveImage: %+v %v", del, err)
	}
	if _, err := dk.InspectImage(ctx, ii.ID); err != nil {
		t.Fatalf("removing a tag removed the image: %v", err)
	}

	// --- networks and volumes ---
	n1, err := dk.EnsureNetwork(ctx, docker.NetworkSpec{Name: netName, Labels: labels})
	if err != nil || n1.ID == "" || n1.Gateway() == "" {
		t.Fatalf("EnsureNetwork: %+v %v", n1, err)
	}
	n1b, err := dk.EnsureNetwork(ctx, docker.NetworkSpec{Name: netName, Labels: labels})
	if err != nil || n1b.ID != n1.ID {
		t.Fatalf("EnsureNetwork is not idempotent: %v vs %v (%v)", n1b.ID, n1.ID, err)
	}
	net2Name := dockertest.Unique("brptest-net")
	n2, err := dk.EnsureNetwork(ctx, docker.NetworkSpec{Name: net2Name, Labels: labels})
	if err != nil {
		t.Fatal(err)
	}
	nets, err := dk.ListNetworks(ctx, map[string][]string{"label": {dockertest.Label(t)}})
	if err != nil || len(nets) != 2 {
		t.Fatalf("ListNetworks: %d %v", len(nets), err)
	}
	if _, err := dk.InspectNetwork(ctx, "brptest-missing-net"); !docker.IsNotFound(err) {
		t.Fatalf("InspectNetwork(missing) err = %v", err)
	}

	volName := dockertest.Unique("brptest-vol")
	if v, err := dk.CreateVolume(ctx, volName, labels); err != nil || v.Name != volName {
		t.Fatalf("CreateVolume: %+v %v", v, err)
	}
	if v, err := dk.InspectVolume(ctx, volName); err != nil || v.Labels["brpanel.test"] != t.Name() {
		t.Fatalf("InspectVolume: %+v %v", v, err)
	}
	if vs, err := dk.ListVolumes(ctx, map[string][]string{"label": {dockertest.Label(t)}}); err != nil || len(vs) != 1 {
		t.Fatalf("ListVolumes: %v %v", vs, err)
	}
	if err := dk.RemoveVolume(ctx, volName, false); err != nil {
		t.Fatal(err)
	}
	if _, err := dk.InspectVolume(ctx, volName); !docker.IsNotFound(err) {
		t.Fatalf("volume still there: %v", err)
	}

	// --- events (subscribe before anything happens) ---
	evCtx, stopEvents := context.WithCancel(ctx)
	var evMu sync.Mutex
	seen := map[string]bool{}
	evDone := make(chan error, 1)
	go func() {
		evDone <- dk.Events(evCtx, docker.EventFilter{Types: []string{"container"}, Labels: []string{dockertest.Label(t)}},
			func(e docker.Event) {
				evMu.Lock()
				seen[e.Action] = true
				evMu.Unlock()
			})
	}()
	time.Sleep(300 * time.Millisecond) // the stream is established before the container exists

	// --- container lifecycle ---
	hostPort := dockertest.FreePort(t)
	pids := int64(256)
	stop := 1
	spec := docker.ContainerSpec{
		Name: name, Image: image, Labels: labels,
		Cmd: []string{"sh", "-c", "echo out1; echo err1 1>&2; sleep 300"},
		Env: []string{"FOO=bar"}, StopTimeout: &stop,
		Publish: []docker.PortBinding{{HostIP: "127.0.0.1", HostPort: hostPort, ContainerPort: 8080}},
		Restart: "no", Memory: 64 << 20, MemorySwap: 64 << 20, NanoCPUs: 500_000_000, PidsLimit: &pids,
		CapDrop: []string{"ALL"}, SecurityOpt: []string{"no-new-privileges:true"}, Init: true,
		Network: netName, Aliases: []string{"svc"},
		LogType: "local", LogOpts: map[string]string{"max-size": "1m", "max-file": "2"},
		Ulimits: []docker.Ulimit{{Name: "nofile", Soft: 4096, Hard: 4096}},
	}
	cr, err := dk.CreateContainer(ctx, spec)
	if err != nil || cr.ID == "" {
		t.Fatalf("CreateContainer: %+v %v", cr, err)
	}
	if _, err := dk.CreateContainer(ctx, spec); !docker.IsConflict(err) {
		t.Fatalf("duplicate name err = %v", err)
	}
	missing := spec
	missing.Name, missing.Image = dockertest.Unique("brptest"), "brpanel-test/does-not-exist:1"
	if _, err := dk.CreateContainer(ctx, missing); !errors.Is(err, docker.ErrNoImage) {
		t.Fatalf("missing image err = %v", err)
	}
	ci, err := dk.InspectContainer(ctx, cr.ID)
	if err != nil {
		t.Fatal(err)
	}
	if ci.ContainerName() != name || ci.State.Status != "created" || ci.State.Running || ci.Config.Labels["brpanel.test"] != t.Name() {
		t.Fatalf("created container: %+v", ci)
	}
	if err := dk.StartContainer(ctx, cr.ID); err != nil {
		t.Fatal(err)
	}
	if err := dk.StartContainer(ctx, cr.ID); err != nil { // 304
		t.Fatalf("second start: %v", err)
	}
	ci, err = dk.InspectContainer(ctx, name) // by name
	if err != nil {
		t.Fatal(err)
	}
	if !ci.State.Running || ci.State.Pid <= 0 || ci.State.Started().IsZero() {
		t.Fatalf("running container: %+v", ci.State)
	}
	if ci.IP(netName) == "" || ci.HostConfig.Memory != 64<<20 || ci.HostConfig.RestartPolicy.Name != "no" {
		t.Fatalf("container config: ip=%q mem=%d", ci.IP(netName), ci.HostConfig.Memory)
	}
	if pb := ci.HostConfig.PortBindings["8080/tcp"]; len(pb) != 1 || pb[0].HostIP != "127.0.0.1" || pb[0].HostPort == "" {
		t.Fatalf("port bindings: %+v", ci.HostConfig.PortBindings)
	}
	hasAlias := false
	for _, a := range ci.NetworkSettings.Networks[netName].Aliases {
		hasAlias = hasAlias || a == "svc"
	}
	if !hasAlias {
		t.Fatalf("alias svc missing: %+v", ci.NetworkSettings.Networks[netName])
	}

	running, err := dk.ListContainers(ctx, docker.ListOpts{Filters: map[string][]string{"label": {dockertest.Label(t)}}})
	if err != nil || len(running) != 1 || running[0].Name() != name || running[0].State != "running" {
		t.Fatalf("ListContainers: %+v %v", running, err)
	}

	// logs: stdout and stderr, tail, timestamps
	var lines []docker.LogLine
	for range 50 {
		lines, err = dk.Logs(ctx, cr.ID, docker.LogOpts{Timestamps: true})
		if err != nil {
			t.Fatal(err)
		}
		if len(lines) >= 2 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	got := map[string]string{}
	for _, l := range lines {
		got[l.Text] = l.Stream
		if l.Time.IsZero() {
			t.Fatalf("line without timestamp: %+v", l)
		}
	}
	if got["out1"] != "stdout" || got["err1"] != "stderr" {
		t.Fatalf("logs: %+v", lines)
	}
	if tail, err := dk.Logs(ctx, cr.ID, docker.LogOpts{Tail: 1}); err != nil || len(tail) != 1 {
		t.Fatalf("tail 1: %+v %v", tail, err)
	}
	// follow: replays the tail, then ends quietly when the context is cancelled
	fctx, fcancel := context.WithCancel(ctx)
	followed := make(chan string, 8)
	fdone := make(chan error, 1)
	go func() {
		fdone <- dk.FollowLogs(fctx, cr.ID, docker.LogOpts{Tail: 5}, func(l docker.LogLine) { followed <- l.Text })
	}()
	select {
	case <-followed:
	case <-time.After(5 * time.Second):
		t.Fatal("FollowLogs delivered nothing")
	}
	fcancel()
	if err := <-fdone; err != nil {
		t.Fatalf("FollowLogs after cancel: %v", err)
	}

	if st, err := dk.Stats(ctx, cr.ID); err != nil || st.MemLimit == 0 || st.Read.IsZero() {
		t.Fatalf("Stats: %+v %v", st, err)
	}

	// exec
	var out, errb bytes.Buffer
	res, err := dk.Exec(ctx, cr.ID, docker.ExecSpec{Cmd: []string{"echo", "hi"}}, &out, &errb)
	if err != nil || res.ExitCode != 0 || out.String() != "hi\n" {
		t.Fatalf("exec echo: %+v %v out=%q", res, err, out.String())
	}
	out.Reset()
	errb.Reset()
	res, err = dk.Exec(ctx, cr.ID, docker.ExecSpec{Cmd: []string{"sh", "-c", "echo oops 1>&2; exit 3"}}, &out, &errb)
	if err != nil || res.ExitCode != 3 || errb.String() != "oops\n" || out.Len() != 0 {
		t.Fatalf("exec exit 3: %+v %v out=%q err=%q", res, err, out.String(), errb.String())
	}
	out.Reset()
	res, err = dk.Exec(ctx, cr.ID, docker.ExecSpec{Cmd: []string{"printenv", "BAR"}, Env: []string{"BAR=secret-value"}}, &out, nil)
	if err != nil || res.ExitCode != 0 || out.String() != "secret-value\n" {
		t.Fatalf("exec env: %+v %v out=%q", res, err, out.String())
	}
	out.Reset()
	res, err = dk.Exec(ctx, cr.ID, docker.ExecSpec{Cmd: []string{"cat"}, Stdin: strings.NewReader("hello stdin")}, &out, nil)
	if err != nil || res.ExitCode != 0 || out.String() != "hello stdin" {
		t.Fatalf("exec stdin: %+v %v out=%q", res, err, out.String())
	}

	// live changes
	if _, err := dk.UpdateContainer(ctx, cr.ID, docker.UpdateSpec{Memory: 128 << 20, MemorySwap: 128 << 20, Restart: "no"}); err != nil {
		t.Fatalf("UpdateContainer: %v", err)
	}
	if ci, _ = dk.InspectContainer(ctx, cr.ID); ci.HostConfig.Memory != 128<<20 {
		t.Fatalf("memory after update = %d", ci.HostConfig.Memory)
	}
	renamed := name + "-b"
	if err := dk.RenameContainer(ctx, cr.ID, renamed); err != nil {
		t.Fatal(err)
	}
	if ci, _ = dk.InspectContainer(ctx, renamed); ci.ContainerName() != renamed {
		t.Fatalf("rename: %q", ci.ContainerName())
	}

	// a second network
	if err := dk.ConnectNetwork(ctx, net2Name, cr.ID, []string{"other"}); err != nil {
		t.Fatal(err)
	}
	if err := dk.ConnectNetwork(ctx, net2Name, cr.ID, nil); err != nil { // already attached
		t.Fatalf("second connect: %v", err)
	}
	if ci, _ = dk.InspectContainer(ctx, cr.ID); ci.IP(net2Name) == "" {
		t.Fatalf("not attached to %s: %+v", net2Name, ci.NetworkSettings.Networks)
	}
	if err := dk.RemoveNetwork(ctx, net2Name); err == nil {
		t.Fatal("removing a network with an attached container must fail")
	}
	if err := dk.DisconnectNetwork(ctx, net2Name, cr.ID, false); err != nil {
		t.Fatal(err)
	}
	if err := dk.RemoveNetwork(ctx, net2Name); err != nil {
		t.Fatalf("RemoveNetwork: %v", err)
	}
	_ = n2

	// restart, kill, wait
	if err := dk.RestartContainer(ctx, cr.ID, 1); err != nil {
		t.Fatal(err)
	}
	if ci, _ = dk.InspectContainer(ctx, cr.ID); !ci.State.Running {
		t.Fatal("not running after restart")
	}
	waited := make(chan int64, 1)
	go func() {
		code, _ := dk.WaitContainer(ctx, cr.ID, "not-running")
		waited <- code
	}()
	time.Sleep(200 * time.Millisecond)
	if err := dk.KillContainer(ctx, cr.ID, "SIGKILL"); err != nil {
		t.Fatal(err)
	}
	select {
	case code := <-waited:
		if code != 137 {
			t.Fatalf("exit code after kill = %d", code)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("WaitContainer did not return after kill")
	}
	if ci, _ = dk.InspectContainer(ctx, cr.ID); ci.State.Running || ci.State.ExitCode != 137 || ci.State.Finished().IsZero() {
		t.Fatalf("killed container: %+v", ci.State)
	}
	if err := dk.KillContainer(ctx, cr.ID, ""); err == nil {
		t.Fatal("killing a stopped container must fail")
	}
	if err := dk.StopContainer(ctx, cr.ID, 1); err != nil { // 304
		t.Fatalf("stop of a stopped container: %v", err)
	}
	if err := dk.StartContainer(ctx, cr.ID); err != nil {
		t.Fatal(err)
	}
	if err := dk.StopContainer(ctx, cr.ID, 1); err != nil {
		t.Fatal(err)
	}
	if ci, _ = dk.InspectContainer(ctx, cr.ID); ci.State.Running {
		t.Fatal("still running after stop")
	}
	if err := dk.RemoveContainer(ctx, cr.ID, false, true); err != nil {
		t.Fatal(err)
	}
	if _, err := dk.InspectContainer(ctx, cr.ID); !docker.IsNotFound(err) {
		t.Fatalf("container still there: %v", err)
	}
	if err := dk.RemoveContainer(ctx, cr.ID, false, false); !docker.IsNotFound(err) {
		t.Fatalf("second remove err = %v", err)
	}

	// a short-lived container: exit code through Wait, forced removal of a running one
	short := docker.ContainerSpec{Name: dockertest.Unique("brptest"), Image: image, Labels: labels, Cmd: []string{"sh", "-c", "exit 7"}}
	sc, err := dk.CreateContainer(ctx, short)
	if err != nil {
		t.Fatal(err)
	}
	if err := dk.StartContainer(ctx, sc.ID); err != nil {
		t.Fatal(err)
	}
	if code, err := dk.WaitContainer(ctx, sc.ID, "not-running"); err != nil || code != 7 {
		t.Fatalf("Wait = %d, %v", code, err)
	}
	if err := dk.RemoveContainer(ctx, sc.ID, false, false); err != nil {
		t.Fatal(err)
	}
	long := docker.ContainerSpec{Name: dockertest.Unique("brptest"), Image: image, Labels: labels, Cmd: []string{"sleep", "300"}}
	lc, err := dk.CreateContainer(ctx, long)
	if err != nil {
		t.Fatal(err)
	}
	if err := dk.StartContainer(ctx, lc.ID); err != nil {
		t.Fatal(err)
	}
	if err := dk.RemoveContainer(ctx, lc.ID, false, false); !docker.IsConflict(err) {
		t.Fatalf("removing a running container without force err = %v", err)
	}
	if err := dk.RemoveContainer(ctx, lc.ID, true, true); err != nil {
		t.Fatal(err)
	}

	// events seen
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		evMu.Lock()
		ok := seen["start"] && seen["die"] && seen["destroy"]
		evMu.Unlock()
		if ok {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	stopEvents()
	if err := <-evDone; err != nil {
		t.Fatalf("Events: %v", err)
	}
	evMu.Lock()
	for _, want := range []string{"create", "start", "die", "destroy"} {
		if !seen[want] {
			t.Errorf("event %q not seen: %v", want, seen)
		}
	}
	evMu.Unlock()

	// disk usage
	du, err := dk.DiskUsage(ctx, true)
	if err != nil || du.ImagesSize() <= 0 {
		t.Fatalf("DiskUsage: %v %v", du.ImagesSize(), err)
	}
	if fake != nil {
		before := len(fake.CallsTo("GET /system/df"))
		if _, err := dk.DiskUsage(ctx, false); err != nil {
			t.Fatal(err)
		}
		if after := len(fake.CallsTo("GET /system/df")); after != before {
			t.Fatalf("DiskUsage not cached: %d -> %d calls", before, after)
		}
	}
}

func TestContractFake(t *testing.T) {
	srv := dockertest.New(t)
	srv.AddImage(dockertest.Alpine, dockertest.ImageSpec{Cmd: []string{"/bin/sh"}})
	runContract(t, srv.Client(), dockertest.Alpine, srv)
}

func TestContractReal(t *testing.T) {
	dk := dockertest.RequireDaemon(t)
	dockertest.RealImage(t, dk, dockertest.Alpine)
	dockertest.Cleanup(t, dk)
	runContract(t, dk, dockertest.Alpine, nil)
}
