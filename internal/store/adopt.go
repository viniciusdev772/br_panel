package store

import (
	"database/sql"
	"errors"
	"time"
)

// InviteName returns the server name of a valid invitation without consuming it (adoption checks
// the apps first and only then spends the invitation).
func (s *Store) InviteName(hash string) (string, error) {
	var node string
	err := s.db.QueryRow(`SELECT node FROM node_invites WHERE hash = ? AND expires_at >= ?`, hash, time.Now().Unix()).Scan(&node)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrInvite
	}
	return node, err
}

// NameTaken reports whether an app or a database already uses the name (they share one name space).
func (s *Store) NameTaken(name string) bool {
	if _, ok := s.Get(name); ok {
		return true
	}
	_, ok := s.GetDatabase(name)
	return ok
}

// RevokeInvites deletes the pending invitations made for the server called node and reports how
// many there were; the commands already handed out stop working at once.
func (s *Store) RevokeInvites(node string) int {
	res, err := s.db.Exec(`DELETE FROM node_invites WHERE node = ?`, node)
	if err != nil {
		return 0
	}
	n, _ := res.RowsAffected()
	return int(n)
}

// RevokeInviteHash deletes one invitation by the hash of its token (an installation that failed
// revokes the invitation it created, so no usable command is left behind).
func (s *Store) RevokeInviteHash(hash string) {
	_, _ = s.db.Exec(`DELETE FROM node_invites WHERE hash = ?`, hash)
}
