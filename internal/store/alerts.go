package store

import (
	"database/sql"
	"errors"
	"strconv"
	"strings"
)

// MaxAlertRules bounds the rules a panel keeps; MaxAlertHistory the resolved alerts it remembers.
const (
	MaxAlertRules   = 200
	MaxAlertHistory = 500
)

// AlertRule says when to raise an alert. Target "" means every target of TargetKind. Channels
// holds notification channel ids; empty means all of them. BuiltinKey is set on the shipped
// defaults (restorable), "" on rules the admin made.
type AlertRule struct {
	ID         int64   `json:"id"`
	BuiltinKey string  `json:"-"`
	Name       string  `json:"name"`
	Kind       string  `json:"kind"` // threshold | disk_fill | offline | cert | restart_loop | oom
	TargetKind string  `json:"target_kind"`
	Target     string  `json:"target"`
	Metric     string  `json:"metric"`
	Label      string  `json:"label"`
	Op         string  `json:"op"`
	Threshold  float64 `json:"threshold"`
	ForSeconds int     `json:"for_seconds"`
	Severity   string  `json:"severity"` // warn | critical
	Channels   []int64 `json:"channels"`
	Enabled    bool    `json:"enabled"`
	Builtin    bool    `json:"builtin"`
}

// Alert is one occurrence of a rule: active while Resolved is nil.
type Alert struct {
	ID           int64   `json:"id"`
	RuleID       int64   `json:"rule_id"`
	RuleName     string  `json:"rule_name"`
	Severity     string  `json:"severity"`
	Target       string  `json:"target"`
	Metric       string  `json:"metric"`
	Label        string  `json:"label"`
	Value        float64 `json:"value"`
	Threshold    float64 `json:"threshold"`
	Started      int64   `json:"started"`
	Resolved     *int64  `json:"resolved"` // unix seconds; null while active
	LastNotified int64   `json:"-"`
	Message      string  `json:"message"`
}

const alertRuleCols = `id, builtin_key, name, kind, target_kind, target, metric, label, op, threshold, for_seconds, severity, channels, enabled`

func scanAlertRule(r rowScanner) (AlertRule, error) {
	var a AlertRule
	var ch string
	var en int64
	if err := r.Scan(&a.ID, &a.BuiltinKey, &a.Name, &a.Kind, &a.TargetKind, &a.Target, &a.Metric, &a.Label, &a.Op, &a.Threshold, &a.ForSeconds, &a.Severity, &ch, &en); err != nil {
		return a, err
	}
	a.Enabled, a.Builtin = en != 0, a.BuiltinKey != ""
	a.Channels = []int64{}
	for _, p := range splitList(ch) {
		if n, err := strconv.ParseInt(p, 10, 64); err == nil {
			a.Channels = append(a.Channels, n)
		}
	}
	return a, nil
}

func joinIDs(ids []int64) string {
	p := make([]string, len(ids))
	for i, n := range ids {
		p[i] = strconv.FormatInt(n, 10)
	}
	return strings.Join(p, ",")
}

// ListAlertRules returns every rule, by id.
func (s *Store) ListAlertRules() []AlertRule {
	rows, err := s.db.Query(`SELECT ` + alertRuleCols + ` FROM alert_rules ORDER BY id`)
	if err != nil {
		return []AlertRule{}
	}
	defer rows.Close()
	out := []AlertRule{}
	for rows.Next() {
		if a, err := scanAlertRule(rows); err == nil {
			out = append(out, a)
		}
	}
	return out
}

// GetAlertRule returns the rule with this id.
func (s *Store) GetAlertRule(id int64) (AlertRule, bool) {
	a, err := scanAlertRule(s.db.QueryRow(`SELECT `+alertRuleCols+` FROM alert_rules WHERE id = ?`, id))
	return a, err == nil
}

// AddAlertRule inserts a rule and returns its id.
func (s *Store) AddAlertRule(a AlertRule) (int64, error) {
	res, err := s.db.Exec(`INSERT INTO alert_rules (builtin_key, name, kind, target_kind, target, metric, label, op, threshold, for_seconds, severity, channels, enabled)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		a.BuiltinKey, a.Name, a.Kind, a.TargetKind, a.Target, a.Metric, a.Label, a.Op, a.Threshold, a.ForSeconds, a.Severity, joinIDs(a.Channels), b2i(a.Enabled))
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// UpdateAlertRule rewrites a rule (the builtin key stays). ErrNotFound when it does not exist.
func (s *Store) UpdateAlertRule(a AlertRule) error {
	res, err := s.db.Exec(`UPDATE alert_rules SET name=?, kind=?, target_kind=?, target=?, metric=?, label=?, op=?, threshold=?, for_seconds=?, severity=?, channels=?, enabled=? WHERE id=?`,
		a.Name, a.Kind, a.TargetKind, a.Target, a.Metric, a.Label, a.Op, a.Threshold, a.ForSeconds, a.Severity, joinIDs(a.Channels), b2i(a.Enabled), a.ID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// SetAlertRuleEnabled turns a rule on or off.
func (s *Store) SetAlertRuleEnabled(id int64, on bool) error {
	res, err := s.db.Exec(`UPDATE alert_rules SET enabled = ? WHERE id = ?`, b2i(on), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// DeleteAlertRule removes a rule and closes its active alerts.
func (s *Store) DeleteAlertRule(id int64) error {
	if _, err := s.db.Exec(`DELETE FROM alert_rules WHERE id = ?`, id); err != nil {
		return err
	}
	_, err := s.db.Exec(`UPDATE alerts SET resolved = strftime('%s','now') WHERE rule_id = ? AND resolved = 0`, id)
	return err
}

// AlertMeta reads a small bookkeeping value of the alerts package ("" when unset).
func (s *Store) AlertMeta(key string) string {
	var v string
	if err := s.db.QueryRow(`SELECT value FROM alert_meta WHERE key = ?`, key).Scan(&v); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return ""
	}
	return v
}

// SetAlertMeta stores a bookkeeping value.
func (s *Store) SetAlertMeta(key, value string) error {
	_, err := s.db.Exec(`INSERT INTO alert_meta (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, value)
	return err
}

const alertCols = `id, rule_id, rule_name, severity, target, metric, label, value, threshold, started, resolved, last_notified, message`

func scanAlert(r rowScanner) (Alert, error) {
	var a Alert
	var res int64
	if err := r.Scan(&a.ID, &a.RuleID, &a.RuleName, &a.Severity, &a.Target, &a.Metric, &a.Label, &a.Value, &a.Threshold, &a.Started, &res, &a.LastNotified, &a.Message); err != nil {
		return a, err
	}
	if res != 0 {
		a.Resolved = &res
	}
	return a, nil
}

// OpenAlerts returns the active alerts, newest first.
func (s *Store) OpenAlerts() []Alert {
	return s.queryAlerts(`SELECT ` + alertCols + ` FROM alerts WHERE resolved = 0 ORDER BY started DESC, id DESC`)
}

// AlertHistory returns the latest resolved alerts, newest first.
func (s *Store) AlertHistory(limit int) []Alert {
	return s.queryAlerts(`SELECT `+alertCols+` FROM alerts WHERE resolved != 0 ORDER BY resolved DESC, id DESC LIMIT ?`, limit)
}

func (s *Store) queryAlerts(q string, args ...any) []Alert {
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return []Alert{}
	}
	defer rows.Close()
	out := []Alert{}
	for rows.Next() {
		if a, err := scanAlert(rows); err == nil {
			out = append(out, a)
		}
	}
	return out
}

// OpenAlert inserts an active alert and returns its id.
func (s *Store) OpenAlert(a Alert) (int64, error) {
	res, err := s.db.Exec(`INSERT INTO alerts (rule_id, rule_name, severity, target, metric, label, value, threshold, started, resolved, last_notified, message)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 0, ?, ?)`,
		a.RuleID, a.RuleName, a.Severity, a.Target, a.Metric, a.Label, a.Value, a.Threshold, a.Started, a.LastNotified, a.Message)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// UpdateAlert refreshes the value, message and last notification time of an active alert.
func (s *Store) UpdateAlert(id int64, value float64, message string, lastNotified int64) error {
	_, err := s.db.Exec(`UPDATE alerts SET value = ?, message = ?, last_notified = ? WHERE id = ?`, value, message, lastNotified, id)
	return err
}

// ResolveAlert closes an alert at ts (unix seconds) and trims the history.
func (s *Store) ResolveAlert(id, ts int64) error {
	if _, err := s.db.Exec(`UPDATE alerts SET resolved = ? WHERE id = ? AND resolved = 0`, ts, id); err != nil {
		return err
	}
	_, _ = s.db.Exec(`DELETE FROM alerts WHERE resolved != 0 AND id <= (SELECT MAX(id) FROM alerts) - ?`, MaxAlertHistory)
	return nil
}
