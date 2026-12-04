package alerts

import (
	"context"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/viniciusdev772/br_panel/internal/notify"
	"github.com/viniciusdev772/br_panel/internal/store"
)

type fakeSource struct {
	mu      sync.Mutex
	targets []Target
	series  map[string][]Point // target|name|label
}

func key(target, name, label string) string { return target + "|" + name + "|" + label }

func (f *fakeSource) set(target, name, label string, pts []Point) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.series == nil {
		f.series = map[string][]Point{}
	}
	f.series[key(target, name, label)] = pts
}

func (f *fakeSource) Window(_ context.Context, target, name, label string, d time.Duration) ([]Point, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.series[key(target, name, label)], nil
}

func (f *fakeSource) Targets(context.Context) ([]Target, error) { return f.targets, nil }

type sent struct {
	channels []int64
	ev       notify.Event
}

type harness struct {
	t   *testing.T
	st  *store.Store
	src *fakeSource
	ev  *Evaluator
	now time.Time
	out []sent
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	h := &harness{t: t, st: st, src: &fakeSource{targets: []Target{{ID: "host:local", Kind: "host", Name: "local", Server: "local", Online: true, Mounts: []string{"/"}}}},
		now: time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)}
	h.ev = &Evaluator{Store: st, Source: h.src, Now: func() time.Time { return h.now },
		BaseURL: func() string { return "https://painel.example.com" },
		Send: func(_ context.Context, ch []int64, ev notify.Event) error {
			h.out = append(h.out, sent{ch, ev})
			return nil
		}}
	return h
}

// flat gives a series of one point per 15 s over the last span, all with value v, ending now.
func (h *harness) flat(target, name, label string, v float64, span time.Duration) {
	var pts []Point
	for ts := h.now.Add(-span); !ts.After(h.now); ts = ts.Add(15 * time.Second) {
		pts = append(pts, Point{TS: ts.Unix(), Avg: v, Max: v})
	}
	h.src.set(target, name, label, pts)
}

func (h *harness) rule(r store.AlertRule) int64 {
	h.t.Helper()
	r.Enabled = true
	id, err := h.st.AddAlertRule(r)
	if err != nil {
		h.t.Fatal(err)
	}
	return id
}

func (h *harness) tick() { h.ev.Tick(context.Background()) }

func cpuRule() store.AlertRule {
	return store.AlertRule{Name: "CPU alta", Kind: KindThreshold, TargetKind: "host", Metric: "cpu.used", Op: ">", Threshold: 90, ForSeconds: 300, Severity: "warn"}
}

func TestFiresAfterDurationAndResolves(t *testing.T) {
	h := newHarness(t)
	h.rule(cpuRule())

	h.flat("host:local", "cpu.used", "", 95, 2*time.Minute) // only 2 minutes of high CPU
	h.tick()
	if len(h.st.OpenAlerts()) != 0 || len(h.out) != 0 {
		t.Fatal("não pode disparar antes da duração")
	}

	h.flat("host:local", "cpu.used", "", 95, 6*time.Minute)
	h.tick()
	open := h.st.OpenAlerts()
	if len(open) != 1 || len(h.out) != 1 {
		t.Fatalf("esperava 1 alerta e 1 aviso: %d, %d", len(open), len(h.out))
	}
	m := h.out[0].ev
	if m.Topic != TopicFiring || m.Level != "warn" || !strings.Contains(m.Message, "CPU alta") || !strings.Contains(m.Message, "95.0%") || !strings.Contains(m.Message, "https://painel.example.com/servers/local/") {
		t.Errorf("mensagem: %+v", m)
	}

	h.tick() // same state: no second message
	if len(h.out) != 1 {
		t.Fatalf("avisou de novo: %d", len(h.out))
	}

	h.now = h.now.Add(time.Minute)
	h.flat("host:local", "cpu.used", "", 20, 6*time.Minute)
	h.tick()
	if len(h.st.OpenAlerts()) != 0 || len(h.st.AlertHistory(10)) != 1 {
		t.Fatal("deveria ter resolvido e ido para o histórico")
	}
	if len(h.out) != 2 || h.out[1].ev.Topic != TopicResolved || h.out[1].ev.Level != "info" {
		t.Fatalf("aviso de resolvido: %+v", h.out)
	}
}

func TestNoFireWhenOneSampleBelow(t *testing.T) {
	h := newHarness(t)
	h.rule(cpuRule())
	h.flat("host:local", "cpu.used", "", 95, 6*time.Minute)
	pts := h.src.series[key("host:local", "cpu.used", "")]
	pts[len(pts)/2].Avg = 10
	h.tick()
	if len(h.st.OpenAlerts()) != 0 {
		t.Fatal("uma amostra baixa no meio da janela deve impedir o alerta")
	}
}

func TestRenotifyEverySixHoursAndCriticalEveryHour(t *testing.T) {
	h := newHarness(t)
	warn := cpuRule()
	crit := cpuRule()
	crit.Name, crit.Severity = "CPU crítica", "critical"
	h.rule(warn)
	h.rule(crit)
	step := func(d time.Duration) {
		h.now = h.now.Add(d)
		h.flat("host:local", "cpu.used", "", 95, 6*time.Minute)
		h.tick()
	}
	step(0)
	if len(h.out) != 2 {
		t.Fatalf("início: %d", len(h.out))
	}
	step(30 * time.Minute)
	if len(h.out) != 2 {
		t.Fatalf("antes de 1 h: %d", len(h.out))
	}
	step(31 * time.Minute) // 61 min: only the critical one
	if len(h.out) != 3 || h.out[2].ev.Level != "error" {
		t.Fatalf("crítico deveria renotificar: %+v", h.out)
	}
	step(5 * time.Hour) // 6 h 01: warn renotifies (critical too)
	warnCount := 0
	for _, o := range h.out {
		if strings.HasPrefix(o.ev.Message, "CPU alta") {
			warnCount++
		}
	}
	if warnCount != 2 {
		t.Fatalf("aviso normal deveria ter 2 mensagens: %d", warnCount)
	}
}

func TestDisabledRuleNeverFiresAndClosesAlert(t *testing.T) {
	h := newHarness(t)
	id := h.rule(cpuRule())
	h.flat("host:local", "cpu.used", "", 95, 6*time.Minute)
	h.tick()
	if len(h.st.OpenAlerts()) != 1 {
		t.Fatal("deveria ter disparado")
	}
	if err := h.st.SetAlertRuleEnabled(id, false); err != nil {
		t.Fatal(err)
	}
	h.out = nil
	h.tick()
	if len(h.st.OpenAlerts()) != 0 || len(h.out) != 0 {
		t.Fatalf("regra desligada fecha o alerta sem avisar: %d, %d", len(h.st.OpenAlerts()), len(h.out))
	}
	h.tick()
	if len(h.st.OpenAlerts()) != 0 {
		t.Fatal("regra desligada não pode disparar")
	}
}

func TestStaleDataKeepsState(t *testing.T) {
	h := newHarness(t)
	h.rule(cpuRule())
	h.flat("host:local", "cpu.used", "", 95, 6*time.Minute)
	h.tick()
	h.now = h.now.Add(10 * time.Minute) // collector stopped: last point is 10 minutes old
	h.tick()
	if len(h.st.OpenAlerts()) != 1 || len(h.out) != 1 {
		t.Fatal("sem dados novos nada muda")
	}
}

func TestDiskFillForecast(t *testing.T) {
	h := newHarness(t)
	h.rule(store.AlertRule{Name: "Disco enche", Kind: KindDiskFill, TargetKind: "host", Metric: "fs.used", Op: "<", Threshold: 48, Severity: "warn"})
	const gb = 1 << 30
	build := func(perHour float64) {
		var pts []Point
		for i := 0; i <= 96; i++ { // 24 h, one point per 15 min
			ts := h.now.Add(-24*time.Hour + time.Duration(i)*15*time.Minute)
			v := 50*gb + perHour*float64(i)/4
			pts = append(pts, Point{TS: ts.Unix(), Avg: v, Max: v})
		}
		h.src.set("host:local", "fs.used", "/", pts)
		h.src.set("host:local", "fs.total", "/", []Point{{TS: h.now.Unix(), Avg: 100 * gb, Max: 100 * gb}})
	}
	build(0.1 * gb) // +0.1 GB/h: 50 GB free → hundreds of hours
	h.tick()
	if len(h.st.OpenAlerts()) != 0 {
		t.Fatal("crescimento lento não deve alertar")
	}
	build(2 * gb) // +2 GB/h with ~ (100-50-48)=2 GB free after 24 h → under an hour
	h.tick()
	open := h.st.OpenAlerts()
	if len(open) != 1 || open[0].Label != "/" || open[0].Value >= 48 {
		t.Fatalf("esperava alerta de disco: %+v", open)
	}
	if !strings.Contains(open[0].Message, "deve encher") {
		t.Errorf("texto: %s", open[0].Message)
	}
	build(-1 * gb) // shrinking
	h.tick()
	if len(h.st.OpenAlerts()) != 0 {
		t.Fatal("disco liberando espaço resolve")
	}
}

func TestDiskFillNeedsHistory(t *testing.T) {
	h := newHarness(t)
	h.rule(store.AlertRule{Name: "Disco enche", Kind: KindDiskFill, TargetKind: "host", Metric: "fs.used", Op: "<", Threshold: 48, Severity: "warn"})
	var pts []Point
	for i := 0; i < 10; i++ { // 10 points in 2.5 minutes: steep but no history
		pts = append(pts, Point{TS: h.now.Add(-time.Duration(10-i) * 15 * time.Second).Unix(), Avg: float64(i) * 1e9})
	}
	h.src.set("host:local", "fs.used", "/", pts)
	h.src.set("host:local", "fs.total", "/", []Point{{TS: h.now.Unix(), Avg: 1e10}})
	h.tick()
	if len(h.st.OpenAlerts()) != 0 {
		t.Fatal("sem histórico suficiente não há previsão")
	}
}

func TestDerivedDiskPercentPerMount(t *testing.T) {
	h := newHarness(t)
	h.src.targets[0].Mounts = []string{"/", "/data"}
	h.rule(store.AlertRule{Name: "Disco cheio", Kind: KindThreshold, TargetKind: "host", Metric: "fs.pct", Op: ">", Threshold: 85, Severity: "critical"})
	h.flat("host:local", "fs.used", "/", 50, time.Minute)
	h.flat("host:local", "fs.total", "/", 100, time.Minute)
	h.flat("host:local", "fs.used", "/data", 90, time.Minute)
	h.flat("host:local", "fs.total", "/data", 100, time.Minute)
	h.tick()
	open := h.st.OpenAlerts()
	if len(open) != 1 || open[0].Label != "/data" || open[0].Severity != "critical" || h.out[0].ev.Level != "error" {
		t.Fatalf("só /data deveria alertar: %+v", open)
	}
}

func TestOfflineServer(t *testing.T) {
	h := newHarness(t)
	h.src.targets = append(h.src.targets, Target{ID: "host:vps2", Kind: "host", Name: "vps2", Server: "vps2", Online: false, LastSeen: h.now.Add(-2 * time.Minute)})
	h.rule(store.AlertRule{Name: "Sem contato", Kind: KindOffline, TargetKind: "host", Op: ">", ForSeconds: 180, Severity: "critical"})
	h.tick()
	if len(h.st.OpenAlerts()) != 0 {
		t.Fatal("2 minutos ainda não é o bastante")
	}
	h.now = h.now.Add(90 * time.Second)
	h.tick()
	if len(h.st.OpenAlerts()) != 1 || !strings.Contains(h.out[0].ev.Message, "vps2") {
		t.Fatalf("deveria alertar vps2: %+v", h.out)
	}
	h.src.targets[1].Online = true
	h.tick()
	if len(h.st.OpenAlerts()) != 0 || len(h.out) != 2 {
		t.Fatal("voltou: resolve e avisa")
	}
}

func TestRestartLoop(t *testing.T) {
	h := newHarness(t)
	h.src.targets = append(h.src.targets, Target{ID: "app:loja", Kind: "app", Name: "loja", Server: "local", Online: true})
	h.rule(store.AlertRule{Name: "Reiniciando", Kind: KindRestartLoop, TargetKind: "app", Metric: "restarts", Op: ">", Threshold: 3, ForSeconds: 600, Severity: "warn"})
	h.src.set("app:loja", "restarts", "", []Point{{TS: h.now.Add(-9 * time.Minute).Unix(), Avg: 2, Max: 2}, {TS: h.now.Unix(), Avg: 4, Max: 4}})
	h.tick()
	if len(h.st.OpenAlerts()) != 0 {
		t.Fatal("2 reinícios não bastam")
	}
	h.src.set("app:loja", "restarts", "", []Point{{TS: h.now.Add(-9 * time.Minute).Unix(), Avg: 2, Max: 2}, {TS: h.now.Unix(), Avg: 7, Max: 7}})
	h.tick()
	if len(h.st.OpenAlerts()) != 1 || !strings.Contains(h.out[0].ev.Message, "/apps/loja/") {
		t.Fatalf("esperava alerta com link da app: %+v", h.out)
	}
}

func TestOOMFromEventDoesNotNotifyTwice(t *testing.T) {
	h := newHarness(t)
	if _, err := h.st.AddAlertRule(store.AlertRule{Name: "OOM", Kind: KindOOM, TargetKind: "app", ForSeconds: 600, Severity: "warn", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	h.ev.OnEvent(store.Event{Topic: store.TopicOOM, Resource: "loja", Level: "error", Message: "x"})
	if len(h.st.OpenAlerts()) != 1 || len(h.out) != 0 {
		t.Fatalf("o alerta aparece, mas o aviso é do notificador de eventos: %d, %d", len(h.st.OpenAlerts()), len(h.out))
	}
	h.now = h.now.Add(5 * time.Minute)
	h.tick()
	if len(h.st.OpenAlerts()) != 1 {
		t.Fatal("ainda dentro da janela")
	}
	h.now = h.now.Add(10 * time.Minute)
	h.tick()
	if len(h.st.OpenAlerts()) != 0 || len(h.out) != 0 {
		t.Fatal("fecha sozinho, sem aviso")
	}
}

type fakeCerts []CertExpiry

func (f fakeCerts) Expiries(context.Context) ([]CertExpiry, error) { return f, nil }

func TestCertExpiring(t *testing.T) {
	h := newHarness(t)
	h.ev.Certs = fakeCerts{{Domain: "a.example.com", App: "loja", NotAfter: h.now.Add(5 * 24 * time.Hour)}, {Domain: "b.example.com", App: "blog", NotAfter: h.now.Add(60 * 24 * time.Hour)}}
	h.rule(store.AlertRule{Name: "Certificado", Kind: KindCert, TargetKind: "app", Op: "<", Threshold: 14, Severity: "warn"})
	h.tick()
	open := h.st.OpenAlerts()
	if len(open) != 1 || open[0].Label != "a.example.com" || !strings.Contains(open[0].Message, "5 dias") {
		t.Fatalf("%+v", open)
	}
}

func TestDefaultsSeededOnceAndRestorable(t *testing.T) {
	h := newHarness(t)
	if err := EnsureDefaults(h.st); err != nil {
		t.Fatal(err)
	}
	n := len(h.st.ListAlertRules())
	if n != len(Defaults()) || n < 12 {
		t.Fatalf("padrões: %d", n)
	}
	for _, r := range h.st.ListAlertRules() {
		if !r.Builtin {
			t.Fatalf("%s deveria ser builtin", r.Name)
		}
	}
	_ = EnsureDefaults(h.st)
	if len(h.st.ListAlertRules()) != n {
		t.Fatal("não pode duplicar")
	}
	rules := h.st.ListAlertRules()
	_ = h.st.DeleteAlertRule(rules[0].ID)
	edited := rules[1]
	edited.Threshold = 1
	_ = h.st.UpdateAlertRule(edited)
	_ = EnsureDefaults(h.st)
	if len(h.st.ListAlertRules()) != n-1 {
		t.Fatal("apagar não traz de volta sozinho")
	}
	if err := RestoreDefaults(h.st); err != nil {
		t.Fatal(err)
	}
	if len(h.st.ListAlertRules()) != n {
		t.Fatal("restaurar recria")
	}
	if r, _ := h.st.GetAlertRule(edited.ID); r.Threshold == 1 {
		t.Fatal("restaurar volta o valor padrão")
	}
}

func TestValidateRule(t *testing.T) {
	ok := store.AlertRule{Name: "x", Kind: KindThreshold, TargetKind: "host", Metric: "cpu.used", Op: ">", Threshold: 1}
	if err := ValidateRule(&ok, nil); err != nil {
		t.Fatal(err)
	}
	bad := []store.AlertRule{
		{Name: "", Kind: KindThreshold, TargetKind: "host", Metric: "cpu.used"},
		{Name: "a\nb", Kind: KindThreshold, TargetKind: "host", Metric: "cpu.used"},
		{Name: "x", Kind: "nope", TargetKind: "host", Metric: "cpu.used"},
		{Name: "x", Kind: KindThreshold, TargetKind: "host", Metric: "cpu; rm -rf"},
		{Name: "x", Kind: KindThreshold, TargetKind: "host", Metric: "cpu.used", Op: "=="},
		{Name: "x", Kind: KindThreshold, TargetKind: "host", Metric: "cpu.used", Severity: "fatal"},
		{Name: "x", Kind: KindThreshold, TargetKind: "host", Metric: "cpu.used", Target: "a b"},
		{Name: "x", Kind: KindThreshold, TargetKind: "host", Metric: "cpu.used", ForSeconds: -1},
		{Name: "x", Kind: KindThreshold, TargetKind: "host", Metric: "cpu.used", Channels: []int64{99}},
	}
	for i, r := range bad {
		if err := ValidateRule(&r, func(int64) bool { return false }); err == nil {
			t.Errorf("caso %d deveria falhar: %+v", i, r)
		}
	}
}
