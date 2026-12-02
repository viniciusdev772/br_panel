package docker_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/viniciusdev772/br_panel/internal/docker"
	"github.com/viniciusdev772/br_panel/internal/docker/dockertest"
)

func write(t *testing.T, root, rel, content string) {
	t.Helper()
	p := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestCgroupDirV2(t *testing.T) {
	proc, cg := t.TempDir(), t.TempDir()
	id := "ab12cd34ef56"
	write(t, proc, "4242/cgroup", "0::/system.slice/docker-"+id+".scope\n")
	dir := "system.slice/docker-" + id + ".scope"
	write(t, cg, dir+"/cpu.stat", "usage_usec 123456\nuser_usec 100\nsystem_usec 23\n")
	write(t, cg, dir+"/memory.current", "10485760\n")
	write(t, cg, dir+"/memory.stat", "anon 100\nfile 5000\ninactive_file 1048576\n")

	g, err := docker.CgroupDir(proc, cg, 4242)
	if err != nil {
		t.Fatal(err)
	}
	if g.Version != 2 || g.Dir != filepath.Join(cg, dir) {
		t.Fatalf("cgroup = %+v", g)
	}
	cpu, mem, err := g.Read()
	if err != nil || cpu != 123456 || mem != 10485760-1048576 {
		t.Fatalf("Read = %d %d %v", cpu, mem, err)
	}
}

func TestCgroupDirV1(t *testing.T) {
	proc, cg := t.TempDir(), t.TempDir()
	// A cgroup v1 host that also exposes the unified "0::" line (systemd's name=systemd hierarchy
	// shows up as 1:name=systemd:...): the controller lines must win.
	write(t, proc, "77/cgroup", "12:memory:/docker/abc\n11:cpu,cpuacct:/docker/abc\n1:name=systemd:/docker/abc\n0::/docker/abc\n")
	write(t, cg, "cpu,cpuacct/docker/abc/cpuacct.usage", "5000000000\n")
	write(t, cg, "memory/docker/abc/memory.usage_in_bytes", "8000000\n")
	write(t, cg, "memory/docker/abc/memory.stat", "cache 9000\ntotal_inactive_file 1000000\n")

	g, err := docker.CgroupDir(proc, cg, 77)
	if err != nil {
		t.Fatal(err)
	}
	if g.Version != 1 || g.MemDir != filepath.Join(cg, "memory/docker/abc") || g.CPUDir != filepath.Join(cg, "cpu,cpuacct/docker/abc") {
		t.Fatalf("cgroup = %+v", g)
	}
	cpu, mem, err := g.Read()
	if err != nil || cpu != 5_000_000 || mem != 7_000_000 {
		t.Fatalf("Read = %d %d %v", cpu, mem, err)
	}
}

func TestCgroupDirV1CpuacctMountName(t *testing.T) {
	proc, cg := t.TempDir(), t.TempDir()
	write(t, proc, "9/cgroup", "5:memory:/docker/x\n4:cpuacct,cpu:/docker/x\n")
	write(t, cg, "cpuacct,cpu/docker/x/cpuacct.usage", "2000\n")
	write(t, cg, "memory/docker/x/memory.usage_in_bytes", "100\n")
	g, err := docker.CgroupDir(proc, cg, 9)
	if err != nil {
		t.Fatal(err)
	}
	if cpu, mem, err := g.Read(); err != nil || cpu != 2 || mem != 100 {
		t.Fatalf("Read = %d %d %v", cpu, mem, err)
	}
}

func TestCgroupDirErrors(t *testing.T) {
	proc, cg := t.TempDir(), t.TempDir()
	if _, err := docker.CgroupDir(proc, cg, 0); !errors.Is(err, docker.ErrNoCgroup) {
		t.Fatalf("pid 0 err = %v", err)
	}
	if _, err := docker.CgroupDir(proc, cg, 31337); !errors.Is(err, docker.ErrNoCgroup) {
		t.Fatalf("missing process err = %v", err)
	}
	write(t, proc, "5/cgroup", "0::/\n") // the root cgroup: not a container
	if _, err := docker.CgroupDir(proc, cg, 5); !errors.Is(err, docker.ErrNoCgroup) {
		t.Fatalf("root cgroup err = %v", err)
	}
	write(t, proc, "6/cgroup", "garbage\n\n::\n")
	if _, err := docker.CgroupDir(proc, cg, 6); !errors.Is(err, docker.ErrNoCgroup) {
		t.Fatalf("garbage err = %v", err)
	}
	// files gone (container removed after the PID was read): Read fails, the sampler re-resolves
	write(t, proc, "7/cgroup", "0::/gone\n")
	g, err := docker.CgroupDir(proc, cg, 7)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := g.Read(); err == nil {
		t.Fatal("Read of a missing cgroup must fail")
	}
}

func TestStatsWorkingSet(t *testing.T) {
	srv := dockertest.New(t)
	srv.AddImage("app:1", dockertest.ImageSpec{})
	dk := srv.Client()
	ctx := context.Background()
	c, _ := dk.CreateContainer(ctx, docker.ContainerSpec{Name: "st", Image: "app:1", Memory: 256 << 20, MemorySwap: 256 << 20, Cmd: []string{"sleep", "9"}})
	_ = dk.StartContainer(ctx, c.ID)
	st, err := dk.Stats(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	// the fake reports usage 10 MiB with 2 MiB of inactive file cache
	if st.MemUsage != 8<<20 || st.MemLimit != 256<<20 || st.PIDs != 3 || st.NetRx != 100 || st.NetTx != 200 || st.CPUMicros() == 0 {
		t.Fatalf("stats = %+v", st)
	}
	q := srv.CallsTo("GET /containers/")
	last := q[len(q)-1]
	if last.Query.Get("stream") != "false" || last.Query.Get("one-shot") != "true" {
		t.Fatalf("stats query = %v", last.Query)
	}
}
