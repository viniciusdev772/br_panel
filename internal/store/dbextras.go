package store

import (
	"time"
)

// State kept apart from the databases table for two optional features of a PostgreSQL database:
// the connection pooler (PgBouncer) and point-in-time recovery (pgBackRest + S3). They live in
// their own tables so that the databases table and its column list stay as they are.

// Pool statuses.
const (
	PoolProvisioning = "provisioning"
	PoolReady        = "ready"
	PoolFailed       = "failed"
)

// DBPool is the PgBouncer of a database: its own port next to the database's.
type DBPool struct {
	Name    string // the database
	Port    int
	Size    int    // default_pool_size
	Status  string // PoolProvisioning | PoolReady | PoolFailed
	Error   string // why it failed (first line)
	Created time.Time
}

// PITR statuses.
const (
	PITROff          = "off"
	PITRProvisioning = "provisioning"
	PITRReady        = "ready"
	PITRFailed       = "failed"
)

// DBPITR is the point-in-time recovery setup of a database. Cipher is decrypted in memory only;
// the table holds the sealed value (the repository in the bucket is unreadable without it).
type DBPITR struct {
	Name          string
	Destination   string // backup_targets.name that holds the repository
	RetentionFull int
	Cipher        string
	Status        string // PITROff | PITRProvisioning | PITRReady | PITRFailed
	Error         string
	LastFull      time.Time
	LastDiff      time.Time
	Created       time.Time
}

// fillPools sets PoolPort on databases that have a pooler (see Database.PoolPort).
func (s *Store) fillPools(dbs []Database) {
	if len(dbs) == 0 {
		return
	}
	rows, err := s.db.Query(`SELECT name, port FROM db_pool`)
	if err != nil {
		return
	}
	ports := map[string]int{}
	for rows.Next() {
		var n string
		var p int
		if rows.Scan(&n, &p) == nil {
			ports[n] = p
		}
	}
	rows.Close()
	for i := range dbs {
		dbs[i].PoolPort = ports[dbs[i].Name]
	}
}

// GetDBPool returns the pooler of a database.
func (s *Store) GetDBPool(name string) (DBPool, bool) {
	var p DBPool
	var created int64
	err := s.db.QueryRow(`SELECT name, port, size, status, error, created FROM db_pool WHERE name = ?`, name).
		Scan(&p.Name, &p.Port, &p.Size, &p.Status, &p.Error, &created)
	p.Created = time.Unix(created, 0)
	return p, err == nil
}

// SetDBPool inserts or replaces the pooler of a database.
func (s *Store) SetDBPool(p DBPool) error {
	if p.Created.IsZero() {
		p.Created = time.Now()
	}
	_, err := s.db.Exec(`INSERT INTO db_pool (name, port, size, status, error, created) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(name) DO UPDATE SET port = excluded.port, size = excluded.size, status = excluded.status, error = excluded.error`,
		p.Name, p.Port, p.Size, p.Status, p.Error, p.Created.Unix())
	return err
}

// SetDBPoolStatus records how the setup went.
func (s *Store) SetDBPoolStatus(name, status, errMsg string) {
	_, _ = s.db.Exec(`UPDATE db_pool SET status = ?, error = ? WHERE name = ?`, status, errMsg, name)
}

// DeleteDBPool frees the pooler's port.
func (s *Store) DeleteDBPool(name string) error {
	_, err := s.db.Exec(`DELETE FROM db_pool WHERE name = ?`, name)
	return err
}

// poolPortsOn lists the pooler ports of the databases that run on the server called node.
func (s *Store) poolPortsOn(node string) []int {
	rows, err := s.db.Query(`SELECT p.port FROM db_pool p JOIN databases d ON d.name = p.name WHERE d.node = ?`, node)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []int
	for rows.Next() {
		var p int
		if rows.Scan(&p) == nil {
			out = append(out, p)
		}
	}
	return out
}

const pitrCols = `name, destination, retention_full, cipher, status, error, last_full, last_diff, created`

func (s *Store) scanPITR(r rowScanner) (DBPITR, error) {
	var p DBPITR
	var lf, ld, created int64
	if err := r.Scan(&p.Name, &p.Destination, &p.RetentionFull, &p.Cipher, &p.Status, &p.Error, &lf, &ld, &created); err != nil {
		return p, err
	}
	if lf > 0 {
		p.LastFull = time.Unix(lf, 0)
	}
	if ld > 0 {
		p.LastDiff = time.Unix(ld, 0)
	}
	p.Created = time.Unix(created, 0)
	c, err := s.unseal(p.Cipher)
	if err != nil {
		return p, err
	}
	p.Cipher = c
	return p, nil
}

// GetDBPITR returns the recovery setup of a database. A sealed cipher that cannot be opened (the
// panel's key was lost) reports not found.
func (s *Store) GetDBPITR(name string) (DBPITR, bool) {
	p, err := s.scanPITR(s.db.QueryRow(`SELECT `+pitrCols+` FROM db_pitr WHERE name = ?`, name))
	return p, err == nil
}

// ListDBPITR returns every recovery setup that is not off, for the scheduler.
func (s *Store) ListDBPITR() []DBPITR {
	rows, err := s.db.Query(`SELECT `+pitrCols+` FROM db_pitr WHERE status = ?`, PITRReady)
	if err != nil {
		return nil
	}
	var out []DBPITR
	for rows.Next() {
		if p, err := s.scanPITR(rows); err == nil {
			out = append(out, p)
		}
	}
	rows.Close()
	return out
}

// SetDBPITR inserts or replaces the setup, sealing the cipher. ErrNoKey when the panel has none.
func (s *Store) SetDBPITR(p DBPITR) error {
	sealed, err := s.seal(p.Cipher)
	if err != nil {
		return err
	}
	if p.Created.IsZero() {
		p.Created = time.Now()
	}
	_, err = s.db.Exec(`INSERT INTO db_pitr (`+pitrCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(name) DO UPDATE SET destination = excluded.destination, retention_full = excluded.retention_full,
		cipher = excluded.cipher, status = excluded.status, error = excluded.error`,
		p.Name, p.Destination, p.RetentionFull, sealed, p.Status, p.Error, p.LastFull.Unix(), p.LastDiff.Unix(), p.Created.Unix())
	return err
}

// SetDBPITRStatus records how an operation went.
func (s *Store) SetDBPITRStatus(name, status, errMsg string) {
	_, _ = s.db.Exec(`UPDATE db_pitr SET status = ?, error = ? WHERE name = ?`, status, errMsg, name)
}

// SetDBPITRRan records when a scheduled backup finished ("full" or "diff").
func (s *Store) SetDBPITRRan(name, kind string, at time.Time) {
	col := "last_diff"
	if kind == "full" {
		col = "last_full"
	}
	_, _ = s.db.Exec(`UPDATE db_pitr SET `+col+` = ? WHERE name = ?`, at.Unix(), name)
}

// DeleteDBPITR removes the setup (the repository in the bucket is not touched).
func (s *Store) DeleteDBPITR(name string) error {
	_, err := s.db.Exec(`DELETE FROM db_pitr WHERE name = ?`, name)
	return err
}
