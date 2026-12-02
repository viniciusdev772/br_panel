package server

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/viniciusdev772/br_panel/internal/cli"
)

func jobForm(csrf string, kv ...string) url.Values {
	f := url.Values{"csrf": {csrf}, "name": {"limpeza"}, "schedule": {"0 3 * * *"}, "command": {"echo oi"}}
	for i := 0; i+1 < len(kv); i += 2 {
		f.Set(kv[i], kv[i+1])
	}
	return f
}

func TestJobAddRouteNeedsSessionAndCSRF(t *testing.T) {
	s, h := newTestServer(t)
	c := setup(t, s, h, nil)
	newHookApp(t, s, "loja")
	if w := do(h, "POST", "/apps/loja/jobs", jobForm("")); w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/login" {
		t.Errorf("sem sessão: %d %s", w.Code, w.Header().Get("Location"))
	}
	if w := do(h, "POST", "/apps/loja/jobs", jobForm("errado"), c); w.Code != http.StatusForbidden {
		t.Errorf("sem CSRF: %d", w.Code)
	}
	if len(s.store.ListJobs("loja")) != 0 {
		t.Fatal("nada pode ter sido criado")
	}
	csrf := csrfOf(t, h, "/apps/loja", c)
	w := do(h, "POST", "/apps/loja/jobs", jobForm(csrf), c)
	if w.Code != http.StatusSeeOther || strings.Contains(w.Header().Get("Location"), "Falha") {
		t.Fatalf("criar: %d %s", w.Code, w.Header().Get("Location"))
	}
	jobs := s.store.ListJobs("loja")
	if len(jobs) != 1 || jobs[0].Timeout != 600 || !jobs[0].Enabled {
		t.Fatalf("jobs = %+v", jobs)
	}
	// duplicate name
	if w := do(h, "POST", "/apps/loja/jobs", jobForm(csrf), c); !strings.Contains(w.Header().Get("Location"), "Falha") {
		t.Errorf("nome repetido: %s", w.Header().Get("Location"))
	}
	// invalid input never reaches the store
	for _, f := range []url.Values{
		jobForm(csrf, "name", "Nome Ruim"), jobForm(csrf, "schedule", "61 * * * *"), jobForm(csrf, "schedule", "@reboot"),
		jobForm(csrf, "command", ""), jobForm(csrf, "command", strings.Repeat("x", 2001)), jobForm(csrf, "timeout", "0"),
		jobForm(csrf, "timeout", "99999"), jobForm(csrf, "timeout", "abc"), jobForm(csrf, "service", "db"), jobForm(csrf, "name", "x", "service", "a b"),
	} {
		if w := do(h, "POST", "/apps/loja/jobs", f, c); !strings.Contains(w.Header().Get("Location"), "Falha") {
			t.Errorf("deveria recusar %v: %s", f, w.Header().Get("Location"))
		}
	}
	if n := len(s.store.ListJobs("loja")); n != 1 {
		t.Errorf("jobs após entradas inválidas: %d", n)
	}
	if w := do(h, "POST", "/apps/nao-existe/jobs", jobForm(csrf), c); w.Code != http.StatusNotFound {
		t.Errorf("app inexistente: %d", w.Code)
	}
}

func TestJobActionRoutes(t *testing.T) {
	s, h := newTestServer(t)
	c := setup(t, s, h, nil)
	newHookApp(t, s, "loja")
	newHookApp(t, s, "api")
	csrf := csrfOf(t, h, "/apps/loja", c)
	do(h, "POST", "/apps/loja/jobs", jobForm(csrf), c)
	id := s.store.ListJobs("loja")[0].ID
	base := "/apps/loja/jobs/" + strconv.FormatInt(id, 10) + "/"

	for _, act := range []string{"run", "toggle", "delete"} {
		if w := do(h, "POST", base+act, url.Values{}); w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/login" {
			t.Errorf("%s sem sessão: %d %s", act, w.Code, w.Header().Get("Location"))
		}
		if w := do(h, "POST", base+act, url.Values{"csrf": {"x"}}, c); w.Code != http.StatusForbidden {
			t.Errorf("%s sem CSRF: %d", act, w.Code)
		}
	}
	if n := len(s.store.ListJobs("loja")); n != 1 {
		t.Fatal("as chamadas recusadas não podem ter apagado nada")
	}
	// another app's id and unknown actions are 404
	if w := do(h, "POST", "/apps/api/jobs/"+strconv.FormatInt(id, 10)+"/delete", url.Values{"csrf": {csrf}}, c); w.Code != http.StatusNotFound {
		t.Errorf("job de outro app: %d", w.Code)
	}
	if w := do(h, "POST", base+"explode", url.Values{"csrf": {csrf}}, c); w.Code != http.StatusNotFound {
		t.Errorf("ação desconhecida: %d", w.Code)
	}

	if w := do(h, "POST", base+"toggle", url.Values{"csrf": {csrf}}, c); w.Code != http.StatusSeeOther || s.store.ListJobs("loja")[0].Enabled {
		t.Errorf("toggle: %d", w.Code)
	}
	do(h, "POST", base+"toggle", url.Values{"csrf": {csrf}}, c)

	// run: the app has no code folder, so the run is recorded as not executed.
	if w := do(h, "POST", base+"run", url.Values{"csrf": {csrf}}, c); w.Code != http.StatusSeeOther || strings.Contains(w.Header().Get("Location"), "Falha") {
		t.Fatalf("run: %d %s", w.Code, w.Header().Get("Location"))
	}
	deadline := time.Now().Add(5 * time.Second)
	for len(s.store.ListJobRuns(id, 5)) == 0 || s.dep.JobRunning(id) {
		if time.Now().After(deadline) {
			t.Fatal("o run não terminou")
		}
		time.Sleep(20 * time.Millisecond)
	}

	// API and runs endpoint, page shows the tab
	w := do(h, "GET", "/api/apps/loja/jobs", nil, c)
	var list []cli.JobInfo
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil || len(list) != 1 || list[0].Name != "limpeza" || list[0].Next == "" || list[0].LastRun == "" {
		t.Fatalf("api: %v %s", err, w.Body.String())
	}
	w = do(h, "GET", "/apps/loja/jobs/"+strconv.FormatInt(id, 10)+"/runs", nil, c)
	var runs []cli.JobRunInfo
	if err := json.Unmarshal(w.Body.Bytes(), &runs); err != nil || len(runs) != 1 || runs[0].Exit != -1 {
		t.Fatalf("runs: %v %s", err, w.Body.String())
	}
	if w := do(h, "GET", "/apps/api/jobs/"+strconv.FormatInt(id, 10)+"/runs", nil, c); w.Code != http.StatusNotFound {
		t.Errorf("runs de outro app: %d", w.Code)
	}
	if body := do(h, "GET", "/apps/loja", nil, c).Body.String(); !strings.Contains(body, `id="tab-tarefas"`) || !strings.Contains(body, "limpeza") || !strings.Contains(body, "0 3 * * *") {
		t.Error("a página do app deveria listar a tarefa")
	}

	if w := do(h, "POST", base+"delete", url.Values{"csrf": {csrf}}, c); w.Code != http.StatusSeeOther || len(s.store.ListJobs("loja")) != 0 {
		t.Errorf("delete: %d", w.Code)
	}
}

func TestDeleteAppRemovesItsJobs(t *testing.T) {
	s, h := newTestServer(t)
	c := setup(t, s, h, nil)
	newHookApp(t, s, "loja")
	csrf := csrfOf(t, h, "/apps/loja", c)
	do(h, "POST", "/apps/loja/jobs", jobForm(csrf), c)
	if err := s.store.Delete("loja"); err != nil {
		t.Fatal(err)
	}
	if len(s.store.AllJobs()) != 0 {
		t.Error("jobs sobraram")
	}
}
