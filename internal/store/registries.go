package store

import (
	"time"

	"github.com/viniciusdev772/br_panel/internal/secretbox"
)

// UseKey gives the store the key that seals registry passwords and the environment of release
// snapshots. server.New calls it once; without a key those writes fail with ErrNoKey instead of
// storing plain text.
func (s *Store) UseKey(b *secretbox.Box) { s.box.Store(b) }

func (s *Store) seal(v string) (string, error) {
	b := s.box.Load()
	if b == nil {
		return "", ErrNoKey
	}
	return b.Seal(v), nil
}

func (s *Store) unseal(v string) (string, error) {
	if v == "" {
		return "", nil
	}
	b := s.box.Load()
	if b == nil {
		return "", ErrNoKey
	}
	return b.Unseal(v)
}

// Registry is a Docker registry login. Password is decrypted in memory only; the database holds
// the sealed value.
type Registry struct {
	ID       int64
	Name     string
	Server   string
	Username string
	Password string
	Created  time.Time
}

const registryCols = `id, name, server, username, password, created`

// scanRegistry unseals the password. A password that cannot be opened (the key was lost or
// replaced) comes back empty: the registry is listed and the admin enters the credential again.
func (s *Store) scanRegistry(r rowScanner) (Registry, error) {
	var g Registry
	var created int64
	if err := r.Scan(&g.ID, &g.Name, &g.Server, &g.Username, &g.Password, &created); err != nil {
		return g, err
	}
	g.Created = time.Unix(created, 0)
	pw, err := s.unseal(g.Password)
	if err != nil {
		pw = ""
	}
	g.Password = pw
	return g, nil
}

// AddRegistry stores a registry login with its password sealed. ErrExists when the name is taken,
// ErrNoKey when the panel has no key.
func (s *Store) AddRegistry(g Registry) error {
	sealed, err := s.seal(g.Password)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`INSERT INTO registries (name, server, username, password, created) VALUES (?, ?, ?, ?, ?)`,
		g.Name, g.Server, g.Username, sealed, time.Now().Unix())
	if isConstraint(err) {
		return ErrExists
	}
	return err
}

// ListRegistries returns every registry, by name.
func (s *Store) ListRegistries() []Registry {
	rows, err := s.db.Query(`SELECT ` + registryCols + ` FROM registries ORDER BY name`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []Registry
	for rows.Next() {
		if g, err := s.scanRegistry(rows); err == nil {
			out = append(out, g)
		}
	}
	return out
}

// GetRegistry returns the registry called name.
func (s *Store) GetRegistry(name string) (Registry, bool) {
	g, err := s.scanRegistry(s.db.QueryRow(`SELECT `+registryCols+` FROM registries WHERE name = ?`, name))
	return g, err == nil
}

// DeleteRegistry removes a registry login.
func (s *Store) DeleteRegistry(name string) error {
	_, err := s.db.Exec(`DELETE FROM registries WHERE name = ?`, name)
	return err
}
