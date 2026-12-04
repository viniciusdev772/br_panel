package store

import (
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// Project groups apps and databases (its services), like a project of EasyPanel. Projects have
// their own name space: a project may share its name with an app. A service belongs to at most
// one project (apps.project / databases.project, "" = none).
type Project struct {
	Name        string
	Title       string
	Description string
	CreatedAt   time.Time
}

// ErrNoProject is returned when a service is put in a project that does not exist.
var ErrNoProject = errors.New("projeto não encontrado")

// ProjectInUseError refuses to delete a project that still has services: deleting the project
// never deletes, nor silently releases, what is in it.
type ProjectInUseError struct {
	Apps, Databases int
}

func (e *ProjectInUseError) Error() string {
	return fmt.Sprintf("o projeto ainda tem %d aplicação(ões) e %d banco(s)", e.Apps, e.Databases)
}

// CreateProject inserts a project; ErrExists when the name is taken by another project.
func (s *Store) CreateProject(p Project) error {
	_, err := s.db.Exec(`INSERT INTO projects (name, title, description, created_at) VALUES (?, ?, ?, ?)`,
		p.Name, p.Title, p.Description, time.Now().Unix())
	if isConstraint(err) {
		return ErrExists
	}
	return err
}

func scanProject(r rowScanner) (Project, error) {
	var p Project
	var created int64
	err := r.Scan(&p.Name, &p.Title, &p.Description, &created)
	p.CreatedAt = time.Unix(created, 0)
	return p, err
}

// GetProject returns the project called name.
func (s *Store) GetProject(name string) (Project, bool) {
	p, err := scanProject(s.db.QueryRow(`SELECT name, title, description, created_at FROM projects WHERE name = ?`, name))
	return p, err == nil
}

// ListProjects returns every project, ordered by name.
func (s *Store) ListProjects() []Project {
	rows, err := s.db.Query(`SELECT name, title, description, created_at FROM projects ORDER BY name`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []Project
	for rows.Next() {
		if p, err := scanProject(rows); err == nil {
			out = append(out, p)
		}
	}
	return out
}

// UpdateProject changes the title and the description of a project; ErrNotFound when it is missing.
func (s *Store) UpdateProject(name, title, description string) error {
	res, err := s.db.Exec(`UPDATE projects SET title = ?, description = ? WHERE name = ?`, title, description, name)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// DeleteProject removes an empty project. It returns ErrNotFound when the project is missing and a
// *ProjectInUseError while an app or a database still belongs to it; the check and the delete are
// one transaction, so a service added in between cannot be left pointing at nothing.
func (s *Store) DeleteProject(name string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var in ProjectInUseError
	if err := tx.QueryRow(`SELECT (SELECT COUNT(*) FROM apps WHERE project = ?), (SELECT COUNT(*) FROM databases WHERE project = ?)`,
		name, name).Scan(&in.Apps, &in.Databases); err != nil {
		return err
	}
	if in.Apps > 0 || in.Databases > 0 {
		return &in
	}
	res, err := tx.Exec(`DELETE FROM projects WHERE name = ?`, name)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return tx.Commit()
}

// SetAppProject puts an app in a project ("" takes it out of any). ErrNotFound when the app is
// missing, ErrNoProject when the project is.
func (s *Store) SetAppProject(app, project string) error {
	return s.setProject("apps", app, project)
}

// SetDatabaseProject is SetAppProject for a database.
func (s *Store) SetDatabaseProject(db, project string) error {
	return s.setProject("databases", db, project)
}

// setProject writes the project column of table ("apps" or "databases", never user input).
func (s *Store) setProject(table, name, project string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := projectExists(tx, project); err != nil {
		return err
	}
	res, err := tx.Exec(`UPDATE `+table+` SET project = ? WHERE name = ?`, project, name)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return tx.Commit()
}

// projectExists is nil for "" (no project) and for a project that exists.
func projectExists(q interface {
	QueryRow(string, ...any) *sql.Row
}, project string) error {
	if project == "" {
		return nil
	}
	var n int
	if err := q.QueryRow(`SELECT COUNT(*) FROM projects WHERE name = ?`, project).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		return ErrNoProject
	}
	return nil
}
