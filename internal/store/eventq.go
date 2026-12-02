package store

import "time"

// LastEvent returns the newest event of a kind and resource ("" matches any resource). The
// activity feed keeps the latest 500 events, so this is a "when did it last happen" answer for
// things that happen often enough to stay in the window (a janitor run, an auto restart).
func (s *Store) LastEvent(kind, resource string) (Event, bool) {
	q := `SELECT ts, kind, resource, message, topic, level FROM events WHERE kind = ?`
	args := []any{kind}
	if resource != "" {
		q += ` AND resource = ?`
		args = append(args, resource)
	}
	var e Event
	var ts int64
	err := s.db.QueryRow(q+` ORDER BY id DESC LIMIT 1`, args...).Scan(&ts, &e.Kind, &e.Resource, &e.Message, &e.Topic, &e.Level)
	if err != nil {
		return Event{}, false
	}
	e.TS = time.Unix(ts, 0)
	return e, true
}

// CountEvents counts the events of a kind and resource since a time; a non-empty message prefix
// narrows it further. It is how counters that must survive a panel restart (restarts per hour of
// an unhealthy container) are kept without a table of their own.
func (s *Store) CountEvents(kind, resource, messagePrefix string, since time.Time) int {
	q := `SELECT COUNT(*) FROM events WHERE kind = ? AND resource = ? AND ts >= ?`
	args := []any{kind, resource, since.Unix()}
	if messagePrefix != "" {
		q += ` AND substr(message, 1, ?) = ?`
		args = append(args, len([]rune(messagePrefix)), messagePrefix)
	}
	var n int
	if err := s.db.QueryRow(q, args...).Scan(&n); err != nil {
		return 0
	}
	return n
}
