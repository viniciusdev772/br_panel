package validate

import (
	"testing"
	"time"
)

func TestBackupSchedule(t *testing.T) {
	for _, ok := range []string{"off", "daily", "weekly", "daily@03:30", "daily@00:00", "daily@23:59", "weekly@mon@04:05", "weekly@sun@00:00"} {
		if _, err := BackupSchedule(ok); err != nil {
			t.Errorf("%q deveria valer: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "hourly", "daily@24:00", "daily@3:30", "daily@03:60", "weekly@mon", "weekly@xyz@03:00", "daily@03:30;rm -rf /", "daily@03:30\n", "weekly@mon@03:30@x", "daily@aa:bb", "daily@-1:00", "daily@+1:00"} {
		if _, err := BackupSchedule(bad); err == nil {
			t.Errorf("%q deveria falhar", bad)
		}
	}
}

func TestBackupDue(t *testing.T) {
	loc := time.FixedZone("x", -3*3600)
	// 2026-12-03 is a Thursday; 2026-11-30 a Monday.
	at := func(mo time.Month, d, h, m int) time.Time { return time.Date(2026, mo, d, h, m, 0, 0, loc) }
	cases := []struct {
		name      string
		sched     string
		last, now time.Time
		want      bool
	}{
		{"off", "off", time.Time{}, at(12, 3, 12, 0), false},
		{"invalid", "daily@99:00", time.Time{}, at(12, 3, 12, 0), false},
		{"legacy no backup", "daily", time.Time{}, at(12, 3, 12, 0), true},
		{"legacy recent", "daily", at(12, 3, 1, 0), at(12, 3, 12, 0), false},
		{"legacy old", "weekly", at(12, 1, 1, 0), at(12, 10, 12, 0), true},
		{"before slot, yesterday done", "daily@03:00", at(12, 2, 3, 5), at(12, 3, 2, 0), false},
		{"after slot, yesterday done", "daily@03:00", at(12, 2, 3, 5), at(12, 3, 3, 1), true},
		{"after slot, already done", "daily@03:00", at(12, 3, 3, 2), at(12, 3, 9, 0), false},
		{"missed yesterday, before slot", "daily@03:00", at(12, 1, 3, 5), at(12, 3, 2, 0), true},
		{"never", "daily@03:00", time.Time{}, at(12, 3, 2, 0), true},
		{"across month start", "daily@03:00", at(11, 30, 3, 5), at(12, 1, 2, 0), false},
		{"weekly thu slot passed", "weekly@thu@03:00", at(12, 2, 12, 0), at(12, 3, 4, 0), true},
		{"weekly thu done", "weekly@thu@03:00", at(12, 3, 3, 5), at(12, 3, 20, 0), false},
		{"weekly thu before slot, done last week", "weekly@thu@03:00", at(11, 26, 3, 5), at(12, 3, 2, 0), false},
		{"weekly mon done on mon", "weekly@mon@03:00", at(11, 30, 3, 5), at(12, 3, 4, 0), false},
		{"weekly mon done last week", "weekly@mon@03:00", at(11, 23, 3, 5), at(12, 3, 4, 0), true},
		{"weekly fri not yet", "weekly@fri@03:00", at(11, 27, 3, 5), at(12, 3, 4, 0), false},
	}
	for _, c := range cases {
		if got := BackupDue(c.sched, c.last, c.now); got != c.want {
			t.Errorf("%s: BackupDue(%q) = %v, quer %v", c.name, c.sched, got, c.want)
		}
	}
}
