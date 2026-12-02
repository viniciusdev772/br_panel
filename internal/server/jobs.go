package server

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/viniciusdev772/br_panel/internal/cli"
	"github.com/viniciusdev772/br_panel/internal/cron"
	"github.com/viniciusdev772/br_panel/internal/store"
	"github.com/viniciusdev772/br_panel/internal/validate"
)

// jobView is a task as the app page shows it.
type jobView struct {
	store.Job
	Running bool
	Next    time.Time
	Runs    []store.JobRun // the latest few, newest first
}

const jobRunsOnPage = 3

func (s *Server) jobViews(a store.App) []jobView {
	var out []jobView
	for _, j := range s.store.ListJobs(a.Name) {
		v := jobView{Job: j, Running: s.dep.JobRunning(j.ID), Runs: s.store.ListJobRuns(j.ID, jobRunsOnPage)}
		if j.Enabled {
			if sc, err := cron.Parse(j.Schedule); err == nil {
				v.Next = sc.Next(time.Now())
			}
		}
		out = append(out, v)
	}
	return out
}

func jobInfo(v jobView) cli.JobInfo {
	i := cli.JobInfo{ID: v.ID, Name: v.Name, Schedule: v.Schedule, Command: v.Command, Service: v.Service, Enabled: v.Enabled,
		Timeout: v.Timeout, Running: v.Running, LastOK: v.LastOK}
	if !v.LastRun.IsZero() {
		i.LastRun = v.LastRun.Format(time.RFC3339)
	}
	if !v.Next.IsZero() {
		i.Next = v.Next.Format(time.RFC3339)
	}
	return i
}

func (s *Server) handleAPIJobs(w http.ResponseWriter, r *http.Request) {
	a, ok := s.appFor(w, r)
	if !ok {
		return
	}
	out := []cli.JobInfo{}
	for _, v := range s.jobViews(a) {
		out = append(out, jobInfo(v))
	}
	writeJSON(w, out)
}

// jobFor finds a job of the app in the path ({id}); a job of another app is a 404 like a missing one.
func (s *Server) jobFor(w http.ResponseWriter, r *http.Request, a store.App) (store.Job, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err == nil {
		if j, ok := s.store.GetJob(a.Name, id); ok {
			return j, true
		}
	}
	http.NotFound(w, r)
	return store.Job{}, false
}

func (s *Server) handleJobRuns(w http.ResponseWriter, r *http.Request) {
	a, ok := s.appFor(w, r)
	if !ok {
		return
	}
	j, ok := s.jobFor(w, r, a)
	if !ok {
		return
	}
	limit := 10
	if n, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && n > 0 {
		limit = min(n, store.JobRunsKept)
	}
	out := []cli.JobRunInfo{}
	for _, run := range s.store.ListJobRuns(j.ID, limit) {
		i := cli.JobRunInfo{ID: run.ID, Started: run.Started.Format(time.RFC3339), Exit: run.Exit, Running: run.Running(), Output: run.Output}
		if !run.Ended.IsZero() {
			i.Ended = run.Ended.Format(time.RFC3339)
		}
		out = append(out, i)
	}
	writeJSON(w, out)
}

func jobBack(w http.ResponseWriter, r *http.Request, app, msg string) {
	http.Redirect(w, r, "/apps/"+app+"?msg="+url.QueryEscape(msg)+"#tarefas", http.StatusSeeOther)
}

// handleJobAdd creates a scheduled task. Every field is validated: the command is run with
// `sh -c` as the app user (or inside its container), so it is only ever the admin's own text.
func (s *Server) handleJobAdd(w http.ResponseWriter, r *http.Request) {
	a, ok := s.appFor(w, r)
	if !ok {
		return
	}
	_ = r.ParseForm()
	j := store.Job{App: a.Name, Name: strings.TrimSpace(r.PostFormValue("name")), Schedule: strings.TrimSpace(r.PostFormValue("schedule")),
		Command: strings.TrimSpace(r.PostFormValue("command")), Service: strings.TrimSpace(r.PostFormValue("service")),
		Enabled: true, Timeout: store.JobTimeoutDefault}
	err := validate.JobName(j.Name)
	if err == nil {
		_, err = cron.Parse(j.Schedule)
	}
	if err == nil {
		err = validate.JobCommand(j.Command)
	}
	if err == nil {
		err = validate.JobService(j.Service)
	}
	if err == nil && j.Service != "" && !(a.IsDocker() && a.Docker.Source == "compose") {
		err = errServiceNeedsCompose
	}
	if t := strings.TrimSpace(r.PostFormValue("timeout")); err == nil && t != "" {
		n, perr := strconv.Atoi(t)
		if perr != nil {
			err = errJobTimeout
		} else {
			j.Timeout = n
			err = validate.JobTimeout(n)
		}
	}
	if err != nil {
		jobBack(w, r, a.Name, "Falha: "+err.Error())
		return
	}
	if _, err := s.store.AddJob(j); err != nil {
		msg := err.Error()
		if err == store.ErrExists {
			msg = "já existe uma tarefa com esse nome neste app"
		}
		jobBack(w, r, a.Name, "Falha: "+msg)
		return
	}
	s.store.AddEvent("app", a.Name, "Tarefa agendada criada: "+j.Name+" ("+j.Schedule+")")
	jobBack(w, r, a.Name, "Tarefa "+j.Name+" criada.")
}

var (
	errServiceNeedsCompose = errors.New("o campo serviço só vale para apps Docker compose; deixe vazio")
	errJobTimeout          = errors.New("o tempo limite da tarefa deve ser um número de segundos")
)

// handleJobAction runs a task now, turns it on or off, or deletes it.
func (s *Server) handleJobAction(w http.ResponseWriter, r *http.Request) {
	a, ok := s.appFor(w, r)
	if !ok {
		return
	}
	j, ok := s.jobFor(w, r, a)
	if !ok {
		return
	}
	switch r.PathValue("action") {
	case "run":
		if err := s.dep.StartJob(a, j); err != nil {
			jobBack(w, r, a.Name, "Falha: "+err.Error())
			return
		}
		jobBack(w, r, a.Name, "Tarefa "+j.Name+" iniciada; o resultado aparece no histórico em instantes.")
	case "toggle":
		if err := s.store.SetJobEnabled(a.Name, j.ID, !j.Enabled); err != nil {
			jobBack(w, r, a.Name, "Falha: "+err.Error())
			return
		}
		if j.Enabled {
			jobBack(w, r, a.Name, "Tarefa "+j.Name+" desligada.")
		} else {
			jobBack(w, r, a.Name, "Tarefa "+j.Name+" ligada.")
		}
	case "delete":
		if err := s.store.DeleteJob(a.Name, j.ID); err != nil {
			jobBack(w, r, a.Name, "Falha: "+err.Error())
			return
		}
		s.store.AddEvent("app", a.Name, "Tarefa agendada removida: "+j.Name)
		jobBack(w, r, a.Name, "Tarefa "+j.Name+" removida.")
	default:
		http.NotFound(w, r)
	}
}
