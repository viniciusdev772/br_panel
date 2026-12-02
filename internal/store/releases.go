package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// Release statuses. A release goes building -> failed, or building -> active -> retired (its image
// is still on disk, a rollback candidate) -> pruned (the row stays as history, image = "").
const (
	ReleaseBuilding = "building"
	ReleaseFailed   = "failed"
	ReleaseActive   = "active"
	ReleaseRetired  = "retired"
	ReleasePruned   = "pruned"
)

// maxReleaseRows is how many release rows of one app are kept, history included; older finished
// ones are deleted by PruneReleases.
const maxReleaseRows = 200

// ErrNoKey is returned when a secret has to be sealed or opened and the panel has no key (see
// UseKey). Nothing is ever stored in plain text instead.
var ErrNoKey = errors.New("a chave de criptografia do painel não está disponível")

// Release is one deployed (or attempted) version of a docker app.
type Release struct {
	ID                int64
	App               string
	Seq               int
	Created, Finished time.Time
	Reason, Commit    string
	CommitMsg         string
	Image, ImageID    string // tag brpanel/<app>:r<seq> and the image ID (never a RepoDigest)
	Status, Error     string
	Owner             string // resolved "uid:gid" of the image user
	PortOff, Stride   int
	Instances         int
	Snapshot          ReleaseSnapshot // what a rollback needs; Env is sealed in the database
}

// ReleaseSnapshot is the configuration a release ran with, independent of later edits to the app.
type ReleaseSnapshot struct {
	Env           string
	Spec          DockerSpec
	StartCmd      string
	MemoryMB      int
	CPUPercent    int
	ContainerPort int
	ComposeModel  string // path relative to the app dir
}

const releaseCols = `id, app, seq, created, finished, reason, commit_sha, commit_msg, image, image_id, status, port_off, stride, instances, owner, snapshot, error`

func (s *Store) scanRelease(r rowScanner) (Release, error) {
	var rel Release
	var created, finished int64
	var snap string
	err := r.Scan(&rel.ID, &rel.App, &rel.Seq, &created, &finished, &rel.Reason, &rel.Commit, &rel.CommitMsg, &rel.Image, &rel.ImageID,
		&rel.Status, &rel.PortOff, &rel.Stride, &rel.Instances, &rel.Owner, &snap, &rel.Error)
	if err != nil {
		return rel, err
	}
	rel.Created = time.Unix(created, 0)
	if finished > 0 {
		rel.Finished = time.Unix(finished, 0)
	}
	if snap != "" {
		_ = json.Unmarshal([]byte(snap), &rel.Snapshot) // a damaged snapshot only disables rollback to it
		if env, err := s.unseal(rel.Snapshot.Env); err == nil {
			rel.Snapshot.Env = env
		} else {
			rel.Snapshot.Env = "" // wrong or missing key: never hand back the sealed text as if it were the env
		}
	}
	return rel, nil
}

// sealSnapshot is the JSON stored in the snapshot column, with Env sealed.
func (s *Store) sealSnapshot(snap ReleaseSnapshot) (string, error) {
	if snap.Env != "" {
		sealed, err := s.seal(snap.Env)
		if err != nil {
			return "", err
		}
		snap.Env = sealed
	}
	b, err := json.Marshal(snap)
	return string(b), err
}

// BeginRelease records the start of a build as the next release of the app (seq = highest + 1).
func (s *Store) BeginRelease(app, reason, commit, msg string, snap ReleaseSnapshot) (Release, error) {
	raw, err := s.sealSnapshot(snap)
	if err != nil {
		return Release{}, err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return Release{}, err
	}
	defer tx.Rollback()
	var seq int
	if err := tx.QueryRow(`SELECT COALESCE(MAX(seq), 0) + 1 FROM releases WHERE app = ?`, app).Scan(&seq); err != nil {
		return Release{}, err
	}
	res, err := tx.Exec(`INSERT INTO releases (app, seq, created, reason, commit_sha, commit_msg, status, snapshot) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		app, seq, time.Now().Unix(), reason, commit, msg, ReleaseBuilding, raw)
	if err != nil {
		return Release{}, err
	}
	id, _ := res.LastInsertId()
	if err := tx.Commit(); err != nil {
		return Release{}, err
	}
	rel, ok := s.releaseByID(id)
	if !ok {
		return Release{}, errors.New("release não encontrada depois de criada")
	}
	return rel, nil
}

func (s *Store) releaseByID(id int64) (Release, bool) {
	r, err := s.scanRelease(s.db.QueryRow(`SELECT `+releaseCols+` FROM releases WHERE id = ?`, id))
	return r, err == nil
}

// FinishRelease ends a build: status is ReleaseFailed or ReleaseRetired (built, not yet in
// service); ActivateRelease makes it active. image and imageID are what the build produced.
func (s *Store) FinishRelease(id int64, status, image, imageID, errMsg string) error {
	res, err := s.db.Exec(`UPDATE releases SET status = ?, image = ?, image_id = ?, error = ?, finished = ? WHERE id = ?`,
		status, image, imageID, errMsg, time.Now().Unix(), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("release %d não existe", id)
	}
	return nil
}

// SetReleaseOwner caches the resolved uid:gid of the image user.
func (s *Store) SetReleaseOwner(id int64, owner string) error {
	_, err := s.db.Exec(`UPDATE releases SET owner = ? WHERE id = ?`, owner, id)
	return err
}

// ActivateRelease puts a release in service in one transaction: the previous active release
// becomes retired, this one active with the port block and instance count it runs with, and the
// app's live-state columns follow. Only a release of that app that did not fail can be activated.
func (s *Store) ActivateRelease(app string, id int64, off, stride, instances int) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var status string
	err = tx.QueryRow(`SELECT status FROM releases WHERE id = ? AND app = ?`, id, app).Scan(&status)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("release %d não pertence à aplicação %s", id, app)
	}
	if err != nil {
		return err
	}
	if status == ReleaseFailed || status == ReleasePruned || status == ReleaseBuilding {
		return fmt.Errorf("a release %d está em %q e não pode ser ativada", id, status)
	}
	if _, err := tx.Exec(`UPDATE releases SET status = ? WHERE app = ? AND status = ? AND id != ?`, ReleaseRetired, app, ReleaseActive, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE releases SET status = ?, port_off = ?, stride = ?, instances = ?, error = '' WHERE id = ?`, ReleaseActive, off, stride, instances, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE apps SET active_release = ?, port_off = ?, active_n = ? WHERE name = ?`, id, off, instances, app); err != nil {
		return err
	}
	return tx.Commit()
}

// RetractRelease undoes ActivateRelease for an app that had no release in service before: the
// release becomes failed with errMsg and the app's live-state columns are cleared, so nothing
// counts as running when the activation failed after the database said it was.
func (s *Store) RetractRelease(app string, id int64, errMsg string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`UPDATE releases SET status = ?, error = ?, finished = ? WHERE id = ? AND app = ?`,
		ReleaseFailed, errMsg, time.Now().Unix(), id, app); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE apps SET active_release = 0, port_off = 0, active_n = 0 WHERE name = ? AND active_release = ?`, app, id); err != nil {
		return err
	}
	return tx.Commit()
}

// ListReleases returns the newest releases of an app first (limit <= 0 means all).
func (s *Store) ListReleases(app string, limit int) []Release {
	if limit <= 0 {
		limit = -1 // SQLite: no limit
	}
	rows, err := s.db.Query(`SELECT `+releaseCols+` FROM releases WHERE app = ? ORDER BY seq DESC LIMIT ?`, app, limit)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []Release
	for rows.Next() {
		if r, err := s.scanRelease(rows); err == nil {
			out = append(out, r)
		}
	}
	return out
}

// GetRelease returns release number seq of the app.
func (s *Store) GetRelease(app string, seq int) (Release, bool) {
	r, err := s.scanRelease(s.db.QueryRow(`SELECT `+releaseCols+` FROM releases WHERE app = ? AND seq = ?`, app, seq))
	return r, err == nil
}

// ActiveRelease returns the release in service.
func (s *Store) ActiveRelease(app string) (Release, bool) {
	r, err := s.scanRelease(s.db.QueryRow(`SELECT `+releaseCols+` FROM releases WHERE app = ? AND status = ?`, app, ReleaseActive))
	return r, err == nil
}

// PruneReleases applies the retention window: counting from the newest, the active and retired
// releases take up to `keep` places and stay (they are what a rollback can go back to), and the
// active one stays wherever it is; a failed row stays only while
// it is among the newest `keep` rows, as recent history. Failed rows never take a place of the
// window: a run of failed deploys must not push the last good version out. Everything else
// becomes ReleasePruned (the row remains as history, its image is cleared) and is returned as it
// was before, so the caller can remove its image tags. A tag can be shared (a rollback release
// reuses its target's), so delete one only when ImageReferenced says no row uses it any more.
// Rows beyond the newest 200 that are finished are deleted.
func (s *Store) PruneReleases(app string, keep int) []Release {
	keep = max(keep, 1)
	all := s.ListReleases(app, 0) // newest first
	var pruned []Release
	slots := 0 // places of the window taken, newest first, by the active and retired releases
	for i, r := range all {
		switch r.Status {
		case ReleaseActive:
			slots++
			continue
		case ReleaseBuilding, ReleasePruned:
			continue
		case ReleaseFailed:
			if i < keep {
				continue
			}
		default: // retired: a rollback target
			if slots < keep {
				slots++
				continue
			}
		}
		if _, err := s.db.Exec(`UPDATE releases SET status = ?, image = '', image_id = '' WHERE id = ?`, ReleasePruned, r.ID); err == nil {
			pruned = append(pruned, r)
		}
	}
	if len(all) > maxReleaseRows {
		for _, r := range all[maxReleaseRows:] {
			if r.Status != ReleaseActive && r.Status != ReleaseBuilding {
				_, _ = s.db.Exec(`DELETE FROM releases WHERE id = ?`, r.ID)
			}
		}
	}
	return pruned
}

// ImageReferenced reports whether any release that still owns an image (not pruned) uses the tag.
func (s *Store) ImageReferenced(image string) bool {
	if image == "" {
		return false
	}
	var n int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM releases WHERE image = ? AND status != ?`, image, ReleasePruned).Scan(&n)
	return n > 0
}

// SweepBuilding marks every release still building that was created at or before `before` as
// failed. It runs at panel start: a restart or a self-update killed the build.
func (s *Store) SweepBuilding(before time.Time) {
	_, _ = s.db.Exec(`UPDATE releases SET status = ?, error = ?, finished = ? WHERE status = ? AND created <= ?`,
		ReleaseFailed, "interrompida pelo reinício do painel", time.Now().Unix(), ReleaseBuilding, before.Unix())
}

// ErrReleaseBusy is returned when a release cannot be dropped because it is in service or being built.
var ErrReleaseBusy = errors.New("a versão está no ar ou sendo construída")

// DropRelease turns one finished release into history: its row stays, its image is cleared (the
// caller removes the tag when ImageReferenced says nothing else uses it). The release in service
// and one being built are refused. It returns the row as it was.
func (s *Store) DropRelease(app string, seq int) (Release, error) {
	r, ok := s.GetRelease(app, seq)
	if !ok {
		return Release{}, errors.New("essa versão não existe")
	}
	switch r.Status {
	case ReleaseActive, ReleaseBuilding:
		return r, ErrReleaseBusy
	case ReleasePruned:
		return r, errors.New("essa versão já foi removida")
	}
	if _, err := s.db.Exec(`UPDATE releases SET status = ?, image = '', image_id = '' WHERE id = ?`, ReleasePruned, r.ID); err != nil {
		return r, err
	}
	return r, nil
}
