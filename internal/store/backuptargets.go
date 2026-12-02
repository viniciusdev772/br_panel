package store

import (
	"time"
)

// MaxBackupTargets bounds the S3 destinations a panel keeps.
const MaxBackupTargets = 10

// DefaultKeepBackups is how many backups of each series stay at a destination.
const DefaultKeepBackups = 14

// BackupTarget is an S3-compatible bucket that receives copies of volume and database backups.
// SecretKey is decrypted in memory only; the database holds the sealed value.
type BackupTarget struct {
	ID        int64
	Name      string
	Endpoint  string
	Region    string
	Bucket    string
	Prefix    string // folder inside the bucket: "" or "a/b/" (always with the trailing slash)
	AccessKey string
	SecretKey string
	PathStyle bool
	Keep      int // newest backups kept per series at the destination
	Created   time.Time
	Broken    bool // the sealed secret could not be opened (key lost): listed so it can be replaced
}

const targetCols = `id, name, endpoint, region, bucket, prefix, access_key, secret_key, path_style, keep, created`

func (s *Store) scanTarget(r rowScanner) (BackupTarget, error) {
	var t BackupTarget
	var ps, created int64
	if err := r.Scan(&t.ID, &t.Name, &t.Endpoint, &t.Region, &t.Bucket, &t.Prefix, &t.AccessKey, &t.SecretKey, &ps, &t.Keep, &created); err != nil {
		return t, err
	}
	t.PathStyle, t.Created = ps != 0, time.Unix(created, 0)
	sk, err := s.unseal(t.SecretKey)
	t.SecretKey, t.Broken = sk, err != nil
	if t.Broken {
		t.SecretKey = ""
	}
	return t, nil
}

// AddBackupTarget stores a destination with the secret key sealed. ErrExists when the name is
// taken, ErrNoKey when the panel has no key.
func (s *Store) AddBackupTarget(t BackupTarget) (int64, error) {
	sealed, err := s.seal(t.SecretKey)
	if err != nil {
		return 0, err
	}
	if t.Keep <= 0 {
		t.Keep = DefaultKeepBackups
	}
	res, err := s.db.Exec(`INSERT INTO backup_targets (name, endpoint, region, bucket, prefix, access_key, secret_key, path_style, keep, created) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		t.Name, t.Endpoint, t.Region, t.Bucket, t.Prefix, t.AccessKey, sealed, b2i(t.PathStyle), t.Keep, time.Now().Unix())
	if isConstraint(err) {
		return 0, ErrExists
	}
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// ListBackupTargets returns every destination, by name.
func (s *Store) ListBackupTargets() []BackupTarget {
	rows, err := s.db.Query(`SELECT ` + targetCols + ` FROM backup_targets ORDER BY name`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []BackupTarget
	for rows.Next() {
		if t, err := s.scanTarget(rows); err == nil {
			out = append(out, t)
		}
	}
	return out
}

// GetBackupTarget returns the destination with this id.
func (s *Store) GetBackupTarget(id int64) (BackupTarget, bool) {
	t, err := s.scanTarget(s.db.QueryRow(`SELECT `+targetCols+` FROM backup_targets WHERE id = ?`, id))
	return t, err == nil
}

// BackupTargetByName returns the destination called name.
func (s *Store) BackupTargetByName(name string) (BackupTarget, bool) {
	t, err := s.scanTarget(s.db.QueryRow(`SELECT `+targetCols+` FROM backup_targets WHERE name = ?`, name))
	return t, err == nil
}

// DeleteBackupTarget removes a destination and detaches the apps and databases that used it
// (their backups simply stay local again). The objects already in the bucket are not touched.
func (s *Store) DeleteBackupTarget(id int64) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var name string
	if err := tx.QueryRow(`SELECT name FROM backup_targets WHERE id = ?`, id).Scan(&name); err != nil {
		return ErrNotFound
	}
	if _, err := tx.Exec(`UPDATE apps SET backup_target = '' WHERE backup_target = ?`, name); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE databases SET backup_target = '' WHERE backup_target = ?`, name); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM backup_targets WHERE id = ?`, id); err != nil {
		return err
	}
	return tx.Commit()
}

// BackupTargetUsers lists the apps and the databases that send their backups to the destination.
func (s *Store) BackupTargetUsers(name string) (apps, dbs []string) {
	collect := func(q string) []string {
		rows, err := s.db.Query(q, name)
		if err != nil {
			return nil
		}
		defer rows.Close()
		var out []string
		for rows.Next() {
			var n string
			if rows.Scan(&n) == nil {
				out = append(out, n)
			}
		}
		return out
	}
	return collect(`SELECT name FROM apps WHERE backup_target = ? ORDER BY name`), collect(`SELECT name FROM databases WHERE backup_target = ? ORDER BY name`)
}

// AppBackupTarget is the destination name of an app's volume backups, "" when they stay local.
func (s *Store) AppBackupTarget(app string) string {
	var n string
	_ = s.db.QueryRow(`SELECT backup_target FROM apps WHERE name = ?`, app).Scan(&n)
	return n
}

// DatabaseBackupTarget is the destination name of a database's backups, "" when they stay local.
func (s *Store) DatabaseBackupTarget(name string) string {
	var n string
	_ = s.db.QueryRow(`SELECT backup_target FROM databases WHERE name = ?`, name).Scan(&n)
	return n
}

// SetAppBackupTarget attaches an app to a destination ("" detaches). ErrNotFound when the app or
// the destination does not exist.
func (s *Store) SetAppBackupTarget(app, target string) error {
	return s.setTarget(`apps`, app, target)
}

// SetDatabaseBackupTarget is SetAppBackupTarget for a database.
func (s *Store) SetDatabaseBackupTarget(name, target string) error {
	return s.setTarget(`databases`, name, target)
}

func (s *Store) setTarget(table, name, target string) error {
	if target != "" {
		if _, ok := s.BackupTargetByName(target); !ok {
			return ErrNotFound
		}
	}
	res, err := s.db.Exec(`UPDATE `+table+` SET backup_target = ? WHERE name = ?`, target, name)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}
