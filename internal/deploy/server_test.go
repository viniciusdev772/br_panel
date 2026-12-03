package deploy

import (
	"context"
	"fmt"
	"io"
	"io/fs"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/viniciusdev772/br_panel/internal/node"
	"github.com/viniciusdev772/br_panel/internal/sysinfo"
	"github.com/viniciusdev772/br_panel/internal/systemd"
)

// fakeServer is a Node that only records what it is asked: it shows that the systemd runtime acts
// on the app's server and never on the panel's own machine directly (docs/adr/0010).
type fakeServer struct {
	mu    sync.Mutex
	calls []string
	files map[string]string
}

func (f *fakeServer) log(s string) {
	f.mu.Lock()
	f.calls = append(f.calls, s)
	f.mu.Unlock()
}

func (f *fakeServer) Name() string { return "srv2" }
func (f *fakeServer) Systemctl(_ context.Context, _ io.Writer, args ...string) error {
	f.log("systemctl " + strings.Join(args, " "))
	return nil
}
func (f *fakeServer) Ctl(args ...string) (string, error) {
	f.log("ctl " + strings.Join(args, " "))
	return "", nil
}
func (f *fakeServer) UnitsState([]string) string             { return "active" }
func (f *fakeServer) UnitsInfo([]string) systemd.ServiceInfo { return systemd.ServiceInfo{} }
func (f *fakeServer) Journal(units []string, n int) string {
	return fmt.Sprintf("journal %v %d", units, n)
}
func (f *fakeServer) Host(string) sysinfo.HostStats { return sysinfo.HostStats{} }
func (f *fakeServer) Listening(_ context.Context, host string, port int, _ time.Duration) bool {
	f.log(fmt.Sprintf("listening %s:%d", host, port))
	return true
}
func (f *fakeServer) MkdirAll(p, owner string) error { f.log("mkdir " + p + " " + owner); return nil }
func (f *fakeServer) RemoveAll(p string) error       { f.log("removeall " + p); return nil }
func (f *fakeServer) EnsureUser(n string) error      { f.log("user " + n); return nil }
func (f *fakeServer) Exec(_ context.Context, c node.Cmd, _ io.Writer) error {
	f.log("exec " + c.Name + " " + strings.Join(c.Args, " "))
	return nil
}
func (f *fakeServer) Project(string, string) (node.ProjectInfo, error) {
	return node.ProjectInfo{}, nil
}
func (f *fakeServer) WireGuard(context.Context, node.WGConfig) (string, error) {
	return "", nil
}
func (f *fakeServer) WriteFile(p string, b []byte, _ fs.FileMode) error {
	f.mu.Lock()
	f.files[p] = string(b)
	f.mu.Unlock()
	return nil
}
func (f *fakeServer) Remove(p string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.files[p]; !ok {
		return fs.ErrNotExist
	}
	delete(f.files, p)
	return nil
}
func (f *fakeServer) Exists(p string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	_, ok := f.files[p]
	return ok
}

var _ node.Node = (*fakeServer)(nil)

func TestSystemdRuntimeGoesThroughTheAppServer(t *testing.T) {
	d, st := mountDeployer(t)
	srv := &fakeServer{files: map[string]string{}}
	d.Server = srv
	a, _ := st.Get("web")
	a.Replicas = 2

	mounts, err := d.prepareMounts(context.Background(), a)
	if err != nil {
		t.Fatal(err)
	}
	for k := 0; k < a.Replicas; k++ {
		if err := d.writeInstance(a, k, mounts); err != nil {
			t.Fatal(err)
		}
	}
	unit := d.unitFile("web", 1)
	if !strings.Contains(srv.files[unit], "ExecStart=") || !strings.Contains(srv.files[d.Paths.EnvFileN("web", 1)], `PORT="3002"`) {
		t.Fatalf("unit e env da instância 1 deveriam ir para o servidor da app: %v", srv.files)
	}

	be := d.backendFor(a)
	if !be.published(a) || be.state(a) != "active" {
		t.Fatal("published/state deveriam ler o servidor da app")
	}
	if got := be.logs(context.Background(), a, 50); !strings.Contains(got, "brpanel-web") {
		t.Fatalf("logs: %q", got)
	}
	if err := d.restartInstances(context.Background(), a, io.Discard); err != nil {
		t.Fatal(err)
	}
	if err := be.remove(context.Background(), a, io.Discard); err != nil {
		t.Fatal(err)
	}
	if len(srv.files) != 0 {
		t.Fatalf("remove deveria apagar units e envs no servidor: %v", srv.files)
	}
	joined := strings.Join(srv.calls, "\n")
	for _, want := range []string{"systemctl restart brpanel-web.service", "systemctl restart brpanelr1-web.service", "ctl disable --now brpanel-web.service brpanelr1-web.service", "ctl daemon-reload"} {
		if !strings.Contains(joined, want) {
			t.Errorf("faltou %q em:\n%s", want, joined)
		}
	}
}
