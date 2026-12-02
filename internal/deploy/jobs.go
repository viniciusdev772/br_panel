package deploy

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/viniciusdev772/br_panel/internal/cron"
	"github.com/viniciusdev772/br_panel/internal/docker"
	"github.com/viniciusdev772/br_panel/internal/store"
)

// jobTick is how often the scheduler looks at the clock. A tick runs every job that had a
// matching minute since the previous tick, once.
var jobTick = 30 * time.Second

// jobState is the scheduler's runtime state, created on first use (Deployer literals in tests).
type jobState struct {
	mu      sync.Mutex
	running map[int64]bool // overlap guard: jobs with a run in progress
	ctx     context.Context
	now     func() time.Time
}

func (d *Deployer) jobs() *jobState {
	d.jobOnce.Do(func() { d.jobSt = &jobState{running: map[int64]bool{}, now: time.Now} })
	return d.jobSt
}

// SetJobClock replaces the clock of the scheduler (tests).
func (d *Deployer) SetJobClock(now func() time.Time) {
	js := d.jobs()
	js.mu.Lock()
	js.now = now
	js.mu.Unlock()
}

func (js *jobState) clock() time.Time {
	js.mu.Lock()
	defer js.mu.Unlock()
	return js.now()
}

// base is the context runs started by hand use: the scheduler's, once it is running.
func (js *jobState) base() context.Context {
	js.mu.Lock()
	defer js.mu.Unlock()
	if js.ctx != nil {
		return js.ctx
	}
	return context.Background()
}

// RunJobScheduler runs the scheduled tasks of every app until ctx ends. A run left open by a
// previous panel process is closed first.
func (d *Deployer) RunJobScheduler(ctx context.Context) {
	js := d.jobs()
	js.mu.Lock()
	js.ctx = ctx
	js.mu.Unlock()
	d.Store.InterruptJobRuns(js.clock())
	last := js.clock()
	t := time.NewTicker(jobTick)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			now := js.clock()
			d.fireDueJobs(last, now)
			last = now
		}
	}
}

// fireDueJobs starts every enabled job that has a matching minute in (from, now]. A job whose
// previous run is still going is skipped, not queued.
func (d *Deployer) fireDueJobs(from, now time.Time) {
	for _, j := range d.Store.AllJobs() {
		if !j.Enabled {
			continue
		}
		sched, err := cron.Parse(j.Schedule)
		if err != nil {
			continue
		}
		next := sched.Next(from.In(time.Local))
		if next.IsZero() || next.After(now) {
			continue
		}
		a, ok := d.Store.Get(j.App)
		if !ok || a.Deploying() {
			continue // the app is being replaced: the next match tries again
		}
		_ = d.StartJob(a, j)
	}
}

// ErrJobRunning is returned when a task is started while its previous run is still going.
var ErrJobRunning = errors.New("a tarefa já está em execução")

// StartJob runs a task now, in the background (the scheduler's way and the "run now" button's).
func (d *Deployer) StartJob(a store.App, j store.Job) error {
	js := d.jobs()
	js.mu.Lock()
	if js.running[j.ID] {
		js.mu.Unlock()
		return ErrJobRunning
	}
	js.running[j.ID] = true
	js.mu.Unlock()
	go func() {
		defer func() {
			js.mu.Lock()
			delete(js.running, j.ID)
			js.mu.Unlock()
		}()
		d.runJob(js.base(), a, j)
	}()
	return nil
}

// JobRunning reports whether a task has a run in progress.
func (d *Deployer) JobRunning(id int64) bool {
	js := d.jobs()
	js.mu.Lock()
	defer js.mu.Unlock()
	return js.running[id]
}

// runJob executes one run and records it. Exit code -1 means the command could not be started or
// was interrupted; 124 is a timeout (like timeout(1)).
func (d *Deployer) runJob(ctx context.Context, a store.App, j store.Job) {
	js := d.jobs()
	started := js.clock()
	run, err := d.Store.BeginJobRun(j.ID, started)
	if err != nil {
		return
	}
	timeout := time.Duration(j.Timeout) * time.Second
	if timeout <= 0 {
		timeout = store.JobTimeoutDefault * time.Second
	}
	jctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	out := &tailBuffer{max: store.JobOutputMax}
	exit, err := d.execJob(jctx, a, j, out)
	switch {
	case jctx.Err() == context.DeadlineExceeded:
		fmt.Fprintf(out, "\n[tempo esgotado após %s: o processo foi encerrado]\n", timeout)
		exit = 124
	case ctx.Err() != nil:
		fmt.Fprint(out, "\n[interrompida: o painel está encerrando]\n")
		exit = -1
	case err != nil:
		fmt.Fprintf(out, "\n[não foi possível executar: %v]\n", err)
		exit = -1
	}
	_ = d.Store.FinishJobRun(run, j.ID, js.clock(), exit, out.String())
	if exit != 0 {
		d.Store.AddEventT(store.TopicJobFail, "error", "job", a.Name,
			fmt.Sprintf("Tarefa %q falhou (saída %d). Veja a aba Tarefas do app.", j.Name, exit))
	}
}

// execJob runs the command inside the app's own environment: in its container for a docker app,
// as the app user in the project folder for a systemd one. Output goes to w.
func (d *Deployer) execJob(ctx context.Context, a store.App, j store.Job, w *tailBuffer) (int, error) {
	if a.IsDocker() {
		return d.execJobDocker(ctx, a, j, w)
	}
	return d.execJobSystemd(ctx, a, j, w)
}

func (d *Deployer) execJobSystemd(ctx context.Context, a store.App, j store.Job, w *tailBuffer) (int, error) {
	dir := d.ProjectDir(a)
	if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
		return -1, errors.New("o código do app ainda não foi baixado; faça um deploy")
	}
	env, err := d.buildEnv(a, false)
	if err != nil {
		return -1, err
	}
	env = append(env, "BRPANEL_APP="+a.Name, "BRPANEL_JOB="+j.Name)
	// d.command drops to the app user (runuser -m, so the environment is kept) and puts the
	// command in its own process group: cancelling ctx kills the whole tree.
	c := d.command(ctx, dir, env, "sh", "-c", j.Command)
	c.Stdout, c.Stderr = w, w
	err = c.Run()
	if err == nil {
		return 0, nil
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) && ctx.Err() == nil {
		return ee.ExitCode(), nil
	}
	return -1, err
}

func (d *Deployer) execJobDocker(ctx context.Context, a store.App, j store.Job, w *tailBuffer) (int, error) {
	if d.Docker == nil {
		return -1, errors.New("o Docker não está configurado no painel")
	}
	dk := d.Docker()
	if dk == nil {
		return -1, errors.New("o Docker não está configurado no painel")
	}
	id, err := d.jobContainer(ctx, dk, a, j.Service)
	if err != nil {
		return -1, err
	}
	// No Env of the app here: the container was created with it (database references already
	// resolved for the container's network). Only the job's own markers are added.
	res, err := dk.Exec(ctx, id, docker.ExecSpec{
		Cmd: []string{"sh", "-c", j.Command},
		Env: []string{"BRPANEL_APP=" + a.Name, "BRPANEL_JOB=" + j.Name},
	}, w, w)
	if err != nil {
		if strings.Contains(err.Error(), "executable file not found") || strings.Contains(err.Error(), "no such file") {
			return -1, errors.New("a imagem não tem /bin/sh; tarefas precisam de um shell no contêiner")
		}
		return -1, err
	}
	return res.ExitCode, nil
}

// jobContainer finds the running container a task of a docker app executes in, by the labels the
// panel puts on its containers (design: brpanel.app, brpanel.kind=app, brpanel.release,
// brpanel.instance; a compose service also carries com.docker.compose.service). It is the one
// place that knows the container layout, so the docker backend can replace it when merged.
func (d *Deployer) jobContainer(ctx context.Context, dk *docker.Client, a store.App, service string) (string, error) {
	labels := []string{"brpanel.app=" + a.Name, "brpanel.kind=app"}
	if rel, ok := d.Store.ActiveRelease(a.Name); ok {
		labels = append(labels, "brpanel.release="+strconv.Itoa(rel.Seq))
	}
	if a.Docker.Source == "compose" {
		svc := service
		if svc == "" {
			svc = a.Docker.ComposeService
		}
		if svc != "" {
			labels = append(labels, "com.docker.compose.service="+svc)
		}
	} else if service != "" {
		return "", errors.New("só apps compose têm serviços; apague o campo serviço da tarefa")
	}
	list, err := dk.ListContainers(ctx, docker.ListOpts{Filters: map[string][]string{"label": labels, "status": {"running"}}})
	if err != nil {
		return "", fmt.Errorf("Docker: %w", err)
	}
	if len(list) == 0 {
		return "", errors.New("o app não tem contêiner em execução; ligue ou faça um deploy")
	}
	inst := func(c docker.ContainerSummary) int {
		n, err := strconv.Atoi(c.Labels["brpanel.instance"])
		if err != nil {
			return 0
		}
		return n
	}
	sort.SliceStable(list, func(i, k int) bool { return inst(list[i]) < inst(list[k]) })
	return list[0].ID, nil
}

// tailBuffer keeps the last max bytes written to it.
type tailBuffer struct {
	mu  sync.Mutex
	max int
	b   []byte
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.b = append(t.b, p...)
	if len(t.b) > 2*t.max {
		t.b = append([]byte(nil), t.b[len(t.b)-t.max:]...)
	}
	return len(p), nil
}

func (t *tailBuffer) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	b := t.b
	if len(b) > t.max {
		b = b[len(b)-t.max:]
	}
	return string(b)
}
