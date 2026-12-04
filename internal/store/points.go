package store

import (
	"database/sql"
	"math"
	"strings"
	"time"
)

// Monitoring points are kept in tiers: the newest readings at full resolution and older ones
// compacted into coarser buckets, each bucket holding the average and the maximum of what it
// replaced (docs: monitoramento). The old `metrics` table stays for the autoscaler.
const (
	// TierCount is the number of tiers: 0 = 15 s, 1 = 1 min, 2 = 5 min, 3 = 1 h.
	TierCount = 4
	// MaxQueryPoints is the most points QuerySeries returns for one series.
	MaxQueryPoints = 720
)

// TierStep is the bucket size of each tier in seconds and TierKeep how long it is kept.
var (
	TierStep = [TierCount]int64{15, 60, 300, 3600}
	TierKeep = [TierCount]time.Duration{24 * time.Hour, 7 * 24 * time.Hour, 30 * 24 * time.Hour, 365 * 24 * time.Hour}
)

// Sample is one reading to record: Target is "host:local", "host:<server>", "app:<name>" or
// "db:<name>"; Label tells apart the series of one name (a mount point, an interface).
type Sample struct {
	Target string
	Name   string
	Label  string
	Value  float64
}

// SeriesPoint is one bucket of a series: unix seconds, average and maximum.
type SeriesPoint struct {
	TS  int64   `json:"ts"`
	Avg float64 `json:"avg"`
	Max float64 `json:"max"`
}

// SeriesData is one series of a query.
type SeriesData struct {
	Name   string
	Label  string
	Points []SeriesPoint
}

// Latest is the newest reading of a series.
type Latest struct {
	Target string
	Name   string
	Label  string
	TS     int64
	Value  float64
}

func seriesKey(target, name, label string) string { return target + "\x00" + name + "\x00" + label }

// seriesID returns the id of a series, creating it. tx may be nil only when no transaction is open.
func (s *Store) seriesID(tx *sql.Tx, target, name, label string) (int64, error) {
	key := seriesKey(target, name, label)
	if v, ok := s.seriesIDs.Load(key); ok {
		return v.(int64), nil
	}
	if _, err := tx.Exec(`INSERT OR IGNORE INTO series (target, name, label) VALUES (?, ?, ?)`, target, name, label); err != nil {
		return 0, err
	}
	var id int64
	if err := tx.QueryRow(`SELECT id FROM series WHERE target = ? AND name = ? AND label = ?`, target, name, label).Scan(&id); err != nil {
		return 0, err
	}
	s.seriesIDs.Store(key, id)
	return id, nil
}

// InsertSamples records readings taken at ts (unix seconds) in the finest tier, in one transaction.
func (s *Store) InsertSamples(ts int64, samples []Sample) (err error) {
	defer func() {
		if err != nil { // series created in a rolled-back transaction do not exist
			s.seriesIDs.Clear()
		}
	}()
	if len(samples) == 0 {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmt, err := tx.Prepare(`INSERT OR REPLACE INTO points (series, tier, ts, avg, max) VALUES (?, 0, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, sm := range samples {
		id, err := s.seriesID(tx, sm.Target, sm.Name, sm.Label)
		if err != nil {
			return err
		}
		if _, err := stmt.Exec(id, ts, scaled(sm.Value), scaled(sm.Value)); err != nil {
			return err
		}
	}
	err = tx.Commit()
	if err != nil {
		// The ids cached during a failed transaction may not exist.
		s.seriesIDs.Clear()
	}
	return err
}

// QuerySeries returns the named series of a target between from and to (unix seconds), from the
// finest tier that still holds from, regrouped so each series has at most MaxQueryPoints. step is
// the bucket size in seconds. Unknown names simply give no series.
func (s *Store) QuerySeries(target string, names []string, from, to int64, now time.Time) (series []SeriesData, step int64) {
	if len(names) == 0 || to <= from {
		return nil, 0
	}
	tier := TierCount - 1
	for t := 0; t < TierCount; t++ {
		if now.Add(-TierKeep[t]).Unix() <= from {
			tier = t
			break
		}
	}
	step = TierStep[tier]
	if want := (to - from + MaxQueryPoints - 1) / MaxQueryPoints; want > step {
		step = (want + TierStep[tier] - 1) / TierStep[tier] * TierStep[tier]
	}
	args := []any{step, step, target}
	marks := make([]string, len(names))
	for i, n := range names {
		marks[i] = "?"
		args = append(args, n)
	}
	args = append(args, tier, from, to, step)
	rows, err := s.db.Query(`SELECT s.name, s.label, (p.ts / ?) * ?, AVG(p.avg) / 100.0, MAX(p.max) / 100.0
		FROM series s JOIN points p ON p.series = s.id
		WHERE s.target = ? AND s.name IN (`+strings.Join(marks, ",")+`) AND p.tier = ? AND p.ts >= ? AND p.ts <= ?
		GROUP BY s.id, p.ts / ? ORDER BY s.name, s.label, 3`, args...)
	if err != nil {
		return nil, step
	}
	defer rows.Close()
	for rows.Next() {
		var name, label string
		var p SeriesPoint
		if rows.Scan(&name, &label, &p.TS, &p.Avg, &p.Max) != nil {
			continue
		}
		if n := len(series); n == 0 || series[n-1].Name != name || series[n-1].Label != label {
			series = append(series, SeriesData{Name: name, Label: label})
		}
		series[len(series)-1].Points = append(series[len(series)-1].Points, p)
	}
	return series, step
}

// Window returns the raw points (average and maximum per bucket) of one series over the last d,
// ending now, oldest first: the reading interface of the alert evaluator. It uses the finest
// tier that still holds the whole window, so windows up to 24 h have 15 s resolution.
func (s *Store) Window(target, name, label string, d time.Duration) []SeriesPoint {
	return s.WindowAt(time.Now(), target, name, label, d)
}

// WindowAt is Window ending at now.
func (s *Store) WindowAt(now time.Time, target, name, label string, d time.Duration) []SeriesPoint {
	tier := TierCount - 1
	for t := 0; t < TierCount; t++ {
		if d <= TierKeep[t] {
			tier = t
			break
		}
	}
	rows, err := s.db.Query(`SELECT p.ts, p.avg / 100.0, p.max / 100.0 FROM series s JOIN points p ON p.series = s.id
		WHERE s.target = ? AND s.name = ? AND s.label = ? AND p.tier = ? AND p.ts >= ? AND p.ts <= ? ORDER BY p.ts`,
		target, name, label, tier, now.Add(-d).Unix(), now.Unix())
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []SeriesPoint
	for rows.Next() {
		var p SeriesPoint
		if rows.Scan(&p.TS, &p.Avg, &p.Max) == nil {
			out = append(out, p)
		}
	}
	return out
}

// LatestSamples returns the newest finest-tier reading of every series that has one at or after
// since (unix seconds), for every target.
func (s *Store) LatestSamples(since int64) []Latest {
	rows, err := s.db.Query(`SELECT s.target, s.name, s.label, p.ts, p.avg / 100.0 FROM series s
		JOIN points p ON p.series = s.id AND p.tier = 0
		AND p.ts = (SELECT MAX(ts) FROM points WHERE series = s.id AND tier = 0 AND ts >= ?)
		ORDER BY s.target, s.name, s.label`, since)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []Latest
	for rows.Next() {
		var l Latest
		if rows.Scan(&l.Target, &l.Name, &l.Label, &l.TS, &l.Value) == nil {
			out = append(out, l)
		}
	}
	return out
}

// SeriesTargets lists every target that ever recorded a point (and still has series).
func (s *Store) SeriesTargets() []string {
	rows, err := s.db.Query(`SELECT DISTINCT target FROM series ORDER BY target`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var t string
		if rows.Scan(&t) == nil {
			out = append(out, t)
		}
	}
	return out
}

// CompactPoints rolls closed buckets of each tier into the next one (1 min from 15 s, 5 min from
// 1 min, 1 h from 5 min) and deletes what is past its tier's retention. It is idempotent: the
// last closed bucket is rebuilt every time, so a point that arrived late still counts. The
// first call after a start covers everything the source tier still holds.
func (s *Store) CompactPoints(now time.Time) error {
	s.compactMu.Lock()
	defer s.compactMu.Unlock()
	for t := 1; t < TierCount; t++ {
		size := TierStep[t]
		end := now.Unix() / size * size
		start := s.compactedTo[t] - size
		if s.compactedTo[t] == 0 {
			start = now.Add(-TierKeep[t-1]).Unix()
		}
		start = start / size * size
		if end <= start {
			continue
		}
		if _, err := s.db.Exec(`INSERT OR REPLACE INTO points (series, tier, ts, avg, max)
			SELECT series, ?, (ts / ?) * ?, CAST(ROUND(AVG(avg)) AS INTEGER), MAX(max) FROM points
			WHERE tier = ? AND ts >= ? AND ts < ? GROUP BY series, ts / ?`, t, size, size, t-1, start, end, size); err != nil {
			return err
		}
		s.compactedTo[t] = end
	}
	for t := 0; t < TierCount; t++ {
		if _, err := s.db.Exec(`DELETE FROM points WHERE tier = ? AND ts < ?`, t, now.Add(-TierKeep[t]).Unix()); err != nil {
			return err
		}
	}
	return nil
}

// deleteTargetPoints removes every series of a target (inside tx when given).
func (s *Store) deleteTargetPoints(tx *sql.Tx, target string) error {
	if _, err := tx.Exec(`DELETE FROM points WHERE series IN (SELECT id FROM series WHERE target = ?)`, target); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM series WHERE target = ?`, target); err != nil {
		return err
	}
	s.seriesIDs.Range(func(k, _ any) bool {
		if strings.HasPrefix(k.(string), target+"\x00") {
			s.seriesIDs.Delete(k)
		}
		return true
	})
	return nil
}

// DeleteTargetPoints removes the monitoring history of a target (a deleted app, database or server).
func (s *Store) DeleteTargetPoints(target string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := s.deleteTargetPoints(tx, target); err != nil {
		return err
	}
	return tx.Commit()
}

// scaled stores a value as hundredths in an integer column (readings keep two decimals).
func scaled(v float64) int64 { return int64(math.Round(v * 100)) }
