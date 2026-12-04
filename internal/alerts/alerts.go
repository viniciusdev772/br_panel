// Package alerts evaluates the alert rules against the metrics the panel collects and tells the
// notification channels when something starts and when it ends. It reads metrics through the
// Source interface (the real one is the metrics store; tests use a fake), keeps rules and alerts
// in the store, and sends messages through a function the server provides, so it knows nothing of
// HTTP or of how channels are stored.
//
// Derived metrics a rule may use besides the collected ones (all in percent): fs.pct (fs.used of
// a mount over fs.total), mem.avail_pct (mem.available over mem.total), swap.pct, mem.limit_pct
// (an app's mem.used over its mem.limit).
package alerts

import (
	"context"
	"fmt"
	"log"
	"math"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/viniciusdev772/br_panel/internal/notify"
	"github.com/viniciusdev772/br_panel/internal/store"
)

// Rule kinds.
const (
	KindThreshold   = "threshold"
	KindDiskFill    = "disk_fill"
	KindOffline     = "offline"
	KindCert        = "cert"
	KindRestartLoop = "restart_loop"
	KindOOM         = "oom"
)

// Kinds lists the valid rule kinds.
var Kinds = []string{KindThreshold, KindDiskFill, KindOffline, KindCert, KindRestartLoop, KindOOM}

// Notification topics of the alert messages (see notify.Titles).
const (
	TopicFiring   = "alert"
	TopicResolved = "alert_resolved"
)

// Timings. Renotify is how often a still-active alert is announced again.
const (
	Interval          = 30 * time.Second
	RenotifyWarn      = 6 * time.Hour
	RenotifyCritical  = time.Hour
	fillWindow        = 24 * time.Hour
	staleAfter        = 2 * time.Minute  // a series whose last point is older says nothing
	coverageSlack     = 45 * time.Second // how late the first point of a window may be
	minFillSpan       = 2 * time.Hour    // less history than this gives no forecast
	minFillPoints     = 8
	defaultOOMHold    = 10 * time.Minute
	notifyCallTimeout = 20 * time.Second
)

// Point is one sample of a series: Avg and Max of the interval that starts at TS (unix seconds).
type Point struct {
	TS  int64
	Avg float64
	Max float64
}

// Target is something that is measured: a server, an app or a database.
type Target struct {
	ID       string // host:local, host:<server>, app:<name>, db:<name>
	Kind     string // host | app | db
	Name     string
	Server   string // the server it runs on ("local" for this one)
	Online   bool
	LastSeen time.Time // last contact (hosts of other servers); zero when unknown
	Mounts   []string  // mount points that have fs.* series (hosts)
}

// Source is where the evaluator reads metrics. Window returns the points of one series of the
// last d, oldest first; an unknown series gives no points and no error.
type Source interface {
	Window(ctx context.Context, target, name, label string, d time.Duration) ([]Point, error)
	Targets(ctx context.Context) ([]Target, error)
}

// CertExpiry is the end date of the certificate of one domain served for an app.
type CertExpiry struct {
	Domain   string
	App      string
	NotAfter time.Time
}

// Certs lists the certificates to watch. It is optional.
type Certs interface {
	Expiries(ctx context.Context) ([]CertExpiry, error)
}

// SendFunc delivers one message to the channels with these ids (empty = every enabled channel).
type SendFunc func(ctx context.Context, channels []int64, ev notify.Event) error

// Evaluator runs the rules. Fields other than Store, Source and Send are optional.
type Evaluator struct {
	Store   *store.Store
	Source  Source
	Certs   Certs
	Send    SendFunc
	Now     func() time.Time // the clock; time.Now when nil
	BaseURL func() string    // https://panel.example.com, "" when there is no domain

	mu          sync.Mutex
	offlineSeen map[string]time.Time
}

func (e *Evaluator) now() time.Time {
	if e.Now != nil {
		return e.Now()
	}
	return time.Now()
}

// Run evaluates every Interval until ctx ends.
func (e *Evaluator) Run(ctx context.Context) {
	if err := e.EnsureDefaults(); err != nil {
		log.Printf("alertas: criando regras padrão: %v", err)
	}
	t := time.NewTicker(Interval)
	defer t.Stop()
	for {
		e.Tick(ctx)
		select {
		case <-t.C:
		case <-ctx.Done():
			return
		}
	}
}

type result struct {
	data      bool // false: no (fresh) data, the alert keeps its state
	violating bool
	value     float64
}

type item struct {
	rule   store.AlertRule
	target string // target id (host:local, app:x)
	name   string // target name, for the message and the link
	kind   string
	label  string
	res    result
}

// Tick evaluates every enabled rule once.
func (e *Evaluator) Tick(ctx context.Context) {
	rules := e.Store.ListAlertRules()
	open := e.Store.OpenAlerts()
	now := e.now()
	byKey := map[string]store.Alert{}
	for _, a := range open {
		byKey[alertKey(a.RuleID, a.Target, a.Label)] = a
	}
	enabled := map[int64]store.AlertRule{}
	for _, r := range rules {
		if r.Enabled {
			enabled[r.ID] = r
		}
	}
	// A rule that was turned off or deleted closes its alerts without a message.
	for _, a := range open {
		if _, ok := enabled[a.RuleID]; !ok {
			_ = e.Store.ResolveAlert(a.ID, now.Unix())
			delete(byKey, alertKey(a.RuleID, a.Target, a.Label))
		}
	}
	targets, terr := e.Source.Targets(ctx)
	if terr != nil {
		log.Printf("alertas: lendo servidores e apps: %v", terr)
	}
	var items []item
	for _, r := range rules {
		if !r.Enabled || r.Kind == KindOOM {
			continue
		}
		if r.Kind == KindCert {
			items = append(items, e.certItems(ctx, r, now)...)
			continue
		}
		for _, t := range targets {
			if t.Kind != r.TargetKind || !matches(r.Target, t) {
				continue
			}
			for _, label := range e.labels(r, t) {
				it := item{rule: r, target: t.ID, name: t.Name, kind: t.Kind, label: label}
				it.res = e.evaluate(ctx, r, t, label, now)
				items = append(items, it)
			}
		}
	}
	listed := map[string]bool{}
	for _, it := range items {
		key := alertKey(it.rule.ID, it.target, it.label)
		listed[key] = true
		if !it.res.data {
			continue
		}
		cur, active := byKey[key]
		switch {
		case it.res.violating && !active:
			e.fire(ctx, it, now)
		case it.res.violating && active:
			e.refresh(ctx, it, cur, now)
		case !it.res.violating && active:
			e.resolve(ctx, enabled[cur.RuleID], cur, now, true)
		}
	}
	for key, a := range byKey {
		r, ok := enabled[a.RuleID]
		if !ok {
			continue
		}
		switch {
		case r.Kind == KindOOM:
			// No series: it ends when no OOM was seen for the hold time.
			if now.Sub(time.Unix(a.LastNotified, 0)) > oomHold(r) {
				e.resolve(ctx, r, a, now, false)
			}
		case terr == nil && !listed[key]:
			// The server, app, mount or domain it was about is gone.
			_ = e.Store.ResolveAlert(a.ID, now.Unix())
		}
	}
}

func oomHold(r store.AlertRule) time.Duration {
	if r.ForSeconds > 0 {
		return time.Duration(r.ForSeconds) * time.Second
	}
	return defaultOOMHold
}

func alertKey(rule int64, target, label string) string {
	return fmt.Sprintf("%d|%s|%s", rule, target, label)
}

func matches(ruleTarget string, t Target) bool {
	return ruleTarget == "" || ruleTarget == t.Name || ruleTarget == t.ID
}

// labels returns the series labels a rule looks at on a target: the mounts of a host for the
// filesystem metrics (unless the rule names one), otherwise just the rule's own label.
func (e *Evaluator) labels(r store.AlertRule, t Target) []string {
	if r.Label != "" {
		return []string{r.Label}
	}
	if strings.HasPrefix(r.Metric, "fs.") && t.Kind == "host" {
		return t.Mounts
	}
	return []string{""}
}

func (e *Evaluator) evaluate(ctx context.Context, r store.AlertRule, t Target, label string, now time.Time) result {
	switch r.Kind {
	case KindOffline:
		return e.offline(r, t, now)
	case KindDiskFill:
		return e.diskFill(ctx, r, t, label, now)
	case KindRestartLoop:
		return e.restartLoop(ctx, r, t, now)
	case KindThreshold:
		return e.threshold(ctx, r, t, label, now)
	}
	return result{}
}

func (e *Evaluator) offline(r store.AlertRule, t Target, now time.Time) result {
	if t.ID == "host:local" {
		return result{}
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.offlineSeen == nil {
		e.offlineSeen = map[string]time.Time{}
	}
	if t.Online {
		delete(e.offlineSeen, t.ID)
		return result{data: true}
	}
	since := t.LastSeen
	if since.IsZero() {
		if _, ok := e.offlineSeen[t.ID]; !ok {
			e.offlineSeen[t.ID] = now
		}
		since = e.offlineSeen[t.ID]
	}
	gone := now.Sub(since)
	return result{data: true, violating: gone >= time.Duration(r.ForSeconds)*time.Second, value: math.Round(gone.Seconds())}
}

func (e *Evaluator) threshold(ctx context.Context, r store.AlertRule, t Target, label string, now time.Time) result {
	forD := time.Duration(r.ForSeconds) * time.Second
	win := forD
	if win < staleAfter {
		win = staleAfter
	}
	pts := e.series(ctx, t.ID, r.Metric, label, win, now)
	if len(pts) == 0 {
		return result{}
	}
	last := pts[len(pts)-1]
	if now.Sub(time.Unix(last.TS, 0)) > staleAfter {
		return result{}
	}
	res := result{data: true, value: last.Avg}
	if !compare(r.Op, last.Avg, r.Threshold) {
		return res
	}
	if forD == 0 {
		res.violating = true
		return res
	}
	// The condition must hold for the whole duration, and the data must reach back that far.
	if time.Unix(pts[0].TS, 0).After(now.Add(-forD + coverageSlack)) {
		return res
	}
	for _, p := range pts {
		if !compare(r.Op, p.Avg, r.Threshold) {
			return res
		}
	}
	res.violating = true
	return res
}

func (e *Evaluator) restartLoop(ctx context.Context, r store.AlertRule, t Target, now time.Time) result {
	win := time.Duration(r.ForSeconds) * time.Second
	if win <= 0 {
		win = 10 * time.Minute
	}
	pts := e.fetch(ctx, t.ID, "restarts", "", win, now)
	if len(pts) < 2 {
		return result{}
	}
	first, last := pts[0], pts[len(pts)-1]
	delta := last.Max - first.Avg
	if delta < 0 { // the counter restarted from zero
		delta = last.Max
	}
	return result{data: true, value: delta, violating: compare(r.Op, delta, r.Threshold)}
}

// diskFill forecasts, with a least-squares line over the last 24 hours, in how many hours the
// filesystem is full. The alert fires when that is below the rule's threshold (hours).
func (e *Evaluator) diskFill(ctx context.Context, r store.AlertRule, t Target, label string, now time.Time) result {
	used := e.fetch(ctx, t.ID, "fs.used", label, fillWindow, now)
	total := e.fetch(ctx, t.ID, "fs.total", label, 10*time.Minute, now)
	if len(used) < minFillPoints || len(total) == 0 {
		return result{}
	}
	if time.Duration(used[len(used)-1].TS-used[0].TS)*time.Second < minFillSpan {
		return result{}
	}
	slope := slopePerSecond(used)
	if slope <= 0 {
		return result{data: true}
	}
	free := total[len(total)-1].Avg - used[len(used)-1].Avg
	hours := math.Max(free, 0) / slope / 3600
	return result{data: true, value: hours, violating: compare(r.Op, hours, r.Threshold)}
}

// slopePerSecond is the least-squares slope of the average values over time.
func slopePerSecond(pts []Point) float64 {
	n := float64(len(pts))
	t0 := float64(pts[0].TS)
	var sx, sy, sxx, sxy float64
	for _, p := range pts {
		x := float64(p.TS) - t0
		sx += x
		sy += p.Avg
		sxx += x * x
		sxy += x * p.Avg
	}
	den := n*sxx - sx*sx
	if den == 0 {
		return 0
	}
	return (n*sxy - sx*sy) / den
}

func (e *Evaluator) certItems(ctx context.Context, r store.AlertRule, now time.Time) []item {
	if e.Certs == nil {
		return nil
	}
	list, err := e.Certs.Expiries(ctx)
	if err != nil {
		log.Printf("alertas: lendo certificados: %v", err)
		return nil
	}
	var out []item
	for _, c := range list {
		if r.Target != "" && r.Target != c.App && r.Target != "app:"+c.App {
			continue
		}
		days := c.NotAfter.Sub(now).Hours() / 24
		out = append(out, item{rule: r, target: "app:" + c.App, name: c.App, kind: "app", label: c.Domain,
			res: result{data: true, value: days, violating: compare(r.Op, days, r.Threshold)}})
	}
	return out
}

// fetch reads one collected series and keeps the points inside the window.
func (e *Evaluator) fetch(ctx context.Context, target, name, label string, d time.Duration, now time.Time) []Point {
	pts, err := e.Source.Window(ctx, target, name, label, d)
	if err != nil {
		log.Printf("alertas: lendo %s de %s: %v", name, target, err)
		return nil
	}
	cut := now.Add(-d - coverageSlack).Unix()
	out := pts[:0:0]
	for _, p := range pts {
		if p.TS >= cut && p.TS <= now.Unix()+60 {
			out = append(out, p)
		}
	}
	slices.SortFunc(out, func(a, b Point) int { return int(a.TS - b.TS) })
	return out
}

// derived maps a derived metric to its numerator and denominator series.
var derived = map[string][2]string{
	"fs.pct":        {"fs.used", "fs.total"},
	"mem.avail_pct": {"mem.available", "mem.total"},
	"swap.pct":      {"swap.used", "swap.total"},
	"mem.limit_pct": {"mem.used", "mem.limit"},
}

func (e *Evaluator) series(ctx context.Context, target, metric, label string, d time.Duration, now time.Time) []Point {
	pair, ok := derived[metric]
	if !ok {
		return e.fetch(ctx, target, metric, label, d, now)
	}
	num := e.fetch(ctx, target, pair[0], label, d, now)
	den := e.fetch(ctx, target, pair[1], label, d+time.Minute, now)
	div := map[int64]float64{}
	for _, p := range den {
		div[p.TS] = p.Avg
	}
	var out []Point
	for _, p := range num {
		dv, ok := div[p.TS]
		if !ok { // a slower series (the total) may sit on another timestamp: use the latest before it
			for _, q := range den {
				if q.TS <= p.TS {
					dv, ok = q.Avg, true
				}
			}
		}
		if !ok || dv <= 0 {
			continue
		}
		out = append(out, Point{TS: p.TS, Avg: 100 * p.Avg / dv, Max: 100 * p.Max / dv})
	}
	return out
}

func compare(op string, v, th float64) bool {
	if op == "<" {
		return v < th
	}
	return v > th
}

// OnEvent feeds the events the panel already records. An OOM of an app opens (or keeps open) the
// alert of the matching rules; the message itself is NOT sent here, the event notifier already
// delivers the oom topic, so nobody is told twice.
func (e *Evaluator) OnEvent(ev store.Event) {
	if ev.Topic != store.TopicOOM {
		return
	}
	now := e.now()
	for _, r := range e.Store.ListAlertRules() {
		if !r.Enabled || r.Kind != KindOOM {
			continue
		}
		if r.Target != "" && r.Target != ev.Resource && r.Target != "app:"+ev.Resource && r.Target != "db:"+ev.Resource {
			continue
		}
		target := "app:" + ev.Resource
		if _, isApp := e.Store.Get(ev.Resource); !isApp {
			if _, isDB := e.Store.GetDatabase(ev.Resource); isDB {
				target = "db:" + ev.Resource
			}
		}
		msg := "Sem memória: " + ev.Resource + " foi encerrada por falta de memória" + e.link(target, ev.Resource)
		found := false
		for _, a := range e.Store.OpenAlerts() {
			if a.RuleID == r.ID && a.Target == target {
				_ = e.Store.UpdateAlert(a.ID, a.Value+1, msg, now.Unix())
				found = true
			}
		}
		if !found {
			_, _ = e.Store.OpenAlert(store.Alert{RuleID: r.ID, RuleName: r.Name, Severity: r.Severity, Target: target, Metric: "oom",
				Value: 1, Started: now.Unix(), LastNotified: now.Unix(), Message: msg})
		}
	}
}

func (e *Evaluator) fire(ctx context.Context, it item, now time.Time) {
	msg := e.message(it, now, now)
	a := store.Alert{RuleID: it.rule.ID, RuleName: it.rule.Name, Severity: it.rule.Severity, Target: it.target, Metric: it.rule.Metric,
		Label: it.label, Value: it.res.value, Threshold: it.rule.Threshold, Started: now.Unix(), LastNotified: now.Unix(), Message: msg}
	if _, err := e.Store.OpenAlert(a); err != nil {
		log.Printf("alertas: gravando alerta: %v", err)
		return
	}
	e.notify(ctx, it.rule, it.name, TopicFiring, level(it.rule.Severity), msg, now)
}

func (e *Evaluator) refresh(ctx context.Context, it item, cur store.Alert, now time.Time) {
	started := time.Unix(cur.Started, 0)
	msg := e.message(it, started, now)
	last := cur.LastNotified
	if now.Sub(time.Unix(cur.LastNotified, 0)) >= renotifyEvery(it.rule.Severity) {
		e.notify(ctx, it.rule, it.name, TopicFiring, level(it.rule.Severity), msg+" (ainda ativo)", now)
		last = now.Unix()
	}
	_ = e.Store.UpdateAlert(cur.ID, it.res.value, msg, last)
}

func (e *Evaluator) resolve(ctx context.Context, r store.AlertRule, cur store.Alert, now time.Time, tell bool) {
	if err := e.Store.ResolveAlert(cur.ID, now.Unix()); err != nil {
		return
	}
	if !tell {
		return
	}
	msg := fmt.Sprintf("Resolvido: %s em %s%s (durou %s)", cur.RuleName, targetName(cur.Target), labelSuffix(cur.Label), humanDuration(now.Sub(time.Unix(cur.Started, 0))))
	e.notify(ctx, r, targetName(cur.Target), TopicResolved, "info", msg, now)
}

func renotifyEvery(sev string) time.Duration {
	if sev == "critical" {
		return RenotifyCritical
	}
	return RenotifyWarn
}

func level(sev string) string {
	if sev == "critical" {
		return "error"
	}
	return "warn"
}

func (e *Evaluator) notify(ctx context.Context, r store.AlertRule, app, topic, lvl, msg string, now time.Time) {
	if e.Send == nil {
		return
	}
	cctx, cancel := context.WithTimeout(ctx, notifyCallTimeout)
	defer cancel()
	if err := e.Send(cctx, r.Channels, notify.Event{Topic: topic, Level: lvl, App: app, Message: msg, Time: now}); err != nil {
		log.Printf("alertas: aviso de %q: %v", r.Name, err)
	}
}

func targetName(id string) string {
	if id == "host:local" {
		return "Este servidor" // the same words as the screens
	}
	if _, n, ok := strings.Cut(id, ":"); ok {
		return n
	}
	return id
}

func labelSuffix(l string) string {
	if l == "" {
		return ""
	}
	return " (" + l + ")"
}

// message is the short text of an alert: what happened, the value, the limit, since when, where to look.
func (e *Evaluator) message(it item, since, now time.Time) string {
	r := it.rule
	var what string
	switch r.Kind {
	case KindOffline:
		what = fmt.Sprintf("o servidor %s está sem contato há %s (limite: %s)", it.name, humanDuration(time.Duration(it.res.value)*time.Second), humanDuration(time.Duration(r.ForSeconds)*time.Second))
	case KindDiskFill:
		what = fmt.Sprintf("o disco %s de %s deve encher em cerca de %s (aviso com menos de %s)", it.label, it.name, humanDuration(time.Duration(it.res.value*float64(time.Hour))), humanDuration(time.Duration(r.Threshold*float64(time.Hour))))
	case KindCert:
		what = fmt.Sprintf("o certificado de %s vence em %.0f dias (aviso com menos de %.0f)", it.label, math.Max(it.res.value, 0), r.Threshold)
	case KindRestartLoop:
		what = fmt.Sprintf("%s reiniciou %.0f vezes em %s (limite: %.0f)", it.name, it.res.value, humanDuration(time.Duration(r.ForSeconds)*time.Second), r.Threshold)
	default:
		word := "acima de"
		if r.Op == "<" {
			word = "abaixo de"
		}
		what = fmt.Sprintf("%s%s está em %s, %s %s", it.name, labelSuffix(it.label), format(r.Metric, it.res.value), word, format(r.Metric, r.Threshold))
		if r.ForSeconds > 0 {
			what += " há " + humanDuration(time.Duration(r.ForSeconds)*time.Second)
		}
	}
	out := fmt.Sprintf("%s: %s. Desde %s.", r.Name, what, since.Format("02/01 15:04"))
	return out + e.link(it.target, it.name)
}

// link is " Veja: <address>" when the panel has a domain, "" otherwise.
func (e *Evaluator) link(target, name string) string {
	if e.BaseURL == nil {
		return ""
	}
	base := strings.TrimRight(e.BaseURL(), "/")
	if base == "" {
		return ""
	}
	kind, _, _ := strings.Cut(target, ":")
	switch kind {
	case "app":
		return " Veja: " + base + "/apps/" + name + "/"
	case "db":
		return " Veja: " + base + "/databases/" + name + "/"
	}
	return " Veja: " + base + "/servers/" + name + "/"
}

func format(metric string, v float64) string {
	switch {
	case strings.HasSuffix(metric, "_pct") || strings.HasSuffix(metric, ".pct") || strings.HasPrefix(metric, "cpu") || strings.HasPrefix(metric, "psi.") || metric == "disk.busy":
		return fmt.Sprintf("%.1f%%", v)
	case strings.HasPrefix(metric, "mem.") || strings.HasPrefix(metric, "swap.") || strings.HasPrefix(metric, "fs."):
		return humanBytes(v)
	case strings.HasPrefix(metric, "net.") || strings.HasPrefix(metric, "disk.") || strings.HasPrefix(metric, "io."):
		return humanBytes(v) + "/s"
	}
	return fmt.Sprintf("%.1f", v)
}

func humanBytes(v float64) string {
	units := []string{"B", "KB", "MB", "GB", "TB"}
	i := 0
	for v >= 1024 && i < len(units)-1 {
		v /= 1024
		i++
	}
	return fmt.Sprintf("%.1f %s", v, units[i])
}

func humanDuration(d time.Duration) string {
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%d s", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%d min", int(d.Minutes()))
	case d < 48*time.Hour:
		h := int(d.Hours())
		if m := int(d.Minutes()) % 60; m > 0 && h < 10 {
			return fmt.Sprintf("%d h %d min", h, m)
		}
		return fmt.Sprintf("%d h", h)
	}
	return fmt.Sprintf("%d dias", int(d.Hours()/24))
}
