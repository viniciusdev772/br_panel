package store

import "errors"

// SetDatabaseNode points a database at another server (node "" is the panel's own) and its port
// there. It is the commit point of moving a database (dbengine.Manager.Move): the data is already
// on the new server when this runs.
func (s *Store) SetDatabaseNode(name, node string, port int) error {
	res, err := s.db.Exec(`UPDATE databases SET node = ?, port = ? WHERE name = ?`, node, port, name)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return errors.New("banco não encontrado")
	}
	return nil
}
