package server

import (
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/viniciusdev772/br_panel/internal/monitor"
	"github.com/viniciusdev772/br_panel/internal/node"
	"github.com/viniciusdev772/br_panel/internal/store"
)

// Read-only monitoring API (history in SQLite, see internal/monitor and store/points.go). Reading
// needs a session or an access token; GET /metrics (Prometheus) needs a token and nothing else.

// nowWindow is how old the newest reading of a series may be to count as "now" (four sampling
// intervals: a server that missed a tick is still shown).
const nowWindow = 60 * time.Second

// maxRange bounds from/to queries to what the coarsest tier keeps.
const maxRange = 366 * 24 * time.Hour

// maxNames bounds the series asked in one query.
const maxNames = 40

var rangeNames = map[string]time.Duration{
	"1h": time.Hour, "6h": 6 * time.Hour, "24h": 24 * time.Hour,
	"7d": 7 * 24 * time.Hour, "30d": 30 * 24 * time.Hour, "1y": 365 * 24 * time.Hour,
}

// targetRe is the shape of a target: kind, colon, a name (app, database and server names).
var targetRe = regexp.MustCompile(`^(host|app|db):[a-zA-Z0-9][a-zA-Z0-9._-]{0,62}$`)

// metricsTarget is one entry of GET /api/v1/metrics/targets.
type metricsTarget struct {
	ID     string             `json:"id"`
	Kind   string             `json:"kind"` // host | app | db
	Name   string             `json:"name"`
	Server string             `json:"server"` // "local" or the server name
	Online bool               `json:"online"`
	Now    map[string]float64 `json:"now"`
}

// fleetView sums the host:* targets (top of the overview).
type fleetView struct {
	ServersOnline int      `json:"servers_online"`
	ServersTotal  int      `json:"servers_total"`
	CPUAvg        *float64 `json:"cpu_avg"` // mean cpu.used of the servers with data; null without data
	MemUsed       float64  `json:"mem_used"`
	MemTotal      float64  `json:"mem_total"`
	DiskUsed      float64  `json:"disk_used"`
	DiskTotal     float64  `json:"disk_total"`
	NetRx         float64  `json:"net_rx"`
	NetTx         float64  `json:"net_tx"`
	Containers    float64  `json:"containers"`
	Hottest       *hottest `json:"hottest"` // the server with the highest cpu.used
}

type hottest struct {
	ID   string  `json:"id"`
	Name string  `json:"name"`
	CPU  float64 `json:"cpu"`
}

// nowMap builds the "now" object of a target from its newest readings. Series without a label
// keep their name; labelled ones (mount point, interface, disk) are "name|label". The plain
// "fs.used"/"fs.total" are those of "/" (or of the first mount when there is none), so overview
// screens need no label. Derived: load.percore.
func nowMap(rows []store.Latest) map[string]float64 {
	m := map[string]float64{}
	var fsFirst string
	for _, l := range rows {
		if l.Label == "" {
			m[l.Name] = l.Value
			continue
		}
		m[l.Name+"|"+l.Label] = l.Value
		if l.Name == "fs.total" && (fsFirst == "" || l.Label == "/") {
			fsFirst = l.Label
		}
	}
	if fsFirst != "" {
		m["fs.total"], m["fs.used"] = m["fs.total|"+fsFirst], m["fs.used|"+fsFirst]
	}
	if cores := m["cpu.cores"]; cores > 0 {
		if l1, ok := m["load.1"]; ok {
			m["load.percore"] = math.Round(l1/cores*100) / 100
		}
	}
	return m
}

func (s *Server) handleAPIMetricsTargets(w http.ResponseWriter, r *http.Request) {
	now := time.Now()
	by := map[string][]store.Latest{}
	for _, l := range s.store.LatestSamples(now.Add(-nowWindow).Unix()) {
		by[l.Target] = append(by[l.Target], l)
	}
	hub := s.currentHub()
	var out []metricsTarget
	add := func(id, kind, name, server string, online bool) {
		rows := by[id]
		t := metricsTarget{ID: id, Kind: kind, Name: name, Server: server, Online: online, Now: nowMap(rows)}
		out = append(out, t)
	}
	add(monitor.LocalHost, "host", node.LocalName, "local", true)
	for _, n := range s.store.ListNodes() {
		add("host:"+n.Name, "host", n.Name, n.Name, hub != nil && hub.Online(n.Name))
	}
	where := func(nodeName string) string {
		if nodeName == "" {
			return "local"
		}
		return nodeName
	}
	for _, a := range s.store.List() {
		id := "app:" + a.Name
		add(id, "app", a.Name, where(a.Node), len(by[id]) > 0)
	}
	for _, d := range s.store.ListDatabases() {
		id := "db:" + d.Name
		add(id, "db", d.Name, where(d.Node), len(by[id]) > 0)
	}
	writeJSON(w, map[string]any{"targets": out, "fleet": fleetOf(out)})
}

func fleetOf(targets []metricsTarget) fleetView {
	var f fleetView
	var cpuSum float64
	cpuN := 0
	for _, t := range targets {
		if t.Kind != "host" {
			continue
		}
		f.ServersTotal++
		if t.Online {
			f.ServersOnline++
		}
		if len(t.Now) == 0 {
			continue
		}
		if v, ok := t.Now["cpu.used"]; ok {
			cpuSum += v
			cpuN++
			if f.Hottest == nil || v > f.Hottest.CPU {
				f.Hottest = &hottest{ID: t.ID, Name: t.Name, CPU: v}
			}
		}
		f.MemUsed += t.Now["mem.used"]
		f.MemTotal += t.Now["mem.total"]
		f.DiskUsed += t.Now["fs.used"]
		f.DiskTotal += t.Now["fs.total"]
		f.NetRx += t.Now["net.rx"]
		f.NetTx += t.Now["net.tx"]
		f.Containers += t.Now["containers.total"]
	}
	if cpuN > 0 {
		avg := math.Round(cpuSum/float64(cpuN)*100) / 100
		f.CPUAvg = &avg
	}
	return f
}

// seriesView is one series of GET /api/v1/metrics: points are [ts, avg, max].
type seriesView struct {
	Name   string       `json:"name"`
	Label  string       `json:"label"`
	Unit   string       `json:"unit"`
	Points [][3]float64 `json:"points"`
}

func pointsOf(pts []store.SeriesPoint) [][3]float64 {
	out := make([][3]float64, len(pts))
	for i, p := range pts {
		out[i] = [3]float64{float64(p.TS), p.Avg, p.Max}
	}
	return out
}

// parseRange reads range=1h|6h|24h|7d|30d|1y, or from/to in unix seconds (to defaults to now).
func parseRange(q url.Values, now time.Time) (from, to int64, err error) {
	if rg := q.Get("range"); rg != "" {
		d, ok := rangeNames[rg]
		if !ok {
			return 0, 0, errors.New("período inválido: use 1h, 6h, 24h, 7d, 30d ou 1y")
		}
		return now.Add(-d).Unix(), now.Unix(), nil
	}
	if q.Get("from") == "" {
		return now.Add(-time.Hour).Unix(), now.Unix(), nil // default: the last hour
	}
	from, err = strconv.ParseInt(q.Get("from"), 10, 64)
	if err != nil || from < 0 {
		return 0, 0, errors.New("from inválido (segundos Unix)")
	}
	to = now.Unix()
	if t := q.Get("to"); t != "" {
		if to, err = strconv.ParseInt(t, 10, 64); err != nil || to < 0 {
			return 0, 0, errors.New("to inválido (segundos Unix)")
		}
	}
	if to <= from {
		return 0, 0, errors.New("to deve ser maior que from")
	}
	if time.Duration(to-from)*time.Second > maxRange {
		return 0, 0, errors.New("período grande demais (máximo 1 ano)")
	}
	return from, to, nil
}

func metricsError(w http.ResponseWriter, msg string) {
	writeJSONStatus(w, http.StatusBadRequest, map[string]string{"error": msg})
}

// validNames keeps the known metric names of a target kind (unknown ones are ignored).
func validNames(target, list string) []string {
	var out []string
	seen := map[string]bool{}
	for _, n := range strings.Split(list, ",") {
		n = strings.TrimSpace(n)
		if n == "" || seen[n] || monitor.UnitOf(target, n) == "" || len(out) >= maxNames {
			continue
		}
		seen[n] = true
		out = append(out, n)
	}
	return out
}

func (s *Server) handleAPIMetrics(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	target := q.Get("target")
	if !targetRe.MatchString(target) {
		metricsError(w, "alvo inválido (host:<servidor>, app:<nome> ou db:<nome>)")
		return
	}
	now := time.Now()
	from, to, err := parseRange(q, now)
	if err != nil {
		metricsError(w, err.Error())
		return
	}
	names := validNames(target, q.Get("names"))
	rows, step := s.store.QuerySeries(target, names, from, to, now)
	out := make([]seriesView, 0, len(rows))
	for _, sd := range rows {
		out = append(out, seriesView{Name: sd.Name, Label: sd.Label, Unit: monitor.UnitOf(target, sd.Name), Points: pointsOf(sd.Points)})
	}
	writeJSON(w, map[string]any{"target": target, "from": from, "to": to, "step": step, "series": out})
}

// compareSeries is one target of GET /api/v1/metrics/compare.
type compareSeries struct {
	Target string       `json:"target"`
	Name   string       `json:"name"` // what to show: the server or app name
	Points [][3]float64 `json:"points"`
}

// handleAPIMetricsCompare gives the same metric for several targets of one kind, one series each:
// CPU, memory, disk or network per server, or per app/database (of one server when given).
// The overview's sparklines read it too.
func (s *Server) handleAPIMetricsCompare(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	kind := q.Get("kind")
	if kind != "host" && kind != "app" && kind != "db" {
		metricsError(w, "kind deve ser host, app ou db")
		return
	}
	name, label := q.Get("name"), q.Get("label")
	unit := monitor.UnitOf(kind+":", name)
	if unit == "" {
		metricsError(w, "métrica desconhecida")
		return
	}
	if len(label) > 128 {
		metricsError(w, "label inválido")
		return
	}
	server := q.Get("server")
	if server != "" && server != "local" && !targetRe.MatchString("host:"+server) {
		metricsError(w, "servidor inválido")
		return
	}
	now := time.Now()
	from, to, err := parseRange(q, now)
	if err != nil {
		metricsError(w, err.Error())
		return
	}
	type tgt struct{ id, name string }
	var targets []tgt
	on := func(nodeName string) bool { // does this server match the filter?
		return server == "" || server == nodeName || (server == "local" && nodeName == "")
	}
	switch kind {
	case "host":
		if on("") {
			targets = append(targets, tgt{monitor.LocalHost, node.LocalName})
		}
		for _, n := range s.store.ListNodes() {
			if on(n.Name) {
				targets = append(targets, tgt{"host:" + n.Name, n.Name})
			}
		}
	case "app":
		for _, a := range s.store.List() {
			if on(a.Node) {
				targets = append(targets, tgt{"app:" + a.Name, a.Name})
			}
		}
	case "db":
		for _, d := range s.store.ListDatabases() {
			if on(d.Node) {
				targets = append(targets, tgt{"db:" + d.Name, d.Name})
			}
		}
	}
	var step int64
	out := make([]compareSeries, 0, len(targets))
	for _, t := range targets {
		rows, st := s.store.QuerySeries(t.id, []string{name}, from, to, now)
		step = st
		for _, sd := range rows {
			if sd.Label == label {
				out = append(out, compareSeries{Target: t.id, Name: t.name, Points: pointsOf(sd.Points)})
			}
		}
	}
	writeJSON(w, map[string]any{"from": from, "to": to, "step": step, "unit": unit, "series": out})
}

// promName turns "cpu.used" into "brpanel_cpu_used" (Prometheus names allow only [a-zA-Z0-9_:]).
func promName(metric string) string {
	var b strings.Builder
	b.WriteString("brpanel_")
	for _, c := range metric {
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' {
			b.WriteRune(c)
		} else {
			b.WriteByte('_')
		}
	}
	return b.String()
}

// promEscape escapes a label value for the text format (backslash, quote, newline).
func promEscape(v string) string {
	return strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`).Replace(v)
}

// handleMetricsProm serves the newest readings in the Prometheus text format, for whoever wants
// Grafana. It answers only to a valid access token (cliAuth already checked it and turned a bad
// one into 401): a browser session or the CLI socket is not enough, so a page cannot read it.
func (s *Server) handleMetricsProm(w http.ResponseWriter, r *http.Request) {
	if !hasBearer(r) || !viaCLI(r) {
		w.Header().Set("WWW-Authenticate", `Bearer realm="brpanel"`)
		writeJSONStatus(w, http.StatusUnauthorized, map[string]string{"error": "use Authorization: Bearer brp_… (token de acesso)"})
		return
	}
	rows := s.store.LatestSamples(time.Now().Add(-nowWindow).Unix())
	sort.SliceStable(rows, func(i, j int) bool {
		if rows[i].Name != rows[j].Name {
			return rows[i].Name < rows[j].Name
		}
		if rows[i].Target != rows[j].Target {
			return rows[i].Target < rows[j].Target
		}
		return rows[i].Label < rows[j].Label
	})
	var b strings.Builder
	prev := ""
	for _, l := range rows {
		name := promName(l.Name)
		if name != prev {
			fmt.Fprintf(&b, "# TYPE %s gauge\n", name)
			prev = name
		}
		fmt.Fprintf(&b, "%s{target=\"%s\"", name, promEscape(l.Target))
		if l.Label != "" {
			fmt.Fprintf(&b, ",label=\"%s\"", promEscape(l.Label))
		}
		fmt.Fprintf(&b, "} %s\n", strconv.FormatFloat(l.Value, 'g', -1, 64))
	}
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write([]byte(b.String()))
}
