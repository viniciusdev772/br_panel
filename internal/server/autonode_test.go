package server

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/viniciusdev772/br_panel/internal/node"
	"github.com/viniciusdev772/br_panel/internal/sysinfo"
)

// bigMem is a server that reports 64 GB free.
type bigMem struct{ node.Local }

func (bigMem) Name() string { return "srv2" }
func (bigMem) Host(string) sysinfo.HostStats {
	return sysinfo.HostStats{MemTotal: 64 << 30, MemUsed: 0}
}

func TestAppCreateWithAutoNode(t *testing.T) {
	s, h := newTestServer(t)
	c := setup(t, s, h, nil)
	set := s.settings()
	set.AppUser = "brapp"
	if err := s.applySettings(set); err != nil {
		t.Fatal(err)
	}
	addTestNode(t, s, "srv2")
	s.dep.Servers = func(name string) node.Node {
		if name == "srv2" {
			return bigMem{}
		}
		return nil
	}
	csrf := csrfOf(t, h, "/apps/new", c)
	form := func(extra url.Values) url.Values {
		f := url.Values{"csrf": {csrf}, "name": {"api"}, "repo": {"https://github.com/o/r"}, "branch": {"main"}, "start_cmd": {"node index.js"}, "node": {"auto"}}
		for k, v := range extra {
			f[k] = v
		}
		return f
	}
	w := do(h, "POST", "/apps", form(nil), c)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("criar: %d %s", w.Code, w.Body.String())
	}
	waitIdle(t, s, "api")
	a, _ := s.store.Get("api")
	if a.Node != "srv2" {
		t.Fatalf("deveria ir para o servidor com mais memória: %+v", a)
	}
	loc, _ := url.QueryUnescape(w.Header().Get("Location"))
	if !strings.Contains(loc, "Vai rodar em servidor srv2, o que tem mais memória livre agora") {
		t.Errorf("mensagem: %q", loc)
	}

	// Docker apps always stay on this server, whatever the other servers have.
	w = do(h, "POST", "/apps", form(url.Values{"name": {"nginx"}, "runtime": {"docker"}, "docker_form": {"1"}, "docker_source": {"image"}, "image": {"nginx:1.27"}, "repo": {""}}), c)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("docker: %d %s", w.Code, w.Body.String())
	}
	if d, _ := s.store.Get("nginx"); d.Node != "" {
		t.Fatalf("docker deveria ficar neste servidor: %+v", d)
	}
}
