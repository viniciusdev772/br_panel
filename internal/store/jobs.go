package store

import (
	"database/sql"
	"errors"
	"strings"
	"time"
)

// Limits of the scheduled tasks of one app.
const (
	MaxJobsPerApp     = 20
	JobOutputMax      = 16 << 10 // bytes of output kept per run (the tail)
	JobRunsKept       = 50       // runs kept per job
	JobTimeoutMax     = 3600     // seconds
	JobTimeoutDefault = 600
)

// Job is a scheduled command of an app.
type Job struct {
	ID       int64
	App      string
	Name     string
	Schedule string // 5-field cron, evaluated in the server's local time
	Command  string
	Service  string // compose service; "" = the main one
	Enabled  bool
	Timeout  int       // seconds
	LastRun  time.Time // zero = never ran
	LastOK   bool      // the last run exited 0
}

// JobRun is one execution of a job. Exit is -1 while it runs (Ended is then zero) and when it
// could not be started or was interrupted.
type JobRun struct {
	ID      int64
	Job     int64
	Started time.Time
	Ended   time.Time
	Exit    int
	Output  string
}

// Running reports whether the run has not finished.
func (r JobRun) Running() bool { return r.Ended.IsZero() }

const jobCols = `id, app, name, schedule, command, service, enabled, timeout, last_run, last_ok`

func scanJob(r rowScanner) (Job, error) {
	var j Job
	var en, lr, lo int64
	if err := r.Scan(&j.ID, &j.App, &j.Name, &j.Schedule, &j.Command, &j.Service, &en, &j.Timeout, &lr, &lo); err != nil {
		return Job{}, err
	}
	j.Enabled, j.LastOK = en != 0, lo != 0
	if lr > 0 {
		j.LastRun = time.Unix(lr, 0)
	}
	return j, nil
}

// AddJob stores a new job (the caller validated every field) and returns its id.
func (s *Store) AddJob(j Job) (int64, error) {
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM jobs WHERE app = ?`, j.App).Scan(&n); err != nil {
		return 0, err
	}
	if n >= MaxJobsPerApp {
		return 0, errors.New("limite de tarefas por app atingido")
	}
	if j.Timeout <= 0 {
		j.Timeout = JobTimeoutDefault
	}
	res, err := s.db.Exec(`INSERT INTO jobs (app, name, schedule, command, service, enabled, timeout) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		j.App, j.Name, j.Schedule, j.Command, j.Service, b2i(j.Enabled), j.Timeout)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return 0, ErrExists
		}
		return 0, err
	}
	return res.LastInsertId()
}

// ListJobs returns the jobs of an app, by name.
func (s *Store) ListJobs(app string) []Job { return s.queryJobs(`WHERE app = ? ORDER BY name`, app) }

// AllJobs returns every job of every app (the scheduler's view).
func (s *Store) AllJobs() []Job { return s.queryJobs(`ORDER BY id`) }

func (s *Store) queryJobs(tail string, args ...any) []Job {
	rows, err := s.db.Query(`SELECT `+jobCols+` FROM jobs `+tail, args...)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []Job
	for rows.Next() {
		if j, err := scanJob(rows); err == nil {
			out = append(out, j)
		}
	}
	return out
}

// GetJob returns one job of an app.
func (s *Store) GetJob(app string, id int64) (Job, bool) {
	j, err := scanJob(s.db.QueryRow(`SELECT `+jobCols+` FROM jobs WHERE app = ? AND id = ?`, app, id))
	return j, err == nil
}

// SetJobEnabled turns a job on or off.
func (s *Store) SetJobEnabled(app string, id int64, on bool) error {
	res, err := s.db.Exec(`UPDATE jobs SET enabled = ? WHERE app = ? AND id = ?`, b2i(on), app, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// DeleteJob removes a job and its run history.
func (s *Store) DeleteJob(app string, id int64) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`DELETE FROM jobs WHERE app = ? AND id = ?`, app, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	if _, err := tx.Exec(`DELETE FROM job_runs WHERE job = ?`, id); err != nil {
		return err
	}
	return tx.Commit()
}

// BeginJobRun records the start of a run and returns its id.
func (s *Store) BeginJobRun(job int64, started time.Time) (int64, error) {
	res, err := s.db.Exec(`INSERT INTO job_runs (job, started) VALUES (?, ?)`, job, started.Unix())
	if err != nil {
		return 0, err
	}
	if _, err := s.db.Exec(`UPDATE jobs SET last_run = ? WHERE id = ?`, started.Unix(), job); err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// FinishJobRun closes a run: the exit code (-1 when the command could not run) and the tail of
// its output. It also records whether the job's last run succeeded and trims the old runs.
func (s *Store) FinishJobRun(run, job int64, ended time.Time, exit int, output string) error {
	if len(output) > JobOutputMax {
		output = "[...]\n" + output[len(output)-JobOutputMax:]
	}
	output = strings.ToValidUTF8(output, "?")
	if _, err := s.db.Exec(`UPDATE job_runs SET ended = ?, exit = ?, output = ? WHERE id = ?`, ended.Unix(), exit, output, run); err != nil {
		return err
	}
	if _, err := s.db.Exec(`UPDATE jobs SET last_ok = ? WHERE id = ?`, b2i(exit == 0), job); err != nil {
		return err
	}
	_, err := s.db.Exec(`DELETE FROM job_runs WHERE job = ? AND id NOT IN (SELECT id FROM job_runs WHERE job = ? ORDER BY id DESC LIMIT ?)`, job, job, JobRunsKept)
	return err
}

// ListJobRuns returns the latest runs of a job, newest first.
func (s *Store) ListJobRuns(job int64, limit int) []JobRun {
	if limit <= 0 {
		limit = 20
	}
	rows, err := s.db.Query(`SELECT id, job, started, ended, exit, output FROM job_runs WHERE job = ? ORDER BY id DESC LIMIT ?`, job, limit)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []JobRun
	for rows.Next() {
		var r JobRun
		var st, en int64
		if rows.Scan(&r.ID, &r.Job, &st, &en, &r.Exit, &r.Output) != nil {
			continue
		}
		r.Started = time.Unix(st, 0)
		if en > 0 {
			r.Ended = time.Unix(en, 0)
		}
		out = append(out, r)
	}
	return out
}

// InterruptJobRuns closes the runs a previous panel process left open (it was restarted while
// they ran) and returns how many there were.
func (s *Store) InterruptJobRuns(now time.Time) int {
	res, err := s.db.Exec(`UPDATE job_runs SET ended = ?, exit = -1, output = output || ? WHERE ended = 0`,
		now.Unix(), "\n[interrompida: o painel foi reiniciado enquanto a tarefa rodava]\n")
	if err != nil {
		return 0
	}
	n, _ := res.RowsAffected()
	return int(n)
}
