package store

import (
	"database/sql"
	"fmt"
	"time"
)

// AdoptedApp is an app of an old panel with everything attached to it, as the main panel
// records it (internal/server/adopt.go builds it after validating every field).
type AdoptedApp struct {
	App          App
	Mounts       []Mount
	Jobs         []Job
	Releases     []AdoptedRelease
	VolumeBackup string
	BackupTarget string
	DeployToken  string // SHA-256 of the deploy URL secret
}

// AdoptedRelease is a release row to keep; Active marks the one the app is running.
type AdoptedRelease struct {
	Release Release
	Active  bool
}

// AdoptedDatabase is a database of an old panel; BackupTarget names an S3 destination.
type AdoptedDatabase struct {
	Database     Database
	BackupTarget string
}

// AdoptAll records everything an old panel handed over, on the server called node, in ONE
// transaction: either all of it is recorded or nothing is. Nothing here touches the machines:
// the apps and databases are recorded as running (status deployed / ready), because they are.
// Registries and S3 destinations whose name already exists are kept as they are.
func (s *Store) AdoptAll(node string, apps []AdoptedApp, dbs []AdoptedDatabase, regs []Registry, targets []BackupTarget) error {
	// Seal before opening the transaction: a missing key must fail without side effects.
	sealedRegs := make([]string, len(regs))
	for i, g := range regs {
		v, err := s.seal(g.Password)
		if err != nil {
			return err
		}
		sealedRegs[i] = v
	}
	sealedTargets := make([]string, len(targets))
	for i, t := range targets {
		v, err := s.seal(t.SecretKey)
		if err != nil {
			return err
		}
		sealedTargets[i] = v
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := time.Now().Unix()
	for i, g := range regs {
		if _, err := tx.Exec(`INSERT OR IGNORE INTO registries (name, server, username, password, created) VALUES (?, ?, ?, ?, ?)`,
			g.Name, g.Server, g.Username, sealedRegs[i], now); err != nil {
			return fmt.Errorf("registro %s: %w", g.Name, err)
		}
	}
	for i, t := range targets {
		if t.Keep <= 0 {
			t.Keep = DefaultKeepBackups
		}
		if _, err := tx.Exec(`INSERT OR IGNORE INTO backup_targets (name, endpoint, region, bucket, prefix, access_key, secret_key, path_style, keep, created) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			t.Name, t.Endpoint, t.Region, t.Bucket, t.Prefix, t.AccessKey, sealedTargets[i], b2i(t.PathStyle), t.Keep, now); err != nil {
			return fmt.Errorf("destino de backup %s: %w", t.Name, err)
		}
	}
	for _, d := range dbs {
		var n int
		if err := tx.QueryRow(`SELECT (SELECT COUNT(*) FROM apps WHERE name = ?) + (SELECT COUNT(*) FROM databases WHERE name = ?)`, d.Database.Name, d.Database.Name).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			return fmt.Errorf("%s: %w", d.Database.Name, ErrExists)
		}
		x := d.Database
		sched := x.BackupSchedule
		if sched == "" {
			sched = "off"
		}
		// Adopted databases come in without a project: the old panel's projects are not carried over.
		if _, err := tx.Exec(`INSERT INTO databases (`+dbCols+`, backup_target) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, '', ?)`,
			x.Name, x.Kind, x.Port, x.Username, x.Password, x.DBName, b2i(x.Public), DBReady, sched, now, x.Runtime, x.Image, node,
			x.Version, x.Extensions, x.MemoryMB, x.CPUPercent, d.BackupTarget); err != nil {
			return fmt.Errorf("banco %s: %w", x.Name, err)
		}
	}
	for _, ad := range apps {
		if err := adoptApp(tx, node, ad, now, s.sealSnapshot); err != nil {
			return fmt.Errorf("%s: %w", ad.App.Name, err)
		}
	}
	return tx.Commit()
}

func adoptApp(tx *sql.Tx, node string, ad AdoptedApp, now int64, seal func(ReleaseSnapshot) (string, error)) error {
	a := ad.App
	var taken int
	if err := tx.QueryRow(`SELECT (SELECT COUNT(*) FROM apps WHERE name = ?) + (SELECT COUNT(*) FROM databases WHERE name = ?)`, a.Name, a.Name).Scan(&taken); err != nil {
		return err
	}
	if taken > 0 {
		return ErrExists
	}
	_, err := tx.Exec(`INSERT INTO apps (name, repo, branch, build_cmd, start_cmd, port, domain, auto_deploy, env, replicas, memory_mb, cpu_percent, rate_limit, autoscale, root_dir, watch_paths, runtime, docker, status, last_deploy, created_at, node, web, kind, port_off, active_n, volume_backup, backup_target, deploy_token)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		a.Name, a.Repo, a.Branch, a.BuildCmd, a.StartCmd, a.Port, a.Domain, b2i(a.AutoDeploy), a.Env, max(a.Replicas, 1), a.MemoryMB, a.CPUPercent, a.RateLimit,
		a.autoscaleJSON(), a.RootDir, a.WatchPaths, a.Runtime, a.dockerJSON(), StatusDeployed, now, now, node, a.Web.json(), a.Kind, a.PortOff, a.ActiveN,
		orOff(ad.VolumeBackup), ad.BackupTarget, ad.DeployToken)
	if isConstraint(err) {
		return ErrExists
	}
	if err != nil {
		return err
	}
	for _, m := range ad.Mounts {
		if _, err := tx.Exec(`INSERT INTO mounts (app, name, kind, source, target, content) VALUES (?, ?, ?, ?, ?, ?)`, a.Name, m.Name, m.Kind, m.Source, m.Target, m.Content); err != nil {
			return fmt.Errorf("pasta %s: %w", m.Name, err)
		}
	}
	for _, j := range ad.Jobs {
		if j.Timeout <= 0 {
			j.Timeout = JobTimeoutDefault
		}
		if _, err := tx.Exec(`INSERT INTO jobs (app, name, schedule, command, service, enabled, timeout) VALUES (?, ?, ?, ?, ?, ?, ?)`,
			a.Name, j.Name, j.Schedule, j.Command, j.Service, b2i(j.Enabled), j.Timeout); err != nil {
			return fmt.Errorf("tarefa %s: %w", j.Name, err)
		}
	}
	var active int64
	for _, r := range ad.Releases {
		raw, err := seal(r.Release.Snapshot)
		if err != nil {
			return err
		}
		res, err := tx.Exec(`INSERT INTO releases (app, seq, created, finished, reason, commit_sha, commit_msg, image, image_id, status, port_off, stride, instances, owner, snapshot, error)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, '')`,
			a.Name, r.Release.Seq, r.Release.Created.Unix(), tsOrZero(r.Release.Finished), r.Release.Reason, r.Release.Commit, r.Release.CommitMsg, r.Release.Image,
			r.Release.ImageID, r.Release.Status, r.Release.PortOff, r.Release.Stride, r.Release.Instances, r.Release.Owner, raw)
		if err != nil {
			return fmt.Errorf("versão %d: %w", r.Release.Seq, err)
		}
		if r.Active {
			active, _ = res.LastInsertId()
		}
	}
	if active != 0 {
		if _, err := tx.Exec(`UPDATE apps SET active_release = ? WHERE name = ?`, active, a.Name); err != nil {
			return err
		}
	}
	return nil
}

func tsOrZero(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.Unix()
}

func orOff(s string) string {
	if s == "" {
		return "off"
	}
	return s
}
