package agent

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/viniciusdev772/br_panel/internal/mailcheck"
	"github.com/viniciusdev772/br_panel/internal/node"
)

// mailFake answers the probe without touching the network and records what it was asked.
type mailFake struct {
	recorder
	mu2     sync.Mutex
	targets []string
}

func (m *mailFake) MailProbe(_ context.Context, target string) (mailcheck.ProbeResult, error) {
	m.mu2.Lock()
	m.targets = append(m.targets, target)
	m.mu2.Unlock()
	return mailcheck.ProbeResult{Target: target, State: mailcheck.ProbeOpen, Banner: "220 smtp.test", Port: 25}, nil
}

func TestMailProbeRoute(t *testing.T) {
	f := &mailFake{}
	r := pipeRemote(t, Handler(f, Policy{Roots: []string{t.TempDir()}}))
	for _, target := range mailcheck.ProbeTargets() {
		res, err := r.MailProbe(context.Background(), target)
		if err != nil || res.State != mailcheck.ProbeOpen || res.Banner != "220 smtp.test" || res.Target != target {
			t.Fatalf("%s: %+v %v", target, res, err)
		}
	}
	if len(f.targets) != 3 {
		t.Fatalf("o nó recebeu %v", f.targets)
	}
}

// The probe takes a name from a closed set. Free hosts, ports, extra fields and other methods
// never reach the node.
func TestMailProbeRouteRejectsMaliciousBodies(t *testing.T) {
	f := &mailFake{}
	srv := httptest.NewServer(Handler(f, Policy{Roots: []string{t.TempDir()}}))
	t.Cleanup(srv.Close)
	for name, body := range map[string]string{
		"host livre":        `{"target":"evil.example.com:25"}`,
		"host do google":    `{"target":"gmail-smtp-in.l.google.com:25"}`,
		"ip interno":        `{"target":"127.0.0.1:22"}`,
		"injeção":           `{"target":"gmail; reboot"}`,
		"maiúscula":         `{"target":"GMAIL"}`,
		"vazio":             `{"target":""}`,
		"sem campo":         `{}`,
		"campo host extra":  `{"target":"gmail","host":"169.254.169.254"}`,
		"campo porta extra": `{"target":"gmail","port":22}`,
		"alvo como número":  `{"target":25}`,
		"alvo como lista":   `{"target":["gmail","outlook"]}`,
		"json quebrado":     `{"target":`,
		"corpo enorme":      `{"target":"` + strings.Repeat("a", 5000) + `"}`,
		"dois objetos":      `{"target":"gmail"}{"target":"evil"}`,
	} {
		resp, err := http.Post(srv.URL+node.PathMailProbe, "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if name == "dois objetos" {
			continue // the first object is valid; the decoder stops there and ignores the rest
		}
		if resp.StatusCode == http.StatusOK {
			t.Errorf("%s: aceito", name)
		}
	}
	for _, m := range []string{http.MethodGet, http.MethodPut, http.MethodDelete} {
		req, _ := http.NewRequest(m, srv.URL+node.PathMailProbe, strings.NewReader(`{"target":"gmail"}`))
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode == http.StatusOK {
			t.Errorf("%s aceito", m)
		}
	}
	for _, got := range f.targets {
		if got != "gmail" {
			t.Errorf("o nó recebeu %q", got)
		}
	}
	if len(f.targets) > 1 {
		t.Errorf("o nó recebeu mais de uma chamada: %v", f.targets)
	}
}
