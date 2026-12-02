package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/viniciusdev772/br_panel/internal/store"
)

// receiver is a fake webhook that records what it gets.
type receiver struct {
	srv  *httptest.Server
	mu   sync.Mutex
	got  []map[string]any
	hold time.Duration
}

func newReceiver(t *testing.T) *receiver {
	t.Helper()
	r := &receiver{}
	r.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		b, _ := io.ReadAll(req.Body)
		var m map[string]any
		_ = json.Unmarshal(b, &m)
		r.mu.Lock()
		r.got = append(r.got, m)
		hold := r.hold
		r.mu.Unlock()
		time.Sleep(hold)
	}))
	t.Cleanup(r.srv.Close)
	return r
}

func (r *receiver) events() []map[string]any {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]map[string]any(nil), r.got...)
}

func (r *receiver) waitFor(t *testing.T, n int) []map[string]any {
	t.Helper()
	for i := 0; i < 100; i++ {
		if e := r.events(); len(e) >= n {
			return e
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("esperava %d mensagem(ns), vieram %d", n, len(r.events()))
	return nil
}

func addChannel(t *testing.T, h http.Handler, c *http.Cookie, csrf string, form url.Values) *httptest.ResponseRecorder {
	t.Helper()
	form.Set("csrf", csrf)
	return do(h, "POST", "/notify", form, c)
}

func TestNotifyRoutesNeedSessionAndCSRF(t *testing.T) {
	s, h := newTestServer(t)
	c := setup(t, s, h, nil)
	rc := newReceiver(t)
	form := url.Values{"name": {"equipe"}, "kind": {"webhook"}, "url": {rc.srv.URL}, "private": {"on"}}
	if w := do(h, "POST", "/notify", form); w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/login" {
		t.Errorf("sem sessão: %d %s", w.Code, w.Header().Get("Location"))
	}
	if w := do(h, "POST", "/notify", form, c); w.Code != http.StatusForbidden {
		t.Errorf("sem CSRF: %d", w.Code)
	}
	if len(s.store.ListNotifyChannels()) != 0 {
		t.Fatal("nada pode ter sido criado")
	}
	csrf := csrfOf(t, h, "/integrations", c)
	if w := addChannel(t, h, c, csrf, form); w.Code != http.StatusSeeOther || strings.Contains(w.Header().Get("Location"), "Falha") || strings.Contains(w.Header().Get("Location"), "N%C3%A3o+salvo") {
		t.Fatalf("criar: %d %s", w.Code, w.Header().Get("Location"))
	}
	chans := s.store.ListNotifyChannels()
	if len(chans) != 1 {
		t.Fatalf("canais: %+v", chans)
	}
	id := chans[0].ID
	for _, action := range []string{"test", "toggle", "delete"} {
		path := "/notify/" + id64(id) + "/" + action
		if w := do(h, "POST", path, url.Values{}); w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/login" {
			t.Errorf("%s sem sessão: %d", action, w.Code)
		}
		if w := do(h, "POST", path, url.Values{}, c); w.Code != http.StatusForbidden {
			t.Errorf("%s sem CSRF: %d", action, w.Code)
		}
	}
	if len(s.store.ListNotifyChannels()) != 1 {
		t.Fatal("nenhuma chamada sem CSRF pode ter apagado o canal")
	}
	// GET /integrations and /api/notify need a session, and never reveal the address or token
	if w := do(h, "GET", "/integrations", nil); w.Code != http.StatusSeeOther {
		t.Errorf("/integrations sem sessão: %d", w.Code)
	}
	if w := do(h, "GET", "/api/notify", nil); w.Code != http.StatusSeeOther {
		t.Errorf("/api/notify sem sessão: %d", w.Code)
	}
	body := do(h, "GET", "/api/notify", nil, c).Body.String()
	if strings.Contains(body, rc.srv.URL) || strings.Contains(body, "http://") || !strings.Contains(body, "equipe") {
		t.Errorf("a API não pode mostrar o endereço: %s", body)
	}
	if page := do(h, "GET", "/integrations", nil, c).Body.String(); strings.Contains(page, rc.srv.URL) || !strings.Contains(page, "equipe") {
		t.Error("a página não pode mostrar o endereço")
	}

	// test sends a message; toggle and delete work
	if w := do(h, "POST", "/notify/"+id64(id)+"/test", url.Values{"csrf": {csrf}}, c); !strings.Contains(w.Header().Get("Location"), "enviada") {
		t.Errorf("teste: %s", w.Header().Get("Location"))
	}
	msgs := rc.waitFor(t, 1)
	if msgs[0]["event"] != "test" {
		t.Errorf("mensagem de teste: %v", msgs[0])
	}
	do(h, "POST", "/notify/"+id64(id)+"/toggle", url.Values{"csrf": {csrf}}, c)
	if got, _ := s.store.GetNotifyChannel(id); got.Enabled {
		t.Error("toggle deveria desativar")
	}
	if w := do(h, "POST", "/notify/"+id64(id)+"/delete", url.Values{"csrf": {csrf}}, c); w.Code != http.StatusSeeOther || len(s.store.ListNotifyChannels()) != 0 {
		t.Errorf("delete: %d", w.Code)
	}
	if w := do(h, "POST", "/notify/999/delete", url.Values{"csrf": {csrf}}, c); w.Code != http.StatusNotFound {
		t.Errorf("canal inexistente: %d", w.Code)
	}
}

func id64(n int64) string { b, _ := json.Marshal(n); return string(b) }

func TestNotifyAddValidation(t *testing.T) {
	s, h := newTestServer(t)
	c := setup(t, s, h, nil)
	csrf := csrfOf(t, h, "/integrations", c)
	if err := s.store.Create(store.App{Name: "loja", Repo: "https://github.com/o/r", Branch: "main", StartCmd: "x"}); err != nil {
		t.Fatal(err)
	}
	bad := []url.Values{
		{"name": {"X"}, "kind": {"slack"}, "url": {"https://hooks.slack.com/services/T/B/x"}},                       // name
		{"name": {"a-b"}, "kind": {"slack"}, "url": {"http://hooks.slack.com/services/T/B/x"}},                      // http
		{"name": {"a-b"}, "kind": {"slack"}, "url": {"https://evil.example.com/services/T/B/x"}},                    // host
		{"name": {"a-b"}, "kind": {"discord"}, "url": {"https://discord.com/api/webhooks/1/x"}, "topics": {"nope"}}, // topic
		{"name": {"a-b"}, "kind": {"discord"}, "url": {"https://discord.com/api/webhooks/1/x"}, "apps": {"naoexiste"}},
		{"name": {"a-b"}, "kind": {"telegram"}, "token": {"x"}, "chat": {"1"}},
		{"name": {"a-b"}, "kind": {"sms"}},
	}
	for i, f := range bad {
		w := addChannel(t, h, c, csrf, f)
		if w.Code != http.StatusSeeOther || !strings.Contains(w.Header().Get("Location"), "N%C3%A3o+salvo") {
			t.Errorf("caso %d: %d %s", i, w.Code, w.Header().Get("Location"))
		}
	}
	if len(s.store.ListNotifyChannels()) != 0 {
		t.Fatal("nenhum caso inválido pode ter sido salvo")
	}
	ok := url.Values{"name": {"disc"}, "kind": {"discord"}, "url": {"https://discord.com/api/webhooks/1/segredo"}, "topics": {"deploy_fail,backup_fail", "oom"}, "apps": {"loja"}}
	if w := addChannel(t, h, c, csrf, ok); strings.Contains(w.Header().Get("Location"), "N%C3%A3o") {
		t.Fatalf("válido: %s", w.Header().Get("Location"))
	}
	got := s.store.ListNotifyChannels()
	if len(got) != 1 || len(got[0].Topics) != 3 || got[0].Apps[0] != "loja" {
		t.Fatalf("salvo: %+v", got)
	}
	if w := addChannel(t, h, c, csrf, ok); !strings.Contains(w.Header().Get("Location"), "N%C3%A3o+salvo") {
		t.Errorf("nome repetido: %s", w.Header().Get("Location"))
	}
}

func TestDispatchFiltersByTopicAndApp(t *testing.T) {
	s, h := newTestServer(t)
	c := setup(t, s, h, nil)
	csrf := csrfOf(t, h, "/integrations", c)
	for _, name := range []string{"loja", "api"} {
		if err := s.store.Create(store.App{Name: name, Repo: "https://github.com/o/r", Branch: "main", StartCmd: "x"}); err != nil {
			t.Fatal(err)
		}
	}
	all, onlyLoja, backups, off := newReceiver(t), newReceiver(t), newReceiver(t), newReceiver(t)
	for name, f := range map[string]url.Values{
		"todos":   {"url": {all.srv.URL}},
		"so-loja": {"url": {onlyLoja.srv.URL}, "apps": {"loja"}, "topics": {"deploy_fail"}},
		"backups": {"url": {backups.srv.URL}, "topics": {"backup_ok"}},
		"parado":  {"url": {off.srv.URL}},
	} {
		f.Set("name", name)
		f.Set("kind", "webhook")
		f.Set("private", "on")
		if w := addChannel(t, h, c, csrf, f); strings.Contains(w.Header().Get("Location"), "N%C3%A3o") {
			t.Fatalf("%s: %s", name, w.Header().Get("Location"))
		}
	}
	for _, ch := range s.store.ListNotifyChannels() {
		if ch.Name == "parado" {
			_ = s.store.SetNotifyEnabled(ch.ID, false)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s.startNotifier(ctx)

	s.store.AddEvent("app", "loja", "sem tópico: só no feed")
	s.store.AddEventT(store.TopicDeployFail, "error", "deploy", "loja", "Deploy falhou")
	s.store.AddEventT(store.TopicDeployFail, "error", "deploy", "api", "Deploy falhou")
	s.store.AddEventT(store.TopicBackupOK, "info", "backup", "api", "Backup concluído")

	got := all.waitFor(t, 2) // the two deploy failures; backup_ok is not in the default set
	time.Sleep(200 * time.Millisecond)
	if n := len(all.events()); n != 2 {
		t.Errorf("canal sem filtro: %d mensagens (%v)", n, all.events())
	}
	for _, m := range got {
		if m["event"] != "deploy_fail" || m["message"] != "Deploy falhou" || m["time"] == nil {
			t.Errorf("payload: %v", m)
		}
	}
	if e := onlyLoja.waitFor(t, 1); len(e) != 1 || e[0]["app"] != "loja" {
		t.Errorf("filtro de app/assunto: %v", e)
	}
	if e := backups.waitFor(t, 1); len(e) != 1 || e[0]["event"] != "backup_ok" || e[0]["app"] != "api" {
		t.Errorf("canal de backups: %v", e)
	}
	if n := len(off.events()); n != 0 {
		t.Errorf("canal desativado recebeu %d", n)
	}
}

func TestSlowOrBrokenChannelNeverBlocksEvents(t *testing.T) {
	s, h := newTestServer(t)
	c := setup(t, s, h, nil)
	csrf := csrfOf(t, h, "/integrations", c)
	slow := newReceiver(t)
	slow.hold = 2 * time.Second
	addChannel(t, h, c, csrf, url.Values{"name": {"lento"}, "kind": {"webhook"}, "url": {slow.srv.URL}, "private": {"on"}})
	addChannel(t, h, c, csrf, url.Values{"name": {"morto"}, "kind": {"webhook"}, "url": {"http://127.0.0.1:1/x"}, "private": {"on"}})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s.startNotifier(ctx)
	start := time.Now()
	for i := 0; i < 500; i++ { // far more than the queue holds
		s.store.AddEventT(store.TopicDeployFail, "error", "deploy", "loja", "x")
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("registrar eventos travou por %v", d)
	}
}

// The CLI drives the same routes: channel by name, deploy URL with the secret printed once.
func TestCLINotifyAndHook(t *testing.T) {
	s, h := newTestServer(t)
	setup(t, s, h, nil)
	if err := s.store.Create(store.App{Name: "web", Repo: "https://127.0.0.1:1/x.git", Branch: "main", StartCmd: "x", Port: 3001, Replicas: 1}); err != nil {
		t.Fatal(err)
	}
	rc := newReceiver(t)
	run := func(args ...string) (int, string, string) { return runCLI(t, s, "", args...) }
	if code, out, errs := run("notify", "add", "equipe", "--type", "webhook", "--url", rc.srv.URL, "--private", "--topics", "deploy_fail,oom"); code != 0 {
		t.Fatalf("notify add: %d %s%s", code, out, errs)
	}
	if code, _, errs := run("notify", "add", "ruim", "--type", "slack", "--url", "http://x"); code != 1 || !strings.Contains(errs, "https") {
		t.Errorf("url inválida: %d %s", code, errs)
	}
	if _, out, _ := run("notify", "list"); !strings.Contains(out, "equipe") || !strings.Contains(out, "webhook") || strings.Contains(out, rc.srv.URL) {
		t.Errorf("notify list: %q", out)
	}
	if code, out, errs := run("notify", "test", "equipe"); code != 0 || !strings.Contains(out, "OK:") {
		t.Fatalf("notify test: %d %s%s", code, out, errs)
	}
	rc.waitFor(t, 1)
	if code, _, errs := run("notify", "test", "naoexiste"); code != 1 || !strings.Contains(errs, "naoexiste") {
		t.Errorf("canal inexistente: %d %s", code, errs)
	}
	if code, _, errs := run("notify", "remove", "equipe"); code != 2 || !strings.HasPrefix(errs, "ERRO:") {
		t.Errorf("remove sem --yes deve falhar: %d %s", code, errs)
	}
	if code, out, errs := run("notify", "remove", "equipe", "--yes"); code != 0 {
		t.Fatalf("notify remove: %d %s%s", code, out, errs)
	}

	code, out, errs := run("apps", "hook", "web")
	if code != 0 || !strings.Contains(out, "brd_") || !strings.Contains(out, "/hooks/deploy") {
		t.Fatalf("apps hook: %d %s%s", code, out, errs)
	}
	if code, _, errs := run("apps", "hook", "web"); code != 1 || !strings.Contains(errs, "--regenerate") {
		t.Errorf("hook repetido: %d %s", code, errs)
	}
	if code, out, _ := run("apps", "hook", "web", "--regenerate", "--json"); code != 0 || !strings.Contains(out, `"token": "brd_`) {
		t.Errorf("regenerate: %d %s", code, out)
	}
	if code, out, errs := run("apps", "hook", "web", "--off"); code != 0 || s.store.HasDeployToken("web") {
		t.Errorf("off: %d %s%s", code, out, errs)
	}
}
