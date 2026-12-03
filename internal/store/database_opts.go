package store

// SetDatabaseVersion records the engine version of a database (see Database.Version).
func (s *Store) SetDatabaseVersion(name, version string) error {
	_, err := s.db.Exec(`UPDATE databases SET version = ? WHERE name = ?`, version, name)
	return err
}

// SetDatabaseExtensions replaces the comma-separated list of PostgreSQL extensions.
func (s *Store) SetDatabaseExtensions(name, list string) error {
	_, err := s.db.Exec(`UPDATE databases SET extensions = ? WHERE name = ?`, list, name)
	return err
}

// SetDatabaseLimits sets the memory (MB) and CPU (percent of one CPU) limits; 0 means no limit.
func (s *Store) SetDatabaseLimits(name string, memoryMB, cpuPercent int) error {
	_, err := s.db.Exec(`UPDATE databases SET memory_mb = ?, cpu_percent = ? WHERE name = ?`, memoryMB, cpuPercent, name)
	return err
}
