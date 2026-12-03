package server

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/viniciusdev772/br_panel/internal/store"
)

// doJSON sends a request the way the new interface does: Accept JSON and the CSRF token in a header.
func doJSON(h http.Handler, method, path string, form url.Values, csrf string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	body := ""
	if form != nil {
		body = form.Encode()
	}
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.RemoteAddr = "198.51.100.1:4000"
	r.Header.Set("Accept", "application/json")
	if form != nil {
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if csrf != "" {
		r.Header.Set("X-CSRF-Token", csrf)
	}
	for _, c := range cookies {
		r.AddCookie(c)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func decodeResult(t *testing.T, w *httptest.ResponseRecorder) result {
	t.Helper()
	if ct := w.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Fatalf("Content-Type %q, corpo %q", ct, w.Body.String())
	}
	var res result
	if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil {
		t.Fatalf("JSON inválido: %v: %q", err, w.Body.String())
	}
	return res
}

func sessionOf(t *testing.T, h http.Handler, cookies ...*http.Cookie) sessionInfo {
	t.Helper()
	w := doJSON(h, "GET", "/api/v1/session", nil, "", cookies...)
	if w.Code != http.StatusOK {
		t.Fatalf("session: %d %s", w.Code, w.Body.String())
	}
	var info sessionInfo
	if err := json.Unmarshal(w.Body.Bytes(), &info); err != nil {
		t.Fatal(err)
	}
	return info
}

func TestSessionBeforeAndAfterSetup(t *testing.T) {
	s, h := newTestServer(t)
	if info := sessionOf(t, h); info.Configured || info.Authenticated || info.CSRF != "" {
		t.Fatalf("antes do setup: %+v", info)
	}
	c := setup(t, s, h, nil)
	if info := sessionOf(t, h); !info.Configured || info.Authenticated {
		t.Fatalf("sem cookie: %+v", info)
	}
	info := sessionOf(t, h, c)
	if !info.Authenticated || info.User != "admin" || info.CSRF == "" {
		t.Fatalf("com cookie: %+v", info)
	}
}

func TestJSONLoginAndGate(t *testing.T) {
	s, h := newTestServer(t)
	// Before setup, JSON requests get a result that points to the wizard, not an HTML redirect.
	w := doJSON(h, "GET", "/api/apps", nil, "")
	if w.Code != http.StatusConflict || decodeResult(t, w).Location != "/setup" {
		t.Fatalf("antes do setup: %d %s", w.Code, w.Body.String())
	}
	setup(t, s, h, nil)

	w = doJSON(h, "POST", "/login", url.Values{"username": {"admin"}, "password": {"errada"}}, "")
	if res := decodeResult(t, w); w.Code != http.StatusUnauthorized || res.OK || !strings.Contains(res.Error, "incorretos") {
		t.Fatalf("senha errada: %d %+v", w.Code, res)
	}
	w = doJSON(h, "POST", "/login", url.Values{"username": {"admin"}, "password": {testPassword}}, "")
	if res := decodeResult(t, w); w.Code != http.StatusOK || !res.OK || res.Location != "/" {
		t.Fatalf("login: %d %+v", w.Code, res)
	}
	if sessionCookie(w) == nil {
		t.Fatal("login em JSON deveria abrir sessão")
	}

	// Without a session, protected routes answer 401 instead of redirecting to /login.
	w = doJSON(h, "GET", "/api/apps", nil, "")
	if res := decodeResult(t, w); w.Code != http.StatusUnauthorized || res.Location != "/login" {
		t.Fatalf("sem sessão: %d %+v", w.Code, res)
	}
}

func TestJSONActionsAndCSRFHeader(t *testing.T) {
	s, h := newTestServer(t)
	c := setup(t, s, h, nil)
	csrf := sessionOf(t, h, c).CSRF

	// Wrong or missing CSRF header: refused, as JSON.
	for _, tok := range []string{"", "errado"} {
		w := doJSON(h, "POST", "/cli/tokens/1/revoke", url.Values{}, tok, c)
		if res := decodeResult(t, w); w.Code != http.StatusForbidden || res.OK || res.Error == "" {
			t.Fatalf("CSRF %q: %d %+v", tok, w.Code, res)
		}
	}

	// A failed action (the handler redirects with "Falha: …") becomes 422 with the message.
	w := doJSON(h, "POST", "/cli/tokens/999/revoke", url.Values{}, csrf, c)
	if res := decodeResult(t, w); w.Code != http.StatusUnprocessableEntity || res.OK || !strings.Contains(res.Error, "não encontrado") {
		t.Fatalf("falha: %d %+v", w.Code, res)
	}

	// A form that re-renders with the new token returns it in the result.
	w = doJSON(h, "POST", "/cli/tokens", url.Values{"name": {"notebook"}}, csrf, c)
	res := decodeResult(t, w)
	if w.Code != http.StatusOK || !res.OK || !strings.HasPrefix(res.Token, "brp_") {
		t.Fatalf("token: %d %+v", w.Code, res)
	}
	toks := s.store.ListTokens()
	if len(toks) != 1 {
		t.Fatalf("tokens: %+v", toks)
	}

	// A successful action keeps the message and the page the classic UI would open.
	w = doJSON(h, "POST", "/cli/tokens/"+strconv.FormatInt(toks[0].ID, 10)+"/revoke", url.Values{}, csrf, c)
	if res := decodeResult(t, w); w.Code != http.StatusOK || !res.OK || res.Message != "Token revogado." || res.Location != "/settings/access/#acesso-remoto" {
		t.Fatalf("revogar: %d %+v", w.Code, res)
	}

	// A form validation error re-renders the page: JSON 422 with the error.
	w = doJSON(h, "POST", "/apps", url.Values{"name": {"x y"}}, csrf, c)
	if res := decodeResult(t, w); w.Code != http.StatusUnprocessableEntity || res.OK || res.Error == "" {
		t.Fatalf("validação: %d %+v", w.Code, res)
	}

	// Plain reads are untouched.
	w = doJSON(h, "GET", "/api/apps", nil, "", c)
	if w.Code != http.StatusOK || !strings.HasPrefix(strings.TrimSpace(w.Body.String()), "[") {
		t.Fatalf("leitura: %d %s", w.Code, w.Body.String())
	}

	// The classic page still gets its redirect and the form field still works.
	form := url.Values{"csrf": {csrf}}
	if w := do(h, "POST", "/cli/tokens/999/revoke", form, c); w.Code != http.StatusSeeOther {
		t.Fatalf("página clássica: %d", w.Code)
	}
}

func TestRedirectResult(t *testing.T) {
	cases := []struct {
		loc    string
		status int
		ok     bool
		next   string
	}{
		{"/apps/x?msg=Deploy+iniciado.#deploy", http.StatusOK, true, "/apps/x#deploy"},
		{"/apps/x?msg=Falha%3A+nada", http.StatusUnprocessableEntity, false, "/apps/x"},
		{"/?msg=J%C3%A1+existe+uma+app", http.StatusUnprocessableEntity, false, "/"},
		{"/", http.StatusOK, true, "/"},
		{"https://github.com/apps/x/installations/new", http.StatusOK, true, "https://github.com/apps/x/installations/new"},
	}
	for _, c := range cases {
		status, res := redirectResult(c.loc)
		if status != c.status || res.OK != c.ok || res.Location != c.next {
			t.Errorf("%s: %d %+v", c.loc, status, res)
		}
	}
}

func TestEventsStream(t *testing.T) {
	s, h := newTestServer(t)
	c := setup(t, s, h, nil)
	if err := s.store.Create(store.App{Name: "site", Repo: "https://github.com/example/site", Branch: "main", Port: 3100}); err != nil {
		t.Fatal(err)
	}
	logPath := s.dep.Paths.LogFile("site")
	if err := os.WriteFile(logPath, []byte("antigo\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Without a session the stream is refused like any protected route.
	if w := doJSON(h, "GET", "/api/v1/events", nil, ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("sem sessão: %d", w.Code)
	}

	srv := httptest.NewServer(h)
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", srv.URL+"/api/v1/events?app=site", nil)
	req.Header.Set("Accept", "text/event-stream, application/json")
	req.AddCookie(c)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("stream: %d %s", resp.StatusCode, resp.Header.Get("Content-Type"))
	}

	events := make(chan [2]string, 16)
	go func() {
		sc := bufio.NewScanner(resp.Body)
		var ev string
		for sc.Scan() {
			line := sc.Text()
			switch {
			case strings.HasPrefix(line, "event: "):
				ev = strings.TrimPrefix(line, "event: ")
			case strings.HasPrefix(line, "data: "):
				events <- [2]string{ev, strings.TrimPrefix(line, "data: ")}
			}
		}
		close(events)
	}()
	want := func(name string, check func(data string) bool) {
		t.Helper()
		for {
			select {
			case e, ok := <-events:
				if !ok {
					t.Fatalf("stream terminou antes de %q", name)
				}
				if e[0] == name && (check == nil || check(e[1])) {
					return
				}
			case <-ctx.Done():
				t.Fatalf("sem evento %q", name)
			}
		}
	}
	want("ready", nil)
	want("overview", func(d string) bool { return strings.Contains(d, `"site"`) })

	// Only what is written after the stream opened is sent (the app is not deploying).
	f, err := os.OpenFile(logPath, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString("==> clonando\n")
	f.Close()
	want("log", func(d string) bool {
		var e logEvent
		return json.Unmarshal([]byte(d), &e) == nil && e.Text == "==> clonando\n" && !strings.Contains(e.Text, "antigo")
	})

	// A new deploy truncates the log: the event says so.
	if err := os.WriteFile(logPath, []byte("novo\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	want("log", func(d string) bool {
		var e logEvent
		return json.Unmarshal([]byte(d), &e) == nil && e.Reset && e.Text == "novo\n"
	})
}

func TestLiveHubLimit(t *testing.T) {
	var h liveHub
	compute := func() []byte { return []byte("{}") }
	var chans []chan []byte
	for range maxLiveStreams {
		ch, _, ok := h.subscribe(compute)
		if !ok {
			t.Fatal("deveria aceitar até o limite")
		}
		chans = append(chans, ch)
	}
	if _, _, ok := h.subscribe(compute); ok {
		t.Fatal("deveria recusar acima do limite")
	}
	for _, ch := range chans {
		h.unsubscribe(ch)
	}
}
