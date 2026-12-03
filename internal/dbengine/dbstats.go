package dbengine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/viniciusdev772/br_panel/internal/store"
)

// Read-only statistics of a running database: size, connections, cache efficiency and, where the
// engine can say, the slowest queries. Nothing here carries a secret: query text is limited to
// SELECT/INSERT/UPDATE/DELETE statements (pg_stat_statements normalises their constants) and any
// statement that mentions a password is dropped.

const (
	statsTTL     = 10 * time.Second
	statsTimeout = 15 * time.Second
	maxSlow      = 10
)

// SlowQuery is one entry of the slowest-queries list.
type SlowQuery struct {
	Query   string  `json:"query"`
	Calls   int64   `json:"calls"`
	MeanMS  float64 `json:"mean_ms"`
	TotalMS float64 `json:"total_ms"`
	Rows    int64   `json:"rows"`
}

// SlowInfo is the slow-query part: Available false carries a hint on how to turn it on.
type SlowInfo struct {
	Available bool        `json:"available"`
	Hint      string      `json:"hint,omitempty"`
	Items     []SlowQuery `json:"items"`
}

// DBStats is the answer of Manager.Stats.
type DBStats struct {
	Kind        string    `json:"kind"`
	CollectedAt time.Time `json:"collected_at"`
	Available   bool      `json:"available"`
	Hint        string    `json:"hint,omitempty"`
	// SizeBytes is the data size (Redis: memory in use).
	SizeBytes int64 `json:"size_bytes"`
	// Connections: Active are running queries (Redis: connected clients), Total the open ones,
	// Max the server limit (0 when unknown).
	Connections struct {
		Active int `json:"active"`
		Total  int `json:"total"`
		Max    int `json:"max"`
	} `json:"connections"`
	// CacheHit is the hit ratio in percent (nil when the engine has no such counter yet).
	CacheHit *float64 `json:"cache_hit_percent"`
	Slow     SlowInfo `json:"slow_queries"`
	// Extra holds engine-specific numbers (Redis keys, memory limit, hits and misses…).
	Extra map[string]string `json:"extra,omitempty"`
}

type cachedStats struct {
	at time.Time
	v  DBStats
}

// statsCache keeps the last answer of every database for statsTTL, so a screen that polls does
// not turn into load on the database.
type statsCache struct {
	mu sync.Mutex
	m  map[string]cachedStats
}

// Stats collects the statistics of a database (cached for a few seconds).
func (m *Manager) Stats(ctx context.Context, name string) (DBStats, error) {
	m.stats.mu.Lock()
	if c, ok := m.stats.m[name]; ok && time.Since(c.at) < statsTTL {
		m.stats.mu.Unlock()
		return c.v, nil
	}
	m.stats.mu.Unlock()
	d, ok := m.Store.GetDatabase(name)
	if !ok {
		return DBStats{}, errors.New("banco não encontrado")
	}
	out := DBStats{Kind: d.Kind, CollectedAt: time.Now().UTC(), Slow: SlowInfo{Items: []SlowQuery{}}}
	if d.Status != store.DBReady || m.State(d) != "active" {
		out.Hint = "O banco não está ligado."
		return out, nil
	}
	c, err := m.engCtx(name)
	if err != nil {
		return DBStats{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, statsTimeout)
	defer cancel()
	switch c.e.(type) {
	case pgEngine:
		err = c.pgStats(ctx, &out)
	case mysqlEngine:
		err = c.mysqlStats(ctx, &out)
	case redisEngine:
		err = c.redisStats(ctx, &out)
	default:
		out.Hint = "As estatísticas ainda não existem para este tipo de banco."
		out.Slow.Hint = out.Hint
		return out, nil
	}
	if err != nil {
		return DBStats{}, fmt.Errorf("não foi possível ler as estatísticas: %w", err)
	}
	out.Available = true
	m.stats.mu.Lock()
	if m.stats.m == nil {
		m.stats.m = map[string]cachedStats{}
	}
	m.stats.m[name] = cachedStats{at: time.Now(), v: out}
	m.stats.mu.Unlock()
	return out, nil
}

func pct(hit, miss float64) *float64 {
	if hit+miss <= 0 {
		return nil
	}
	v := float64(int(hit/(hit+miss)*10000+0.5)) / 100
	return &v
}

// safeQuery keeps only statements that are plain data access and never one that mentions a
// credential, and shortens the text.
func safeQuery(q string) (string, bool) {
	q = strings.Join(strings.Fields(q), " ")
	l := strings.ToLower(q)
	if strings.Contains(l, "password") || strings.Contains(l, "passwd") || strings.Contains(l, "secret") {
		return "", false
	}
	for _, p := range []string{"select", "insert", "update", "delete", "with", "call"} {
		if strings.HasPrefix(l, p+" ") || l == p {
			if len(q) > 500 {
				q = q[:500] + "…"
			}
			return q, true
		}
	}
	return "", false
}

// ---- PostgreSQL ----

const pgStatsSQL = `SELECT json_build_object(
 'size', pg_database_size(current_database()),
 'active', (SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND state = 'active'),
 'total', (SELECT count(*) FROM pg_stat_activity WHERE datname = current_database()),
 'max', current_setting('max_connections')::int,
 'hit', (SELECT blks_hit FROM pg_stat_database WHERE datname = current_database()),
 'read', (SELECT blks_read FROM pg_stat_database WHERE datname = current_database()));
`

func (c engCtx) pgStats(ctx context.Context, out *DBStats) error {
	raw, err := c.sql(ctx, c.inst.DBName, pgStatsSQL)
	if err != nil {
		return err
	}
	var v struct {
		Size, Active, Total, Max int64
		Hit, Read                float64
	}
	if err := json.Unmarshal([]byte(raw), &v); err != nil {
		return fmt.Errorf("resposta inesperada do PostgreSQL")
	}
	out.SizeBytes = v.Size
	out.Connections.Active, out.Connections.Total, out.Connections.Max = int(v.Active), int(v.Total), int(v.Max)
	out.CacheHit = pct(v.Hit, v.Read)
	out.Slow.Hint = "Ligue a extensão pg_stat_statements para ver as consultas mais lentas (CREATE EXTENSION pg_stat_statements, com shared_preload_libraries)."
	have, err := c.sql(ctx, c.inst.DBName, "SELECT 1 FROM pg_extension WHERE extname = 'pg_stat_statements';\n")
	if err != nil || have != "1" {
		return nil
	}
	const q = `SELECT COALESCE(json_agg(t), '[]'::json) FROM (SELECT query, calls, round(mean_exec_time::numeric, 2) AS mean_ms,
 round(total_exec_time::numeric, 2) AS total_ms, rows FROM pg_stat_statements
 WHERE dbid = (SELECT oid FROM pg_database WHERE datname = current_database()) ORDER BY mean_exec_time DESC LIMIT 40) t;
`
	rows, err := c.sql(ctx, c.inst.DBName, q)
	if err != nil { // installed but not preloaded, or an older server
		out.Slow.Hint = "A extensão pg_stat_statements está criada, mas não responde: confirme shared_preload_libraries e reinicie o banco."
		return nil
	}
	var list []struct {
		Query   string  `json:"query"`
		Calls   int64   `json:"calls"`
		MeanMS  float64 `json:"mean_ms"`
		TotalMS float64 `json:"total_ms"`
		Rows    int64   `json:"rows"`
	}
	if json.Unmarshal([]byte(rows), &list) != nil {
		return nil
	}
	out.Slow.Available, out.Slow.Hint = true, ""
	for _, it := range list {
		if text, ok := safeQuery(it.Query); ok && len(out.Slow.Items) < maxSlow {
			out.Slow.Items = append(out.Slow.Items, SlowQuery{Query: text, Calls: it.Calls, MeanMS: it.MeanMS, TotalMS: it.TotalMS, Rows: it.Rows})
		}
	}
	return nil
}

// ---- MySQL / MariaDB ----

func (c engCtx) mysqlRows(ctx context.Context, sql string) ([][]string, error) {
	pe := c.e.(mysqlEngine)
	out, err := c.r.out(ctx, pe.env(c.inst), c.bins.(mysqlBins).client, pe.clientArgs(c.inst, "-B", "-N", "--raw", "-e", sql)...)
	if err != nil {
		return nil, err
	}
	var rows [][]string
	for _, l := range splitLines(out) {
		rows = append(rows, strings.Split(l, "\t"))
	}
	return rows, nil
}

func (c engCtx) mysqlStats(ctx context.Context, out *DBStats) error {
	size, err := c.mysqlRows(ctx, fmt.Sprintf("SELECT COALESCE(SUM(data_length + index_length), 0) FROM information_schema.tables WHERE table_schema = '%s'", c.inst.DBName))
	if err != nil {
		return err
	}
	if len(size) > 0 {
		out.SizeBytes, _ = strconv.ParseInt(size[0][0], 10, 64)
	}
	st, err := c.mysqlRows(ctx, "SHOW GLOBAL STATUS WHERE Variable_name IN ('Threads_connected','Threads_running','Innodb_buffer_pool_reads','Innodb_buffer_pool_read_requests')")
	if err != nil {
		return err
	}
	val := map[string]float64{}
	for _, r := range st {
		if len(r) == 2 {
			val[r[0]], _ = strconv.ParseFloat(r[1], 64)
		}
	}
	out.Connections.Total, out.Connections.Active = int(val["Threads_connected"]), int(val["Threads_running"])
	if mv, err := c.mysqlRows(ctx, "SELECT @@max_connections"); err == nil && len(mv) > 0 {
		out.Connections.Max, _ = strconv.Atoi(mv[0][0])
	}
	if reqs := val["Innodb_buffer_pool_read_requests"]; reqs > 0 {
		out.CacheHit = pct(reqs-val["Innodb_buffer_pool_reads"], val["Innodb_buffer_pool_reads"])
	}
	out.Slow.Hint = "Ligue o performance_schema no servidor (performance_schema=ON) para ver as consultas mais lentas."
	if on, err := c.mysqlRows(ctx, "SELECT @@performance_schema"); err != nil || len(on) == 0 || on[0][0] != "1" {
		return nil
	}
	rows, err := c.mysqlRows(ctx, fmt.Sprintf("SELECT DIGEST_TEXT, COUNT_STAR, ROUND(AVG_TIMER_WAIT/1000000000, 2), ROUND(SUM_TIMER_WAIT/1000000000, 2), SUM_ROWS_SENT "+
		"FROM performance_schema.events_statements_summary_by_digest WHERE SCHEMA_NAME = '%s' AND DIGEST_TEXT IS NOT NULL ORDER BY AVG_TIMER_WAIT DESC LIMIT 40", c.inst.DBName))
	if err != nil {
		return nil
	}
	out.Slow.Available, out.Slow.Hint = true, ""
	for _, r := range rows {
		if len(r) < 5 || len(out.Slow.Items) >= maxSlow {
			continue
		}
		text, ok := safeQuery(r[0])
		if !ok {
			continue
		}
		q := SlowQuery{Query: text}
		q.Calls, _ = strconv.ParseInt(r[1], 10, 64)
		q.MeanMS, _ = strconv.ParseFloat(r[2], 64)
		q.TotalMS, _ = strconv.ParseFloat(r[3], 64)
		q.Rows, _ = strconv.ParseInt(r[4], 10, 64)
		out.Slow.Items = append(out.Slow.Items, q)
	}
	return nil
}

// ---- Redis / Valkey ----

func (c engCtx) redisStats(ctx context.Context, out *DBStats) error {
	re := c.e.(redisEngine)
	info, err := re.cli(ctx, c.r, c.inst, c.bins, "INFO")
	if err != nil {
		return err
	}
	kv := map[string]string{}
	for _, l := range strings.Split(info, "\n") {
		l = strings.TrimSpace(l)
		if l == "" || strings.HasPrefix(l, "#") {
			continue
		}
		if k, v, ok := strings.Cut(l, ":"); ok {
			kv[k] = v
		}
	}
	num := func(k string) float64 { f, _ := strconv.ParseFloat(kv[k], 64); return f }
	out.SizeBytes = int64(num("used_memory"))
	out.Connections.Active = int(num("connected_clients"))
	out.Connections.Total = out.Connections.Active
	out.Connections.Max = int(num("maxclients"))
	out.CacheHit = pct(num("keyspace_hits"), num("keyspace_misses"))
	out.Extra = map[string]string{
		"memoria_em_uso": kv["used_memory_human"], "memoria_maxima_bytes": kv["maxmemory"],
		"acertos": kv["keyspace_hits"], "falhas": kv["keyspace_misses"], "versao": kv["redis_version"],
	}
	if k := kv["db0"]; k != "" { // "keys=12,expires=0,avg_ttl=0"
		for _, p := range strings.Split(k, ",") {
			if n, v, ok := strings.Cut(p, "="); ok && n == "keys" {
				out.Extra["chaves"] = v
			}
		}
	}
	out.Slow.Hint = "O Redis não guarda consultas lentas por esta tela."
	return nil
}
