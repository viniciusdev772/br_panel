package store

import (
	"database/sql"
	"errors"
	"time"
)

// Node is another server linked to the panel through its agent (docs/adr/0010). The server the
// panel runs on is not stored: it is always there.
type Node struct {
	Name     string    `json:"name"`
	CertFP   string    `json:"-"` // SHA-256 of the agent's client certificate; the only credential
	PublicIP string    `json:"public_ip"`
	Hostname string    `json:"hostname"`
	OS       string    `json:"os"`
	Arch     string    `json:"arch"`
	Version  string    `json:"version"`
	Created  time.Time `json:"created_at"`
	LastSeen time.Time `json:"last_seen"`
}

// ErrInvite means the invitation does not exist, was used or expired.
var ErrInvite = errors.New("convite inválido, já usado ou vencido")

// CreateInvite records a single-use invitation for the server called node. Only the hash of the
// token is kept.
func (s *Store) CreateInvite(hash, node string, expires time.Time) error {
	_, _ = s.db.Exec(`DELETE FROM node_invites WHERE expires_at < ?`, time.Now().Unix())
	_, err := s.db.Exec(`INSERT INTO node_invites(hash, node, expires_at) VALUES(?,?,?)`, hash, node, expires.Unix())
	return err
}

// RedeemInvite consumes the invitation and returns the server name it was made for. It succeeds at
// most once per invitation, even with two agents racing.
func (s *Store) RedeemInvite(hash string) (string, error) {
	var node string
	err := s.db.QueryRow(`DELETE FROM node_invites WHERE hash = ? AND expires_at >= ? RETURNING node`, hash, time.Now().Unix()).Scan(&node)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrInvite
	}
	return node, err
}

// PendingInvites lists the servers that have a valid invitation and have not joined yet.
func (s *Store) PendingInvites() []string {
	rows, err := s.db.Query(`SELECT DISTINCT node FROM node_invites WHERE expires_at >= ? ORDER BY node`, time.Now().Unix())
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

// AddNode records a server that just joined, replacing the certificate of one that joined again.
func (s *Store) AddNode(n Node) error {
	_, err := s.db.Exec(`INSERT INTO nodes(name, cert_fp, public_ip, hostname, os, arch, version, created_at, last_seen)
		VALUES(?,?,?,?,?,?,?,?,?)
		ON CONFLICT(name) DO UPDATE SET cert_fp=excluded.cert_fp, public_ip=excluded.public_ip, hostname=excluded.hostname,
			os=excluded.os, arch=excluded.arch, version=excluded.version, last_seen=excluded.last_seen`,
		n.Name, n.CertFP, n.PublicIP, n.Hostname, n.OS, n.Arch, n.Version, n.Created.Unix(), n.LastSeen.Unix())
	return err
}

// TouchNode records that the server answered, with what it says about itself.
func (s *Store) TouchNode(name, ip, hostname, version string, seen time.Time) {
	_, _ = s.db.Exec(`UPDATE nodes SET public_ip = CASE WHEN ? = '' THEN public_ip ELSE ? END, hostname = ?, version = ?, last_seen = ? WHERE name = ?`,
		ip, ip, hostname, version, seen.Unix(), name)
}

// NodeByFP finds the server whose agent holds the certificate with this fingerprint.
func (s *Store) NodeByFP(fp string) (Node, bool) {
	return s.nodeWhere(`cert_fp = ?`, fp)
}

// GetNode returns one server.
func (s *Store) GetNode(name string) (Node, bool) {
	return s.nodeWhere(`name = ?`, name)
}

func (s *Store) nodeWhere(cond string, arg any) (Node, bool) {
	var n Node
	var created, seen int64
	err := s.db.QueryRow(`SELECT name, cert_fp, public_ip, hostname, os, arch, version, created_at, last_seen FROM nodes WHERE `+cond, arg).
		Scan(&n.Name, &n.CertFP, &n.PublicIP, &n.Hostname, &n.OS, &n.Arch, &n.Version, &created, &seen)
	if err != nil {
		return Node{}, false
	}
	n.Created, n.LastSeen = time.Unix(created, 0), time.Unix(seen, 0)
	return n, true
}

// ListNodes returns the other servers, by name.
func (s *Store) ListNodes() []Node {
	rows, err := s.db.Query(`SELECT name, cert_fp, public_ip, hostname, os, arch, version, created_at, last_seen FROM nodes ORDER BY name`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []Node
	for rows.Next() {
		var n Node
		var created, seen int64
		if rows.Scan(&n.Name, &n.CertFP, &n.PublicIP, &n.Hostname, &n.OS, &n.Arch, &n.Version, &created, &seen) == nil {
			n.Created, n.LastSeen = time.Unix(created, 0), time.Unix(seen, 0)
			out = append(out, n)
		}
	}
	return out
}

// DeleteNode forgets a server: its certificate stops working at the next connection.
func (s *Store) DeleteNode(name string) error {
	res, err := s.db.Exec(`DELETE FROM nodes WHERE name = ?`, name)
	if err != nil {
		return err
	}
	_, _ = s.db.Exec(`DELETE FROM node_invites WHERE node = ?`, name)
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	return nil
}
