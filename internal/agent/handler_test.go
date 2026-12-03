package agent

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/viniciusdev772/br_panel/internal/node"
	"github.com/viniciusdev772/br_panel/internal/sysinfo"
	"github.com/viniciusdev772/br_panel/internal/systemd"
)

// recorder is node.Local for files (in a temp folder) and a fake for systemctl.
type recorder struct {
	node.Local
	mu    sync.Mutex
	calls []string
}

func (r *recorder) Systemctl(_ context.Context, log io.Writer, args ...string) error {
	r.mu.Lock()
	r.calls = append(r.calls, strings.Join(args, " "))
	r.mu.Unlock()
	io.WriteString(log, "ok\n")
	return nil
}
func (r *recorder) Ctl(args ...string) (string, error) {
	if args[0] == "stop" {
		return "falhou de propósito", errors.New("exit status 1")
	}
	return "", nil
}
func (r *recorder) UnitsState([]string) string             { return "active" }
func (r *recorder) UnitsInfo([]string) systemd.ServiceInfo { return systemd.ServiceInfo{PID: 42} }
func (r *recorder) Journal(u []string, n int) string       { return strings.Join(u, ",") }
func (r *recorder) Host(dir string) sysinfo.HostStats      { return sysinfo.HostStats{CPUs: 8} }

// pipeRemote serves the handler on an in-memory listener and returns the panel-side Remote.
func pipeRemote(t *testing.T, h http.Handler) *node.Remote {
	t.Helper()
	l := newMemListener()
	srv := &http.Server{Handler: h}
	go srv.Serve(l)
	t.Cleanup(func() { srv.Close() })
	return node.NewRemote("srv2", func(ctx context.Context) (net.Conn, error) { return l.dial() })
}

func TestRemoteThroughHandler(t *testing.T) {
	root := t.TempDir()
	units := filepath.Join(t.TempDir(), "units")
	rec := &recorder{}
	r := pipeRemote(t, Handler(rec, Policy{Roots: []string{root, units}, Hello: node.Hello{Name: "srv2", Version: "v1"}}))

	if h, err := r.Hello(context.Background()); err != nil || h.Name != "srv2" {
		t.Fatalf("hello: %+v %v", h, err)
	}

	// Files inside the roots work, with the permission asked for and fs.ErrNotExist preserved.
	env := filepath.Join(root, "env", "web.env")
	if err := r.WriteFile(env, []byte("PORT=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(env); err != nil || st.Mode().Perm() != 0o600 || !r.Exists(env) {
		t.Fatalf("arquivo remoto: %v %v", st, err)
	}
	if err := r.Remove(env); err != nil {
		t.Fatal(err)
	}
	if err := r.Remove(env); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("remover de novo: %v", err)
	}

	// systemctl on BR Panel units passes, with the output echoed to the log.
	var log strings.Builder
	if err := r.Systemctl(context.Background(), &log, "restart", "brpanelr1-web.service"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(log.String(), "servidor srv2") || !strings.Contains(log.String(), "ok") {
		t.Fatalf("log: %q", log.String())
	}
	if out, err := r.Ctl("stop", "brpanel-web.service"); err == nil || out != "falhou de propósito" {
		t.Fatalf("falha do ctl deve voltar: %q %v", out, err)
	}
	if r.UnitsState([]string{"brpanel-web.service"}) != "active" || r.UnitsInfo([]string{"brpaneldb-pg.service"}).PID != 42 {
		t.Fatal("estado/info")
	}
	if r.Host("/").CPUs != 8 {
		t.Fatal("host")
	}
}

func TestPolicyRefuses(t *testing.T) {
	root := t.TempDir()
	rec := &recorder{}
	r := pipeRemote(t, Handler(rec, Policy{Roots: []string{root}}))
	ctx := context.Background()

	for _, p := range []string{"/etc/passwd", root, root + "/../etc/x", "relativo/x", "/root/.ssh/authorized_keys", root + "x/y"} {
		if err := r.WriteFile(p, []byte("x"), 0o644); err == nil {
			t.Errorf("escrita em %q deveria ser recusada", p)
		}
	}
	for _, args := range [][]string{
		{"restart", "sshd.service"},
		{"disable", "--now", "brpanel-web.service", "docker.service"},
		{"poweroff"},
		{"daemon-reload", "x"},
		{"enable", "brpanel-web; rm -rf /"},
		{"enable", "--now", "brpanelfwd-pg.timer"},
		{"enable", "--now", "brpanel-pg.socket"},
		{"enable", "--now", "sshd.socket"},
		{"start"},
	} {
		if err := r.Systemctl(ctx, io.Discard, args...); err == nil {
			t.Errorf("systemctl %v deveria ser recusado", args)
		}
	}
	if len(rec.calls) != 0 {
		t.Fatalf("nada recusado pode chegar ao systemctl: %v", rec.calls)
	}
	if got := r.Journal([]string{"ssh.service"}, 10); strings.Contains(got, "ssh") && !strings.Contains(got, "Sem contato") {
		t.Fatalf("journal de unit de fora: %q", got)
	}
}

func TestRemoteUnreachable(t *testing.T) {
	r := node.NewRemote("srv3", func(context.Context) (net.Conn, error) { return nil, errors.New("sem túnel") })
	if r.UnitsState([]string{"brpanel-web.service"}) != "unknown" {
		t.Fatal("servidor sem contato tem estado desconhecido, nunca parado")
	}
	if err := r.WriteFile("/x", nil, 0o600); !errors.Is(err, node.ErrUnreachable) {
		t.Fatalf("erro deveria dizer sem contato: %v", err)
	}
	if !strings.Contains(r.Journal([]string{"brpanel-web.service"}, 5), "Sem contato") {
		t.Fatal("journal sem contato")
	}
	if r.Listening(context.Background(), "", 80, time.Millisecond) {
		t.Fatal("listening sem contato")
	}
}

// The systemd unit folder is shared with the rest of the machine: the agent only writes the panel's
// own unit files there, never another service's unit or drop-in.
func TestPolicyUnitFolderOnlyPanelUnits(t *testing.T) {
	units := filepath.Join(t.TempDir(), "etc", "systemd", "system")
	data := t.TempDir()
	p := Policy{Roots: []string{data, units}}
	for path, want := range map[string]bool{
		filepath.Join(units, "brpanel-web.service"):                    true,
		filepath.Join(units, "brpanelr2-web.service"):                  true,
		filepath.Join(units, "brpaneldb-pg.service"):                   true,
		filepath.Join(units, "brpanelfwd-pg.socket"):                   true,
		filepath.Join(units, "brpanelfwd-pg.service"):                  true,
		filepath.Join(units, "brpanel-pg.socket"):                      false, // only the forward has a socket
		filepath.Join(units, "brpaneldb-pg.socket"):                    false,
		filepath.Join(units, "brpanelfwd-pg.socket.d", "x.conf"):       false,
		filepath.Join(units, "brpanelfwd-.socket"):                     false,
		filepath.Join(units, "ssh.service"):                            false,
		filepath.Join(units, "ssh.service.d", "override.conf"):         false,
		filepath.Join(units, "brpanel-web.service.d", "override.conf"): false,
		filepath.Join(units, "brpanel-web.timer"):                      false,
		filepath.Join(units, "multi-user.target.wants", "x.service"):   false,
		filepath.Join(data, "env", "web.env"):                          true,
		filepath.Join(data, "apps", "web", "src", "x"):                 true,
	} {
		if got := p.pathOK(path); got != want {
			t.Errorf("pathOK(%s) = %v, quer %v", path, got, want)
		}
	}
}
