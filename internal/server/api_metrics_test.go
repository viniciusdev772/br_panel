package server

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/viniciusdev772/br_panel/internal/store"
)

// seedMetrics writes a few minutes of readings for the local host and one app.
func seedMetrics(t *testing.T, s *Server, now time.Time) {
	t.Helper()
	if err := s.store.Create(store.App{Name: "web", Repo: "https://github.com/o/r", Branch: "main", StartCmd: "x", Port: 3001, Replicas: 1}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 20; i++ {
		ts := now.Unix() - int64(19-i)*15
		err := s.store.InsertSamples(ts, []store.Sample{
			{Target: "host:local", Name: "cpu.used", Value: float64(i)},
			{Target: "host:local", Name: "cpu.steal", Value: 1.5},
			{Target: "host:local", Name: "cpu.cores", Value: 4},
			{Target: "host:local", Name: "load.1", Value: 2},
			{Target: "host:local", Name: "mem.used", Value: 100},
			{Target: "host:local", Name: "mem.total", Value: 400},
			{Target: "host:local", Name: "fs.used", Label: "/", Value: 50},
			{Target: "host:local", Name: "fs.total", Label: "/", Value: 100},
			{Target: "host:local", Name: "net.rx", Label: "eth0", Value: 10},
			{Target: "app:web", Name: "cpu", Value: 25},
			{Target: "app:web", Name: "mem.used", Value: 77},
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

func getJSON(t *testing.T, h http.Handler, path string, c *http.Cookie) (int, map[string]any) {
	t.Helper()
	w := do(h, "GET", path, nil, c)
	var m map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &m)
	return w.Code, m
}

func TestMetricsTargetsAndFleet(t *testing.T) {
	s, h := newTestServer(t)
	c := setup(t, s, h, nil)
	now := time.Now()
	seedMetrics(t, s, now)
	code, m := getJSON(t, h, "/api/v1/metrics/targets", c)
	if code != 200 {
		t.Fatalf("%d", code)
	}
	byID := map[string]map[string]any{}
	for _, x := range m["targets"].([]any) {
		tg := x.(map[string]any)
		byID[tg["id"].(string)] = tg
	}
	host, app := byID["host:local"], byID["app:web"]
	if host == nil || app == nil || host["kind"] != "host" || host["server"] != "local" || host["online"] != true {
		t.Fatalf("%v", byID)
	}
	nowv := host["now"].(map[string]any)
	if nowv["cpu.used"] != 19.0 || nowv["fs.used"] != 50.0 || nowv["fs.total"] != 100.0 || nowv["net.rx|eth0"] != 10.0 || nowv["load.percore"] != 0.5 {
		t.Errorf("now do host: %v", nowv)
	}
	if app["online"] != true || app["now"].(map[string]any)["cpu"] != 25.0 {
		t.Errorf("app: %v", app)
	}
	fleet := m["fleet"].(map[string]any)
	if fleet["servers_total"] != 1.0 || fleet["cpu_avg"] != 19.0 || fleet["mem_total"] != 400.0 || fleet["disk_total"] != 100.0 {
		t.Errorf("frota: %v", fleet)
	}
	if hot := fleet["hottest"].(map[string]any); hot["id"] != "host:local" {
		t.Errorf("hottest: %v", hot)
	}
	// An app that never reported is listed, offline, with an empty "now".
	_ = s.store.Create(store.App{Name: "novo", Repo: "https://github.com/o/r", Branch: "main", StartCmd: "x", Port: 3002, Replicas: 1})
	_, m = getJSON(t, h, "/api/v1/metrics/targets", c)
	for _, x := range m["targets"].([]any) {
		if tg := x.(map[string]any); tg["id"] == "app:novo" && (tg["online"] != false || len(tg["now"].(map[string]any)) != 0) {
			t.Errorf("app sem leitura: %v", tg)
		}
	}
	if w := do(h, "GET", "/api/v1/metrics/targets", nil); w.Code != http.StatusSeeOther {
		t.Errorf("sem sessão: %d", w.Code)
	}
}

func TestMetricsSeries(t *testing.T) {
	s, h := newTestServer(t)
	c := setup(t, s, h, nil)
	seedMetrics(t, s, time.Now())
	code, m := getJSON(t, h, "/api/v1/metrics?target=host:local&names=cpu.used,cpu.steal,fs.used,naoexiste&range=1h", c)
	if code != 200 || m["target"] != "host:local" || m["step"] != 15.0 {
		t.Fatalf("%d %v", code, m)
	}
	series := m["series"].([]any)
	if len(series) != 3 {
		t.Fatalf("nomes desconhecidos são ignorados: %v", series)
	}
	first := series[0].(map[string]any)
	if first["name"] != "cpu.steal" || first["unit"] != "%" || len(first["points"].([]any)) != 20 {
		t.Errorf("%v", first)
	}
	if p := first["points"].([]any)[0].([]any); len(p) != 3 || p[1] != 1.5 || p[2] != 1.5 {
		t.Errorf("ponto [ts, média, máximo]: %v", p)
	}
	for _, x := range series {
		if sv := x.(map[string]any); sv["name"] == "fs.used" && (sv["label"] != "/" || sv["unit"] != "bytes") {
			t.Errorf("fs.used: %v", sv)
		}
	}
	// A year of range never returns more than ~720 points.
	_, m = getJSON(t, h, "/api/v1/metrics?target=host:local&names=cpu.used&range=1y", c)
	for _, x := range m["series"].([]any) {
		if n := len(x.(map[string]any)["points"].([]any)); n > 720 {
			t.Errorf("%d pontos", n)
		}
	}
	// from/to in seconds.
	now := time.Now().Unix()
	code, m = getJSON(t, h, "/api/v1/metrics?target=app:web&names=cpu&from="+unixStr(now-600)+"&to="+unixStr(now), c)
	if code != 200 || len(m["series"].([]any)) != 1 {
		t.Errorf("%d %v", code, m)
	}
	// Hostile or wrong inputs are refused with a JSON error and never reach SQL.
	for _, q := range []string{
		"target=host:local' OR 1=1--&names=cpu.used", "target=../../etc/passwd", "target=app:", "target=cpu", "target=",
		"target=host:local&range=10y", "target=host:local&from=abc", "target=host:local&from=-5&to=10",
		"target=host:local&from=100&to=50", "target=host:local&from=0&to=" + unixStr(now),
	} {
		if code, m := getJSON(t, h, "/api/v1/metrics?"+strings.ReplaceAll(strings.ReplaceAll(q, " ", "%20"), "'", "%27"), c); code != http.StatusBadRequest || m["error"] == nil {
			t.Errorf("%q: %d %v", q, code, m)
		}
	}
	if w := do(h, "GET", "/api/v1/metrics?target=host:local", nil); w.Code != http.StatusSeeOther {
		t.Errorf("sem sessão: %d", w.Code)
	}
}

func unixStr(n int64) string { return big(n) }

func big(n int64) string {
	b, _ := json.Marshal(n)
	return string(b)
}

func TestMetricsCompare(t *testing.T) {
	s, h := newTestServer(t)
	c := setup(t, s, h, nil)
	seedMetrics(t, s, time.Now())
	if err := s.store.AddNode(store.Node{Name: "srv2", CertFP: "ab"}); err != nil {
		t.Fatal(err)
	}
	_ = s.store.InsertSamples(time.Now().Unix(), []store.Sample{{Target: "host:srv2", Name: "cpu.used", Value: 70}})
	code, m := getJSON(t, h, "/api/v1/metrics/compare?kind=host&name=cpu.used&range=1h", c)
	if code != 200 || m["unit"] != "%" {
		t.Fatalf("%d %v", code, m)
	}
	got := map[string]bool{}
	for _, x := range m["series"].([]any) {
		got[x.(map[string]any)["name"].(string)] = true
	}
	if len(got) != 2 || !got["local"] || !got["srv2"] {
		t.Errorf("uma série por servidor: %v", got)
	}
	_, m = getJSON(t, h, "/api/v1/metrics/compare?kind=host&server=srv2&name=cpu.used&range=1h", c)
	if len(m["series"].([]any)) != 1 {
		t.Errorf("filtro por servidor: %v", m)
	}
	_, m = getJSON(t, h, "/api/v1/metrics/compare?kind=app&server=local&name=mem.used&range=6h", c)
	if sr := m["series"].([]any); len(sr) != 1 || sr[0].(map[string]any)["target"] != "app:web" || m["unit"] != "bytes" {
		t.Errorf("apps: %v", m)
	}
	// A label picks one series (a mount point) and excludes the others.
	_, m = getJSON(t, h, "/api/v1/metrics/compare?kind=host&name=fs.used&label=/&range=1h", c)
	if len(m["series"].([]any)) != 1 {
		t.Errorf("label: %v", m)
	}
	_, m = getJSON(t, h, "/api/v1/metrics/compare?kind=host&name=fs.used&label=/nada&range=1h", c)
	if len(m["series"].([]any)) != 0 {
		t.Errorf("label inexistente: %v", m)
	}
	for _, q := range []string{"kind=x&name=cpu.used", "kind=host&name=nao.existe", "kind=host&name=cpu", "kind=host&name=cpu.used&server=a'b",
		"kind=host&name=cpu.used&range=zz", "kind=host&name=fs.used&label=" + strings.Repeat("a", 200)} {
		if code, _ := getJSON(t, h, "/api/v1/metrics/compare?"+strings.ReplaceAll(q, "'", "%27"), c); code != http.StatusBadRequest {
			t.Errorf("%q: %d", q, code)
		}
	}
}

func TestPrometheusNeedsToken(t *testing.T) {
	s, h := newTestServer(t)
	c := setup(t, s, h, nil)
	seedMetrics(t, s, time.Now())
	secret := tokenPrefix + "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	if _, err := s.store.CreateToken("grafana", hashToken(secret)); err != nil {
		t.Fatal(err)
	}
	w := bearerReq(h, "GET", "/metrics", "Bearer "+secret, "198.51.100.40", nil)
	body := w.Body.String()
	if w.Code != 200 || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/plain; version=0.0.4") {
		t.Fatalf("%d %q", w.Code, w.Header().Get("Content-Type"))
	}
	for _, want := range []string{"# TYPE brpanel_cpu_used gauge\n", `brpanel_cpu_used{target="host:local"} 19`,
		`brpanel_fs_used{target="host:local",label="/"} 50`, `brpanel_cpu{target="app:web"} 25`, `brpanel_net_rx{target="host:local",label="eth0"} 10`} {
		if !strings.Contains(body, want) {
			t.Errorf("faltou %q em:\n%s", want, body)
		}
	}
	if strings.Count(body, "# TYPE brpanel_cpu_used") != 1 {
		t.Error("um TYPE por métrica")
	}
	// Without a token, with a wrong token or with only a browser session: refused.
	if w := bearerReq(h, "GET", "/metrics", "", "198.51.100.41", nil); w.Code != http.StatusUnauthorized || strings.Contains(w.Body.String(), "brpanel_cpu") {
		t.Errorf("sem token: %d", w.Code)
	}
	if w := bearerReq(h, "GET", "/metrics", "Bearer brp_errado", "198.51.100.42", nil); w.Code != http.StatusUnauthorized {
		t.Errorf("token errado: %d", w.Code)
	}
	if w := bearerReq(h, "GET", "/metrics", "Basic abc", "198.51.100.43", nil); w.Code != http.StatusUnauthorized {
		t.Errorf("outro esquema: %d", w.Code)
	}
	if w := do(h, "GET", "/metrics", nil, c); w.Code != http.StatusUnauthorized || strings.Contains(w.Body.String(), "brpanel_cpu") {
		t.Errorf("sessão de navegador não basta: %d", w.Code)
	}
	if w := do(h, "POST", "/metrics", url.Values{}); w.Code == http.StatusOK {
		t.Errorf("POST: %d", w.Code)
	}
}

func TestMetricsHelpers(t *testing.T) {
	if promName("psi.mem.full") != "brpanel_psi_mem_full" || promName("load.1") != "brpanel_load_1" {
		t.Error("promName")
	}
	if promEscape("a\"b\\c\nd") != `a\"b\\c\nd` {
		t.Errorf("promEscape: %q", promEscape("a\"b\\c\nd"))
	}
	if got := validNames("host:local", "cpu.used, cpu.used,cpu,,load.1"); len(got) != 2 {
		t.Errorf("%v", got)
	}
	if got := validNames("app:web", "cpu,cpu.used,restarts"); len(got) != 2 {
		t.Errorf("%v", got)
	}
}
