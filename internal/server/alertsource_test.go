package server

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/viniciusdev772/br_panel/internal/alerts"
	"github.com/viniciusdev772/br_panel/internal/notify"
	"github.com/viniciusdev772/br_panel/internal/store"
)

// The evaluator, fed by the real source over a temporary store with recorded points: high CPU, a
// full disk and a silent server must each open an alert, and a healthy host must not.
func TestAlertSourceDrivesEvaluator(t *testing.T) {
	s, _ := newTestServer(t)
	if err := alerts.EnsureDefaults(s.store); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	for i := 40 * 4; i >= 0; i-- { // 40 minutes every 15 s
		ts := now.Add(-time.Duration(i) * 15 * time.Second).Unix()
		var smp []store.Sample
		add := func(target, name, label string, v float64) {
			smp = append(smp, store.Sample{Target: target, Name: name, Label: label, Value: v})
		}
		add("host:local", "cpu.used", "", 95)
		add("host:local", "mem.total", "", 1000)
		add("host:local", "mem.available", "", 500)
		add("host:local", "fs.total", "/", 1000)
		add("host:local", "fs.used", "/", 970)
		add("host:ok", "cpu.used", "", 5)
		if err := s.store.InsertSamples(ts, smp); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.store.AddNode(store.Node{Name: "ok", CertFP: "a", Created: now, LastSeen: now}); err != nil {
		t.Fatal(err)
	}
	if err := s.store.AddNode(store.Node{Name: "mudo", CertFP: "b", Created: now.Add(-3 * time.Hour), LastSeen: now.Add(-time.Hour)}); err != nil {
		t.Fatal(err)
	}

	src := alertSource{s}
	targets, _ := src.Targets(context.Background())
	var mounts []string
	for _, tg := range targets {
		if tg.ID == "host:local" {
			mounts = tg.Mounts
		}
	}
	if len(mounts) != 1 || mounts[0] != "/" {
		t.Fatalf("montagens do servidor local: %v", mounts)
	}

	var mu sync.Mutex
	var msgs []string
	ev := &alerts.Evaluator{Store: s.store, Source: src,
		Send: func(_ context.Context, _ []int64, e notify.Event) error {
			mu.Lock()
			defer mu.Unlock()
			msgs = append(msgs, e.Message)
			return nil
		},
		BaseURL: func() string { return "https://painel.example.com" }}
	ev.Tick(context.Background())

	open := map[string]bool{}
	for _, a := range s.store.OpenAlerts() {
		open[a.RuleName+"|"+a.Target] = true
	}
	for _, want := range []string{
		"CPU do servidor alta|host:local",
		"Disco quase cheio|host:local",
		"Disco cheio|host:local",
		"Servidor sem contato|host:mudo",
	} {
		if !open[want] {
			t.Errorf("faltou o alerta %q; abertos: %v", want, open)
		}
	}
	for k := range open {
		if strings.HasSuffix(k, "|host:ok") || strings.Contains(k, "Pouca memória") {
			t.Errorf("alerta indevido: %s", k)
		}
	}
	joined := strings.Join(msgs, "\n")
	if !strings.Contains(joined, "https://painel.example.com/servers/local/") || !strings.Contains(joined, "https://painel.example.com/servers/mudo/") {
		t.Errorf("links dos servidores: %s", joined)
	}
}
