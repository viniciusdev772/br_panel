package store

import (
	"strings"
	"time"
)

// DBUser is an extra account of a PostgreSQL or MySQL/MariaDB database, created by the panel with
// read or read-write rights on one database of that server. Password is decrypted in memory only;
// the table holds the sealed value.
type DBUser struct {
	DB       string // the managed database (the panel's name for the server)
	Name     string
	Access   string // "read" or "write"
	DBName   string // the database inside the server the account may use
	Password string
	Created  time.Time
}

// DBAccess is the external-access policy of a database: who may connect when it is public and
// whether the connection is encrypted. A database without a row keeps the old behaviour (open to
// every address, no TLS) so nothing changes for databases that were already public.
type DBAccess struct {
	DB          string
	AllowedIPs  []string // canonical IPs/CIDRs, validated by the caller
	AnyIP       bool     // the admin confirmed that every address may connect
	TLS         bool
	TLSRequired bool // MySQL: require_secure_transport (also for local TCP clients)
}

const dbUserCols = `db, name, access, dbname, password, created_at`

func (s *Store) scanDBUser(r rowScanner) (DBUser, error) {
	var u DBUser
	var created int64
	if err := r.Scan(&u.DB, &u.Name, &u.Access, &u.DBName, &u.Password, &created); err != nil {
		return u, err
	}
	u.Created = time.Unix(created, 0)
	pw, err := s.unseal(u.Password)
	if err != nil {
		pw = "" // key lost or replaced: the account is listed, its password must be regenerated
	}
	u.Password = pw
	return u, nil
}

// allDBUsers loads every extra account grouped by database (one query: the store has a single
// connection, so callers must not hold other rows open).
func (s *Store) allDBUsers() map[string][]DBUser {
	rows, err := s.db.Query(`SELECT ` + dbUserCols + ` FROM db_users ORDER BY db, name`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	out := map[string][]DBUser{}
	for rows.Next() {
		if u, err := s.scanDBUser(rows); err == nil {
			out[u.DB] = append(out[u.DB], u)
		}
	}
	return out
}

// DBUsers lists the extra accounts of a database.
func (s *Store) DBUsers(db string) []DBUser {
	return s.allDBUsers()[db]
}

// GetDBUser returns one extra account.
func (s *Store) GetDBUser(db, name string) (DBUser, bool) {
	u, err := s.scanDBUser(s.db.QueryRow(`SELECT `+dbUserCols+` FROM db_users WHERE db = ? AND name = ?`, db, name))
	return u, err == nil
}

// AddDBUser stores an account; ErrExists when the name is taken on that database. The password is
// sealed with the store key (ErrNoKey without one).
func (s *Store) AddDBUser(u DBUser) error {
	sealed, err := s.seal(u.Password)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`INSERT INTO db_users (`+dbUserCols+`) VALUES (?, ?, ?, ?, ?, ?)`,
		u.DB, u.Name, u.Access, u.DBName, sealed, time.Now().Unix())
	if isConstraint(err) {
		return ErrExists
	}
	return err
}

// SetDBUserPassword replaces the sealed password of an account.
func (s *Store) SetDBUserPassword(db, name, password string) error {
	sealed, err := s.seal(password)
	if err != nil {
		return err
	}
	res, err := s.db.Exec(`UPDATE db_users SET password = ? WHERE db = ? AND name = ?`, sealed, db, name)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// DeleteDBUser removes an account record.
func (s *Store) DeleteDBUser(db, name string) error {
	_, err := s.db.Exec(`DELETE FROM db_users WHERE db = ? AND name = ?`, db, name)
	return err
}

// GetDBAccess returns the external-access policy; ok is false when none was ever saved.
func (s *Store) GetDBAccess(db string) (DBAccess, bool) {
	a := DBAccess{DB: db}
	var ips string
	var anyIP, tls, req int
	err := s.db.QueryRow(`SELECT allowed_ips, any_ip, tls, tls_required FROM db_access WHERE db = ?`, db).Scan(&ips, &anyIP, &tls, &req)
	if err != nil {
		return a, false
	}
	a.AnyIP, a.TLS, a.TLSRequired = anyIP != 0, tls != 0, req != 0
	for _, f := range strings.Fields(ips) {
		a.AllowedIPs = append(a.AllowedIPs, f)
	}
	return a, true
}

// DeleteDBAccess forgets the policy (the database goes back to the legacy behaviour).
func (s *Store) DeleteDBAccess(db string) error {
	_, err := s.db.Exec(`DELETE FROM db_access WHERE db = ?`, db)
	return err
}

// SetDBAccess saves the external-access policy of a database.
func (s *Store) SetDBAccess(a DBAccess) error {
	_, err := s.db.Exec(`INSERT INTO db_access (db, allowed_ips, any_ip, tls, tls_required) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(db) DO UPDATE SET allowed_ips = excluded.allowed_ips, any_ip = excluded.any_ip, tls = excluded.tls, tls_required = excluded.tls_required`,
		a.DB, strings.Join(a.AllowedIPs, " "), b2i(a.AnyIP), b2i(a.TLS), b2i(a.TLSRequired))
	return err
}
