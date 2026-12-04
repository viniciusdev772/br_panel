package store

import (
	"database/sql"
	"errors"
	"fmt"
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
	// WGIP is the server's address in the private WireGuard network (10.77.0.N, no prefix) and
	// WGPubKey its WireGuard public key; both empty until the network was set up.
	WGIP     string `json:"wg_ip"`
	WGPubKey string `json:"-"`
}

// WGNet is the private network between the servers; the panel's own server is WGHub.
const (
	WGNet = "10.77.0.0/24"
	WGHub = "10.77.0.1"
)

// ErrWGFull means the private network has no free address left.
var ErrWGFull = errors.New("a rede privada não tem mais endereços livres (máximo de 253 servidores)")

// AssignWGIP gives the server its address in the private network, keeping the one it already has.
func (s *Store) AssignWGIP(name string) (string, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	var cur string
	if err := tx.QueryRow(`SELECT wg_ip FROM nodes WHERE name = ?`, name).Scan(&cur); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", ErrNotFound
		}
		return "", err
	}
	if cur != "" {
		return cur, nil
	}
	taken := map[string]bool{WGHub: true}
	rows, err := tx.Query(`SELECT wg_ip FROM nodes WHERE wg_ip != ''`)
	if err != nil {
		return "", err
	}
	for rows.Next() {
		var ip string
		if rows.Scan(&ip) == nil {
			taken[ip] = true
		}
	}
	rows.Close()
	for i := 2; i <= 254; i++ {
		ip := fmt.Sprintf("10.77.0.%d", i)
		if taken[ip] {
			continue
		}
		if _, err := tx.Exec(`UPDATE nodes SET wg_ip = ? WHERE name = ?`, ip, name); err != nil {
			return "", err
		}
		return ip, tx.Commit()
	}
	return "", ErrWGFull
}

// SetNodeWGKey records the WireGuard public key the server reported.
func (s *Store) SetNodeWGKey(name, pubkey string) error {
	_, err := s.db.Exec(`UPDATE nodes SET wg_pubkey = ? WHERE name = ?`, pubkey, name)
	return err
}

// NodeApps lists the apps and the databases that run on the server called name.
func (s *Store) NodeApps(name string) (apps, dbs []string) {
	for _, a := range s.List() {
		if a.Node == name {
			apps = append(apps, a.Name)
		}
	}
	for _, d := range s.ListDatabases() {
		if d.Node == name {
			dbs = append(dbs, d.Name)
		}
	}
	return apps, dbs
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
		ON CONFLICT(name) DO UPDATE SET cert_fp=excluded.cert_fp, prev_cert_fp='', public_ip=excluded.public_ip, hostname=excluded.hostname,
			os=excluded.os, arch=excluded.arch, version=excluded.version, last_seen=excluded.last_seen`,
		n.Name, n.CertFP, n.PublicIP, n.Hostname, n.OS, n.Arch, n.Version, n.Created.Unix(), n.LastSeen.Unix())
	return err
}

// TouchNode records that the server answered, with what it says about itself.
func (s *Store) TouchNode(name, ip, hostname, version string, seen time.Time) {
	_, _ = s.db.Exec(`UPDATE nodes SET public_ip = CASE WHEN ? = '' THEN public_ip ELSE ? END, hostname = ?, version = ?, last_seen = ? WHERE name = ?`,
		ip, ip, hostname, version, seen.Unix(), name)
}

// RenewNode records a new certificate fingerprint for a server in one statement. The certificate the
// agent proved itself with stays valid (as prev_cert_fp) until the new one is first used
// (ConfirmCert): if the reply with the new certificate is lost, the agent still holds the old one and
// must not be locked out. Renewing again from that previous certificate is allowed; from any other
// fingerprint it fails, so a removed server or a concurrent renewal cannot win.
func (s *Store) RenewNode(name, oldFP, newFP string) error {
	res, err := s.db.Exec(`UPDATE nodes
		SET prev_cert_fp = CASE WHEN cert_fp = ? THEN cert_fp ELSE prev_cert_fp END, cert_fp = ?
		WHERE name = ? AND (cert_fp = ? OR (prev_cert_fp <> '' AND prev_cert_fp = ?))`, oldFP, newFP, name, oldFP, oldFP)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return sql.ErrNoRows
	}
	return nil
}

// ConfirmCert retires the previous certificate of a server once the agent connects with the current
// one (fp): from then on only the new certificate works.
func (s *Store) ConfirmCert(name, fp string) {
	_, _ = s.db.Exec(`UPDATE nodes SET prev_cert_fp = '' WHERE name = ? AND cert_fp = ? AND prev_cert_fp <> ''`, name, fp)
}

// NodeByFP finds the server whose agent holds the certificate with this fingerprint: the current
// one, or the previous one while a renewal is not yet confirmed.
func (s *Store) NodeByFP(fp string) (Node, bool) {
	if fp == "" {
		return Node{}, false
	}
	if n, ok := s.nodeWhere(`cert_fp = ?`, fp); ok {
		return n, true
	}
	return s.nodeWhere(`prev_cert_fp = ?`, fp)
}

// GetNode returns one server.
func (s *Store) GetNode(name string) (Node, bool) {
	return s.nodeWhere(`name = ?`, name)
}

func (s *Store) nodeWhere(cond string, arg any) (Node, bool) {
	var n Node
	var created, seen int64
	err := s.db.QueryRow(`SELECT name, cert_fp, public_ip, hostname, os, arch, version, created_at, last_seen, wg_ip, wg_pubkey FROM nodes WHERE `+cond, arg).
		Scan(&n.Name, &n.CertFP, &n.PublicIP, &n.Hostname, &n.OS, &n.Arch, &n.Version, &created, &seen, &n.WGIP, &n.WGPubKey)
	if err != nil {
		return Node{}, false
	}
	n.Created, n.LastSeen = time.Unix(created, 0), time.Unix(seen, 0)
	return n, true
}

// ListNodes returns the other servers, by name.
func (s *Store) ListNodes() []Node {
	rows, err := s.db.Query(`SELECT name, cert_fp, public_ip, hostname, os, arch, version, created_at, last_seen, wg_ip, wg_pubkey FROM nodes ORDER BY name`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []Node
	for rows.Next() {
		var n Node
		var created, seen int64
		if rows.Scan(&n.Name, &n.CertFP, &n.PublicIP, &n.Hostname, &n.OS, &n.Arch, &n.Version, &created, &seen, &n.WGIP, &n.WGPubKey) == nil {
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
	_ = s.DeleteTargetPoints("host:" + name)
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	return nil
}
