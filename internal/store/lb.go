package store

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// LBGroup is a DNS load-balancing group identified by the leader app's main domain (docs/adr/0011).
type LBGroup struct {
	Domain    string     `json:"domain"`
	Leader    string     `json:"leader"`
	CreatedAt time.Time  `json:"created_at"`
	Members   []LBMember `json:"members"`
}

// LBMember is one app participating in an LBGroup.
type LBMember struct {
	Domain   string `json:"domain"`
	App      string `json:"app"`
	Position int    `json:"position"`
	Leader   bool   `json:"leader"`
}

func cleanDomain(d string) string {
	return strings.ToLower(strings.TrimSuffix(strings.TrimSpace(d), "."))
}

// ListLBGroups returns every configured DNS load-balancing group ordered by domain.
func (s *Store) ListLBGroups() []LBGroup {
	rows, err := s.db.Query(`SELECT domain, created_at FROM lb_groups ORDER BY domain`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var domains []string
	var created []int64
	for rows.Next() {
		var d string
		var ts int64
		if rows.Scan(&d, &ts) == nil {
			domains = append(domains, d)
			created = append(created, ts)
		}
	}
	out := make([]LBGroup, 0, len(domains))
	for i, d := range domains {
		g := s.loadLBGroup(d, created[i])
		out = append(out, g)
	}
	return out
}

// GetLBGroup returns the DNS load-balancing group for domain, if one exists.
func (s *Store) GetLBGroup(domain string) (LBGroup, bool) {
	domain = cleanDomain(domain)
	if domain == "" {
		return LBGroup{}, false
	}
	var ts int64
	if err := s.db.QueryRow(`SELECT created_at FROM lb_groups WHERE domain = ?`, domain).Scan(&ts); err != nil {
		return LBGroup{}, false
	}
	return s.loadLBGroup(domain, ts), true
}

func (s *Store) loadLBGroup(domain string, created int64) LBGroup {
	g := LBGroup{Domain: domain, CreatedAt: time.Unix(created, 0)}
	var leader string
	_ = s.db.QueryRow(`SELECT name FROM apps WHERE domain = ?`, domain).Scan(&leader)
	g.Leader = leader
	rows, err := s.db.Query(`SELECT app, position FROM lb_members WHERE domain = ? ORDER BY position, app`, domain)
	if err != nil {
		return g
	}
	defer rows.Close()
	for rows.Next() {
		var m LBMember
		m.Domain = domain
		if rows.Scan(&m.App, &m.Position) == nil {
			m.Leader = leader != "" && m.App == leader
			g.Members = append(g.Members, m)
		}
	}
	return g
}

// LBGroupOfApp returns the domain of the LB group app belongs to, if any.
func (s *Store) LBGroupOfApp(app string) (string, bool) {
	var dom string
	if err := s.db.QueryRow(`SELECT domain FROM lb_members WHERE app = ?`, app).Scan(&dom); err != nil {
		return "", false
	}
	return dom, true
}

// AddLBMember adds appName to the DNS load-balancing group for domain, creating the group with the
// leader app when it does not exist yet. Enforces the invariants:
//   - domain is the main domain of exactly one leader app;
//   - every member is either the leader or a clone of it (cloned_from == leader);
//   - every member runs on a remote server with Edge == "node";
//   - no two members of the same group share a server;
//   - an app belongs to at most one group.
func (s *Store) AddLBMember(domain, appName string) (LBGroup, error) {
	domain = cleanDomain(domain)
	appName = strings.TrimSpace(appName)
	if domain == "" {
		return LBGroup{}, errors.New("domínio do balanceamento não informado")
	}
	if appName == "" {
		return LBGroup{}, errors.New("aplicação não informada")
	}

	tx, err := s.db.Begin()
	if err != nil {
		return LBGroup{}, err
	}
	defer tx.Rollback()

	leader, err := scanApp(tx.QueryRow(`SELECT `+appCols+` FROM apps WHERE domain = ?`, domain))
	if errors.Is(err, sql.ErrNoRows) {
		return LBGroup{}, fmt.Errorf("nenhuma aplicação tem %q como domínio principal", domain)
	}
	if err != nil {
		return LBGroup{}, err
	}
	if !leader.EdgeOnNode() {
		return LBGroup{}, fmt.Errorf("a aplicação líder %s precisa ter borda no próprio servidor (edge=node) em um servidor remoto", leader.Name)
	}

	member, err := scanApp(tx.QueryRow(`SELECT `+appCols+` FROM apps WHERE name = ?`, appName))
	if errors.Is(err, sql.ErrNoRows) {
		return LBGroup{}, fmt.Errorf("aplicação %q não encontrada: %w", appName, ErrNotFound)
	}
	if err != nil {
		return LBGroup{}, err
	}
	if member.Name != leader.Name && member.ClonedFrom != leader.Name {
		return LBGroup{}, fmt.Errorf("a aplicação %s não é um clone do líder %s (cloned_from=%q)", member.Name, leader.Name, member.ClonedFrom)
	}
	if !member.EdgeOnNode() {
		return LBGroup{}, fmt.Errorf("a aplicação %s precisa ter borda no próprio servidor (edge=node) em um servidor remoto", member.Name)
	}

	var curGroup string
	err = tx.QueryRow(`SELECT domain FROM lb_members WHERE app = ?`, member.Name).Scan(&curGroup)
	if err == nil {
		if curGroup == domain {
			return LBGroup{}, fmt.Errorf("%s já faz parte do balanceamento de %s: %w", member.Name, domain, ErrExists)
		}
		return LBGroup{}, fmt.Errorf("%s já pertence ao balanceamento de %s (uma aplicação só pode estar em um grupo)", member.Name, curGroup)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return LBGroup{}, err
	}

	// Ensure the group exists; if it is new, also check the leader is not in another group and seed it.
	var created int64
	err = tx.QueryRow(`SELECT created_at FROM lb_groups WHERE domain = ?`, domain).Scan(&created)
	groupExists := err == nil
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return LBGroup{}, err
	}
	if !groupExists {
		var leaderGroup string
		if lerr := tx.QueryRow(`SELECT domain FROM lb_members WHERE app = ?`, leader.Name).Scan(&leaderGroup); lerr == nil {
			return LBGroup{}, fmt.Errorf("o líder %s já pertence ao balanceamento de %s", leader.Name, leaderGroup)
		} else if !errors.Is(lerr, sql.ErrNoRows) {
			return LBGroup{}, lerr
		}
		created = time.Now().Unix()
		if _, err := tx.Exec(`INSERT INTO lb_groups (domain, created_at) VALUES (?, ?)`, domain, created); err != nil {
			return LBGroup{}, err
		}
		if _, err := tx.Exec(`INSERT INTO lb_members (domain, app, position) VALUES (?, ?, 0)`, domain, leader.Name); err != nil {
			return LBGroup{}, err
		}
		if member.Name == leader.Name {
			if err := tx.Commit(); err != nil {
				return LBGroup{}, err
			}
			g, _ := s.GetLBGroup(domain)
			return g, nil
		}
	}

	// Verify distinct servers across all existing members and find the next position.
	rows, err := tx.Query(`SELECT m.app, m.position, a.node FROM lb_members m JOIN apps a ON a.name = m.app WHERE m.domain = ? ORDER BY m.position`, domain)
	if err != nil {
		return LBGroup{}, err
	}
	maxPos := -1
	var conflictApp string
	for rows.Next() {
		var existingApp, existingNode string
		var pos int
		if scanErr := rows.Scan(&existingApp, &pos, &existingNode); scanErr != nil {
			rows.Close()
			return LBGroup{}, scanErr
		}
		if pos > maxPos {
			maxPos = pos
		}
		if existingNode == member.Node && existingApp != member.Name {
			conflictApp = existingApp
		}
	}
	rows.Close()
	if conflictApp != "" {
		return LBGroup{}, fmt.Errorf("o servidor %s já atende este balanceamento com %s; cada membro precisa estar em um servidor diferente", member.Node, conflictApp)
	}

	if _, err := tx.Exec(`INSERT INTO lb_members (domain, app, position) VALUES (?, ?, ?)`, domain, member.Name, maxPos+1); err != nil {
		if isConstraint(err) {
			return LBGroup{}, ErrExists
		}
		return LBGroup{}, err
	}
	if err := tx.Commit(); err != nil {
		return LBGroup{}, err
	}
	g, _ := s.GetLBGroup(domain)
	return g, nil
}

// RemoveLBMember removes appName from the DNS load-balancing group for domain. The leader cannot
// be removed while other members remain. When the last member is removed, the group itself is
// deleted.
func (s *Store) RemoveLBMember(domain, appName string) error {
	domain = cleanDomain(domain)
	appName = strings.TrimSpace(appName)
	if domain == "" || appName == "" {
		return ErrNotFound
	}

	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	rows, err := tx.Query(`SELECT app FROM lb_members WHERE domain = ? ORDER BY position`, domain)
	if err != nil {
		return err
	}
	var members []string
	found := false
	for rows.Next() {
		var a string
		if rows.Scan(&a) == nil {
			members = append(members, a)
			if a == appName {
				found = true
			}
		}
	}
	rows.Close()
	if !found {
		return ErrNotFound
	}

	var leader string
	_ = tx.QueryRow(`SELECT name FROM apps WHERE domain = ?`, domain).Scan(&leader)
	if leader != "" && appName == leader && len(members) > 1 {
		return fmt.Errorf("não é possível remover o líder %s enquanto houver outros membros no balanceamento; promova outro clone ou remova os demais membros primeiro", appName)
	}

	if _, err := tx.Exec(`DELETE FROM lb_members WHERE domain = ? AND app = ?`, domain, appName); err != nil {
		return err
	}
	if len(members) == 1 {
		if _, err := tx.Exec(`DELETE FROM lb_groups WHERE domain = ?`, domain); err != nil {
			return err
		}
	}
	return tx.Commit()
}
