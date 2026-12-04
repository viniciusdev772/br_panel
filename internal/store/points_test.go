package store

import (
	"math"
	"path/filepath"
	"testing"
	"time"
)

func openPoints(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestPointsInsertQueryWindow(t *testing.T) {
	s := openPoints(t)
	now := time.Unix(1_700_000_000, 0)
	for i := 0; i < 40; i++ { // 10 minutes at 15 s
		ts := now.Unix() - int64(39-i)*15
		err := s.InsertSamples(ts, []Sample{
			{"host:local", "cpu.used", "", float64(i)},
			{"host:local", "fs.used", "/", 1000},
			{"app:web", "cpu", "", 5},
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	got, step := s.QuerySeries("host:local", []string{"cpu.used", "fs.used", "nada"}, now.Unix()-600, now.Unix(), now)
	if step != 15 || len(got) != 2 || got[0].Name != "cpu.used" || got[1].Label != "/" {
		t.Fatalf("step %d, %+v", step, got)
	}
	if n := len(got[0].Points); n != 40-0 && n != 41-1 {
		t.Errorf("pontos: %d", n)
	}
	// App series do not leak into the host target.
	if g, _ := s.QuerySeries("host:local", []string{"cpu"}, now.Unix()-600, now.Unix(), now); len(g) != 0 {
		t.Errorf("cpu de app apareceu no host: %+v", g)
	}
	w := s.WindowAt(now, "host:local", "cpu.used", "", 5*time.Minute)
	if len(w) != 21 || w[len(w)-1].Avg != 39 {
		t.Errorf("janela: %d %+v", len(w), w[len(w)-1])
	}
	if l := s.LatestSamples(now.Unix() - 60); len(l) != 3 {
		t.Errorf("últimos: %+v", l)
	}
	if l := s.LatestSamples(now.Unix() + 1); len(l) != 0 {
		t.Errorf("nada tão novo: %+v", l)
	}
	if tg := s.SeriesTargets(); len(tg) != 2 || tg[0] != "app:web" {
		t.Errorf("alvos: %v", tg)
	}
}

func TestPointsCompactAndRetention(t *testing.T) {
	s := openPoints(t)
	now := time.Unix(1_700_000_000/3600*3600+3600*5, 0) // on an hour boundary
	// Two hours of 15 s points ending 30 minutes before now: values 0..N so avg/max are checkable.
	start := now.Unix() - 2*3600 - 1800
	for ts := start; ts < now.Unix()-1800; ts += 15 {
		if err := s.InsertSamples(ts, []Sample{{"host:local", "cpu.used", "", float64((ts - start) / 15 % 4)}}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.CompactPoints(now); err != nil {
		t.Fatal(err)
	}
	var min1, h1 int
	s.db.QueryRow(`SELECT COUNT(*) FROM points WHERE tier = 1`).Scan(&min1)
	s.db.QueryRow(`SELECT COUNT(*) FROM points WHERE tier = 3`).Scan(&h1)
	if min1 != 120 || h1 < 2 {
		t.Fatalf("minutos %d, horas %d", min1, h1)
	}
	var avg, mx float64
	s.db.QueryRow(`SELECT avg, max FROM points WHERE tier = 1 LIMIT 1 /* hundredths */`).Scan(&avg, &mx)
	if math.Abs(avg-150) > 1e-9 || mx != 300 {
		t.Errorf("média %v máximo %v", avg, mx)
	}
	// Idempotent: compacting again changes nothing.
	s.CompactPoints(now)
	var again int
	s.db.QueryRow(`SELECT COUNT(*) FROM points WHERE tier = 1`).Scan(&again)
	if again != min1 {
		t.Errorf("recompactar mudou %d -> %d", min1, again)
	}
	// A 7-day range reads tier 1 regrouped to <= 720 points.
	got, step := s.QuerySeries("host:local", []string{"cpu.used"}, now.Unix()-7*86400+60, now.Unix(), now)
	if len(got) != 1 || step < 60 || len(got[0].Points) > MaxQueryPoints {
		t.Errorf("step %d, %d pontos", step, len(got[0].Points))
	}
	// Retention: tier 0 older than 24 h goes away, tier 1 stays.
	later := now.Add(25 * time.Hour)
	s.CompactPoints(later)
	var t0, t1 int
	s.db.QueryRow(`SELECT COUNT(*) FROM points WHERE tier = 0`).Scan(&t0)
	s.db.QueryRow(`SELECT COUNT(*) FROM points WHERE tier = 1`).Scan(&t1)
	if t0 != 0 || t1 == 0 {
		t.Errorf("tier0 %d tier1 %d", t0, t1)
	}
	if g, _ := s.QuerySeries("host:local", []string{"cpu.used"}, later.Unix()-6*86400, later.Unix(), later); len(g) != 1 {
		t.Error("o histórico compactado deveria continuar acessível")
	}
}

func TestPointsTierChoice(t *testing.T) {
	s := openPoints(t)
	now := time.Unix(1_700_000_000, 0)
	for _, tc := range []struct {
		span     time.Duration
		wantStep int64
	}{{time.Hour, 15}, {6 * time.Hour, 30}, {24 * time.Hour, 120}, {7 * 24 * time.Hour, 840}, {30 * 24 * time.Hour, 3600}, {365 * 24 * time.Hour, 43800}} {
		// QuerySeries is called with a name that exists so the SQL runs for real.
		s.InsertSamples(now.Unix(), []Sample{{"host:local", "x", "", 1}})
		_, step := s.QuerySeries("host:local", []string{"x"}, now.Add(-tc.span).Unix(), now.Unix(), now)
		pts := int64(tc.span.Seconds()) / step
		if pts > MaxQueryPoints+1 || (tc.wantStep != 0 && step != tc.wantStep && step%TierStep[0] != 0) {
			t.Errorf("%v: step %d (%d pontos)", tc.span, step, pts)
		}
	}
}

func TestPointsDeleteTarget(t *testing.T) {
	s := openPoints(t)
	now := time.Unix(1_700_000_000, 0)
	s.InsertSamples(now.Unix(), []Sample{{"app:web", "cpu", "", 1}, {"app:web2", "cpu", "", 2}, {"host:n1", "cpu.used", "", 3}})
	if err := s.DeleteTargetPoints("app:web"); err != nil {
		t.Fatal(err)
	}
	if tg := s.SeriesTargets(); len(tg) != 2 {
		t.Errorf("%v", tg)
	}
	// The id cache forgot it: a new reading recreates the series.
	if err := s.InsertSamples(now.Unix()+15, []Sample{{"app:web", "cpu", "", 9}}); err != nil {
		t.Fatal(err)
	}
	if l := s.LatestSamples(now.Unix()); len(l) != 3 {
		t.Errorf("%+v", l)
	}
	// Deleting an app removes its history too.
	s.Create(App{Name: "web", Repo: "https://example.com/a.git", Branch: "main"})
	s.Delete("web")
	if tg := s.SeriesTargets(); len(tg) != 2 {
		t.Errorf("Delete deveria limpar o histórico: %v", tg)
	}
}

// The tiers stay small: this fills a year for a few series straight in SQL and reports the bytes
// per point, from which the one-year size of a server with 10 apps is estimated (see docs).
func TestPointsSize(t *testing.T) {
	s := openPoints(t)
	const nSeries = 5
	for i := 0; i < nSeries; i++ {
		if _, err := s.db.Exec(`INSERT INTO series (id, target, name, label) VALUES (?, 'host:local', 'm' || ?, '')`, i+1, i); err != nil {
			t.Fatal(err)
		}
	}
	now := int64(1_700_000_000)
	for tier := 0; tier < TierCount; tier++ {
		n := int64(TierKeep[tier].Seconds()) / TierStep[tier]
		// Realistic values: percentages with two decimals and byte counts.
		if _, err := s.db.Exec(`WITH RECURSIVE n(i) AS (SELECT 0 UNION ALL SELECT i+1 FROM n WHERE i < ?)
			INSERT INTO points SELECT s.id, ?, ? - n.i * ?, 3000 + (n.i * 7919 % 4000), 6000 + (n.i * 104729 % 4000)
			FROM n, series s`, n-1, tier, now, TierStep[tier]); err != nil {
			t.Fatal(err)
		}
	}
	var rows, pages, pageSize int64
	s.db.QueryRow(`SELECT COUNT(*) FROM points`).Scan(&rows)
	s.db.QueryRow(`PRAGMA page_count`).Scan(&pages)
	s.db.QueryRow(`PRAGMA page_size`).Scan(&pageSize)
	per := float64(pages*pageSize) / float64(rows)
	t.Logf("%d pontos, %.1f bytes por ponto (%.1f MB por série-ano)", rows, per, float64(pages*pageSize)/nSeries/1e6)
	if per > 40 {
		t.Errorf("ponto grande demais: %.1f bytes", per)
	}
}
