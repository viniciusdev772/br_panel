// Package cron parses five-field cron expressions and finds the next time they match. It is a leaf
// (standard library only).
//
// Supported: `*`, lists (`1,15`), ranges (`1-5`), steps (`*/10`, `0-30/5`, `5/15`), month names
// (jan..dec), weekday names (sun..sat, 0 and 7 are Sunday) and the macros @yearly, @annually,
// @monthly, @weekly, @daily, @midnight and @hourly. When both the day of the month and the day of
// the week are restricted, a day matching either one runs the job (Vixie cron).
//
// Expressions are evaluated on the wall clock of the location of the time given to Next. Around
// daylight saving changes that means: a wall time that does not exist (the hour skipped in spring)
// runs once, right after the jump; a wall time that happens twice (autumn) runs only on its first
// occurrence. A job never runs twice for one match.
package cron

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Schedule is a parsed expression.
type Schedule struct {
	min, hour, dom, month, dow uint64
	domStar, dowStar           bool
	expr                       string
}

type bounds struct {
	name     string
	lo, hi   int
	names    []string // index i is value lo+i
	allowSun bool     // 7 means 0 (weekday)
}

var (
	minB   = bounds{name: "minuto", lo: 0, hi: 59}
	hourB  = bounds{name: "hora", lo: 0, hi: 23}
	domB   = bounds{name: "dia do mês", lo: 1, hi: 31}
	monthB = bounds{name: "mês", lo: 1, hi: 12, names: []string{"jan", "feb", "mar", "apr", "may", "jun", "jul", "aug", "sep", "oct", "nov", "dec"}}
	dowB   = bounds{name: "dia da semana", lo: 0, hi: 7, names: []string{"sun", "mon", "tue", "wed", "thu", "fri", "sat"}, allowSun: true}
)

var macros = map[string]string{
	"@yearly": "0 0 1 1 *", "@annually": "0 0 1 1 *", "@monthly": "0 0 1 * *",
	"@weekly": "0 0 * * 0", "@daily": "0 0 * * *", "@midnight": "0 0 * * *", "@hourly": "0 * * * *",
}

// Parse reads a five-field expression or one of the macros.
func Parse(expr string) (Schedule, error) {
	orig := strings.TrimSpace(expr)
	e := strings.ToLower(orig)
	if strings.HasPrefix(e, "@") {
		m, ok := macros[e]
		if !ok {
			return Schedule{}, fmt.Errorf("atalho %q desconhecido (use @hourly, @daily, @weekly, @monthly ou @yearly)", orig)
		}
		e = m
	}
	f := strings.Fields(e)
	if len(f) != 5 {
		return Schedule{}, fmt.Errorf("a agenda precisa de 5 campos (minuto hora dia-do-mês mês dia-da-semana), recebi %d", len(f))
	}
	var s Schedule
	var err error
	if s.min, err = parseField(f[0], minB); err != nil {
		return Schedule{}, err
	}
	if s.hour, err = parseField(f[1], hourB); err != nil {
		return Schedule{}, err
	}
	if s.dom, err = parseField(f[2], domB); err != nil {
		return Schedule{}, err
	}
	if s.month, err = parseField(f[3], monthB); err != nil {
		return Schedule{}, err
	}
	if s.dow, err = parseField(f[4], dowB); err != nil {
		return Schedule{}, err
	}
	if s.dow&(1<<7) != 0 { // 7 = Sunday
		s.dow = s.dow&^(1<<7) | 1
	}
	s.domStar, s.dowStar = strings.HasPrefix(f[2], "*"), strings.HasPrefix(f[4], "*")
	s.expr = orig
	// Reject what can never run (31 of February): look one leap cycle ahead.
	if s.Next(time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)).IsZero() {
		return Schedule{}, errors.New("a agenda nunca dispara (por exemplo, 30 de fevereiro)")
	}
	return s, nil
}

// String is the expression as it was written.
func (s Schedule) String() string { return s.expr }

func parseField(f string, b bounds) (uint64, error) {
	var set uint64
	for _, part := range strings.Split(f, ",") {
		if part == "" {
			return 0, fmt.Errorf("campo de %s vazio ou com vírgula sobrando", b.name)
		}
		rng, stepS, hasStep := strings.Cut(part, "/")
		step := 1
		if hasStep {
			n, err := strconv.Atoi(stepS)
			if err != nil || n < 1 {
				return 0, fmt.Errorf("passo inválido %q no campo de %s", stepS, b.name)
			}
			step = n
		}
		lo, hi := b.lo, b.hi
		if b.allowSun {
			hi = 6 // "*" covers 0-6; 7 only when written
		}
		switch {
		case rng == "*":
		case strings.Contains(rng, "-"):
			a, z, _ := strings.Cut(rng, "-")
			var err error
			if lo, err = value(a, b); err != nil {
				return 0, err
			}
			if hi, err = value(z, b); err != nil {
				return 0, err
			}
			if lo > hi {
				return 0, fmt.Errorf("intervalo %q invertido no campo de %s", rng, b.name)
			}
		default:
			v, err := value(rng, b)
			if err != nil {
				return 0, err
			}
			lo, hi = v, v
			if hasStep { // "5/15" = from 5 to the end
				hi = b.hi
			}
		}
		for v := lo; v <= hi; v += step {
			set |= 1 << uint(v)
		}
	}
	return set, nil
}

func value(s string, b bounds) (int, error) {
	for i, n := range b.names {
		if s == n {
			return b.lo + i, nil
		}
	}
	v, err := strconv.Atoi(s)
	if err != nil || strings.ContainsAny(s, "+- ") {
		return 0, fmt.Errorf("valor %q inválido no campo de %s", s, b.name)
	}
	if v < b.lo || v > b.hi {
		return 0, fmt.Errorf("%s fora do limite: %d (de %d a %d)", b.name, v, b.lo, b.hi)
	}
	return v, nil
}

func has(set uint64, v int) bool { return set&(1<<uint(v)) != 0 }

// dayOK is Vixie cron's rule: when either day field starts with "*" both must match (a plain "*"
// matches every day, but "*/2" still restricts); only when both are restricted does either one do.
func (s Schedule) dayOK(t time.Time) bool {
	d, w := has(s.dom, t.Day()), has(s.dow, int(t.Weekday()))
	if s.domStar || s.dowStar {
		return d && w
	}
	return d || w
}

// Next returns the first matching minute strictly after t, in t's location (the zero Time when
// none exists in the next eight years).
func (s Schedule) Next(t time.Time) time.Time {
	loc := t.Location()
	// Walk the calendar as plain wall-clock numbers (UTC has no daylight saving), then map the
	// answer back to an instant.
	w := time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), 0, 0, time.UTC)
	for range 4 { // a mapped answer that is not after t (autumn repeat) asks for the next one
		w = s.nextWall(w)
		if w.IsZero() {
			return time.Time{}
		}
		abs := resolve(w, loc)
		if abs.After(t) {
			return abs
		}
	}
	return time.Time{}
}

// nextWall is the first matching wall-clock minute strictly after w.
func (s Schedule) nextWall(w time.Time) time.Time {
	limit := w.AddDate(8, 0, 0)
	t := w.Add(time.Minute) // already minute-aligned
	for t.Before(limit) {
		switch {
		case !has(s.month, int(t.Month())):
			t = time.Date(t.Year(), t.Month()+1, 1, 0, 0, 0, 0, time.UTC)
		case !s.dayOK(t):
			t = time.Date(t.Year(), t.Month(), t.Day()+1, 0, 0, 0, 0, time.UTC)
		case !has(s.hour, t.Hour()):
			t = time.Date(t.Year(), t.Month(), t.Day(), t.Hour()+1, 0, 0, 0, time.UTC)
		case !has(s.min, t.Minute()):
			t = t.Add(time.Minute)
		default:
			return t
		}
	}
	return time.Time{}
}

// resolve maps a wall-clock minute to an instant in loc. A wall time that does not exist (the hour
// skipped by a spring-forward change) maps to the first instant after the jump.
func resolve(w time.Time, loc *time.Location) time.Time {
	abs := time.Date(w.Year(), w.Month(), w.Day(), w.Hour(), w.Minute(), 0, 0, loc)
	wall := time.Date(abs.Year(), abs.Month(), abs.Day(), abs.Hour(), abs.Minute(), 0, 0, time.UTC)
	if wall.Equal(w) {
		return abs
	}
	// Go used the offset from before the jump: shift by the missing wall time, then step back to
	// the instant where the offset changed.
	abs = abs.Add(w.Sub(wall))
	_, off := abs.Zone()
	for range 26 * 60 {
		p := abs.Add(-time.Minute)
		if _, o := p.Zone(); o != off {
			break
		}
		abs = p
	}
	return abs
}
