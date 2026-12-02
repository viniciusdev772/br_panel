package store

import (
	"strings"
	"testing"
	"time"
)

func TestJobsLifecycle(t *testing.T) {
	s, _ := newTestStore(t)
	if err := s.Create(App{Name: "web", Repo: "https://github.com/o/r", Branch: "main", StartCmd: "x", Port: 3000}); err != nil {
		t.Fatal(err)
	}
	if err := s.Create(App{Name: "api", Repo: "https://github.com/o/r2", Branch: "main", StartCmd: "x", Port: 3010}); err != nil {
		t.Fatal(err)
	}
	id, err := s.AddJob(Job{App: "web", Name: "limpeza", Schedule: "0 3 * * *", Command: "echo ok", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddJob(Job{App: "web", Name: "limpeza", Schedule: "0 4 * * *", Command: "x"}); err != ErrExists {
		t.Errorf("nome repetido: %v", err)
	}
	if _, err := s.AddJob(Job{App: "api", Name: "limpeza", Schedule: "0 4 * * *", Command: "x"}); err != nil {
		t.Errorf("o mesmo nome em outro app é permitido: %v", err)
	}
	j, ok := s.GetJob("web", id)
	if !ok || j.Timeout != JobTimeoutDefault || !j.Enabled || !j.LastRun.IsZero() {
		t.Fatalf("GetJob = %+v %v", j, ok)
	}
	if _, ok := s.GetJob("api", id); ok {
		t.Error("um job não pode ser lido pelo app errado")
	}

	run, err := s.BeginJobRun(id, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if rs := s.ListJobRuns(id, 10); len(rs) != 1 || !rs[0].Running() {
		t.Fatalf("run aberto: %+v", rs)
	}
	big := strings.Repeat("a", JobOutputMax) + "FIM"
	if err := s.FinishJobRun(run, id, time.Now(), 3, big); err != nil {
		t.Fatal(err)
	}
	rs := s.ListJobRuns(id, 10)
	if len(rs) != 1 || rs[0].Exit != 3 || rs[0].Running() || !strings.HasSuffix(rs[0].Output, "FIM") || len(rs[0].Output) > JobOutputMax+16 {
		t.Fatalf("run fechado: exit=%d len=%d", rs[0].Exit, len(rs[0].Output))
	}
	if j, _ := s.GetJob("web", id); j.LastOK || j.LastRun.IsZero() {
		t.Errorf("após falha: %+v", j)
	}

	// Retention: only the latest JobRunsKept stay.
	for range JobRunsKept + 5 {
		r, _ := s.BeginJobRun(id, time.Now())
		_ = s.FinishJobRun(r, id, time.Now(), 0, "ok")
	}
	if n := len(s.ListJobRuns(id, 1000)); n != JobRunsKept {
		t.Errorf("histórico: %d runs, quero %d", n, JobRunsKept)
	}
	if j, _ := s.GetJob("web", id); !j.LastOK {
		t.Error("last_ok deveria ser true após sucesso")
	}

	// A run left open by a restart is closed.
	r, _ := s.BeginJobRun(id, time.Now())
	if n := s.InterruptJobRuns(time.Now()); n != 1 {
		t.Errorf("InterruptJobRuns = %d", n)
	}
	if got := s.ListJobRuns(id, 1)[0]; got.ID != r || got.Running() || got.Exit != -1 {
		t.Errorf("interrompido: %+v", got)
	}

	if err := s.SetJobEnabled("web", id, false); err != nil {
		t.Fatal(err)
	}
	if j, _ := s.GetJob("web", id); j.Enabled {
		t.Error("não desligou")
	}
	if len(s.ListJobs("web")) != 1 || len(s.AllJobs()) != 2 {
		t.Errorf("listas: %d %d", len(s.ListJobs("web")), len(s.AllJobs()))
	}
}

func TestJobLimitAndDeleteWithApp(t *testing.T) {
	s, _ := newTestStore(t)
	if err := s.Create(App{Name: "web", Repo: "https://github.com/o/r", Branch: "main", StartCmd: "x", Port: 3000}); err != nil {
		t.Fatal(err)
	}
	var first int64
	for i := range MaxJobsPerApp {
		id, err := s.AddJob(Job{App: "web", Name: "j" + string(rune('a'+i)), Schedule: "* * * * *", Command: "x"})
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			first = id
		}
	}
	if _, err := s.AddJob(Job{App: "web", Name: "extra", Schedule: "* * * * *", Command: "x"}); err == nil {
		t.Error("o limite por app não foi aplicado")
	}
	r, _ := s.BeginJobRun(first, time.Now())
	_ = s.FinishJobRun(r, first, time.Now(), 0, "x")

	if err := s.Delete("web"); err != nil {
		t.Fatal(err)
	}
	if len(s.AllJobs()) != 0 {
		t.Error("Delete(app) deixou jobs")
	}
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM job_runs`).Scan(&n); err != nil || n != 0 {
		t.Errorf("Delete(app) deixou %d runs (%v)", n, err)
	}
}

func TestDeleteJobRemovesRuns(t *testing.T) {
	s, _ := newTestStore(t)
	_ = s.Create(App{Name: "web", Repo: "https://github.com/o/r", Branch: "main", StartCmd: "x", Port: 3000})
	id, _ := s.AddJob(Job{App: "web", Name: "a", Schedule: "* * * * *", Command: "x"})
	r, _ := s.BeginJobRun(id, time.Now())
	_ = s.FinishJobRun(r, id, time.Now(), 0, "x")
	if err := s.DeleteJob("api", id); err == nil {
		t.Error("apagou o job de outro app")
	}
	if err := s.DeleteJob("web", id); err != nil {
		t.Fatal(err)
	}
	if len(s.ListJobRuns(id, 10)) != 0 {
		t.Error("runs ficaram órfãs")
	}
}
