package validate

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Backup schedules are stored as one short string:
//
//	off | daily | weekly            legacy, interval based (every 24 h / 7 days)
//	daily@HH:MM                     every day at HH:MM server time
//	weekly@DAY@HH:MM                every week on DAY (sun..sat) at HH:MM
//
// The legacy values stay valid so rows saved by older versions keep working.
var weekdayNames = []string{"sun", "mon", "tue", "wed", "thu", "fri", "sat"}

// BackupSchedule checks a backup schedule string and returns it unchanged.
func BackupSchedule(s string) (string, error) {
	switch s {
	case "off", "daily", "weekly":
		return s, nil
	}
	if _, _, _, ok := parseTimed(s); !ok {
		return "", fmt.Errorf("agendamento inválido")
	}
	return s, nil
}

// parseTimed parses daily@HH:MM (weekday -1) and weekly@DAY@HH:MM.
func parseTimed(s string) (weekday, hour, min int, ok bool) {
	parts := strings.Split(s, "@")
	var hm string
	weekday = -1
	switch {
	case len(parts) == 2 && parts[0] == "daily":
		hm = parts[1]
	case len(parts) == 3 && parts[0] == "weekly":
		for i, n := range weekdayNames {
			if parts[1] == n {
				weekday = i
			}
		}
		if weekday < 0 {
			return 0, 0, 0, false
		}
		hm = parts[2]
	default:
		return 0, 0, 0, false
	}
	if len(hm) != 5 || hm[2] != ':' {
		return 0, 0, 0, false
	}
	for _, i := range []int{0, 1, 3, 4} {
		if hm[i] < '0' || hm[i] > '9' {
			return 0, 0, 0, false
		}
	}
	h, _ := strconv.Atoi(hm[:2])
	m, _ := strconv.Atoi(hm[3:])
	if h > 23 || m > 59 {
		return 0, 0, 0, false
	}
	return weekday, h, m, true
}

// BackupDue reports whether a scheduled backup should run now, given the time
// of the newest backup (zero when none). Legacy daily/weekly keep their
// interval rule; timed schedules are due once the latest slot at or before now
// is newer than the last backup. Anything else (off, invalid) is never due.
func BackupDue(schedule string, last, now time.Time) bool {
	switch schedule {
	case "daily", "weekly":
		interval := 24 * time.Hour
		if schedule == "weekly" {
			interval = 7 * 24 * time.Hour
		}
		return last.IsZero() || now.Sub(last) >= interval-time.Hour
	}
	wd, h, m, ok := parseTimed(schedule)
	if !ok {
		return false
	}
	slot := time.Date(now.Year(), now.Month(), now.Day(), h, m, 0, 0, now.Location())
	if wd >= 0 {
		slot = slot.AddDate(0, 0, -((int(now.Weekday()) - wd + 7) % 7))
	}
	if slot.After(now) {
		if wd >= 0 {
			slot = slot.AddDate(0, 0, -7)
		} else {
			slot = slot.AddDate(0, 0, -1)
		}
	}
	return last.Before(slot)
}
