package dbengine

import (
	"regexp"
	"strings"
	"time"
)

// End-of-life dates of the engine versions the panel offers or finds on servers, as published by
// each project (PostgreSQL versioning policy, MariaDB and MySQL release pages, MongoDB lifecycle
// schedule). The table is code on purpose: it needs no network and changes with the panel's
// releases. Redis and Valkey have no fixed dates (only the latest lines are maintained), so they
// never warn.
var eolDates = map[Kind]map[string]string{
	Postgres: {
		"12": "2024-11-14", "13": "2025-11-13", "14": "2026-11-12", "15": "2027-11-11",
		"16": "2028-11-09", "17": "2029-11-08", "18": "2030-11-14",
	},
	// MariaDB (10.x, 11.x) and MySQL (8.x) share a kind and never share a version number.
	MySQL: {
		"10.3": "2023-05-25", "10.4": "2024-06-18", "10.5": "2025-06-24", "10.6": "2026-07-06", "10.11": "2028-02-16",
		"11.4": "2029-05-19", "11.8": "2028-06-04", "8.0": "2026-04-30", "8.4": "2032-04-30",
	},
	MongoDB: {"4.4": "2024-02-29", "5.0": "2024-10-31", "6.0": "2025-07-31", "7.0": "2027-08-31", "8.0": "2029-10-31"},
}

// eolSoon is how long before the date a version is flagged "soon".
const eolSoon = 180 * 24 * time.Hour

// EOLInfo is the end-of-life state of a version.
type EOLInfo struct {
	Date  string `json:"eol_date,omitempty"` // YYYY-MM-DD, empty when unknown
	State string `json:"eol,omitempty"`      // "ended", "soon" or ""
}

var verPrefixRe = regexp.MustCompile(`^[0-9]+(?:\.[0-9]+)?`)

// eolKey reduces a version to the key of the table: the major for PostgreSQL, major.minor for the
// others (MongoDB "8" is "8.0").
func eolKey(k Kind, version string) string {
	v := verPrefixRe.FindString(strings.TrimSpace(version))
	if v == "" {
		return ""
	}
	major, minor, hasMinor := strings.Cut(v, ".")
	switch k {
	case Postgres:
		return major
	case MongoDB:
		if !hasMinor {
			return major + ".0"
		}
	}
	if !hasMinor {
		return major
	}
	return major + "." + minor
}

// EOLFor looks the version of kind k up in the table at now; zero time means "no state", only the
// date.
func EOLFor(k Kind, version string, now time.Time) EOLInfo {
	date, ok := eolDates[k][eolKey(k, version)]
	if !ok {
		return EOLInfo{}
	}
	info := EOLInfo{Date: date}
	end, err := time.Parse("2006-01-02", date)
	if err != nil || now.IsZero() {
		return info
	}
	switch {
	case !now.Before(end):
		info.State = "ended"
	case end.Sub(now) <= eolSoon:
		info.State = "soon"
	}
	return info
}
