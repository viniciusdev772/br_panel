package server

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/viniciusdev772/br_panel/internal/store"
)

func newHookApp(t *testing.T, s *Server, name string) {
	t.Helper()
	// An address that refuses the connection at once: the deploy starts and fails fast.
	if err := s.store.Create(store.App{Name: name, Repo: "https://127.0.0.1:1/x.git", Branch: "main", StartCmd: "x"}); err != nil {
		t.Fatal(err)
	}
}

func hookPost(h http.Handler, path, bearer, ip string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("POST", path, strings.NewReader(""))
	r.RemoteAddr = ip + ":1"
	if bearer != "" {
		r.Header.Set("Authorization", "Bearer "+bearer)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

// activate turns the trigger on through the real route and returns the secret.
func activateHook(t *testing.T, s *Server, h http.Handler, c *http.Cookie, app, action string) string {
	t.Helper()
	csrf := csrfOf(t, h, "/apps/"+app, c)
	w := do(h, "POST", "/apps/"+app+"/hook", url.Values{"csrf": {csrf}, "action": {action}}, c)
	if w.Code != http.StatusOK {
		t.Fatalf("hook %s: %d %s", action, w.Code, w.Body.String())
	}
	body := w.Body.String()
	i := strings.Index(body, "Authorization: Bearer brd_")
	if i < 0 {
		t.Fatalf("o segredo deveria aparecer na página: %.300s", body)
	}
	rest := body[i+len("Authorization: Bearer "):]
	return rest[:strings.IndexAny(rest, " \"<")]
}

func TestHookManageRouteNeedsSessionAndCSRF(t *testing.T) {
	s, h := newTestServer(t)
	c := setup(t, s, h, nil)
	newHookApp(t, s, "loja")
	form := url.Values{"action": {"create"}}
	if w := do(h, "POST", "/apps/loja/hook", form); w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/login" {
		t.Errorf("sem sessão: %d %s", w.Code, w.Header().Get("Location"))
	}
	if w := do(h, "POST", "/apps/loja/hook", form, c); w.Code != http.StatusForbidden {
		t.Errorf("sem CSRF: %d", w.Code)
	}
	if s.store.HasDeployToken("loja") {
		t.Fatal("nada pode ter sido ativado")
	}
	secret := activateHook(t, s, h, c, "loja", "create")
	if !strings.HasPrefix(secret, "brd_") || !s.store.HasDeployToken("loja") {
		t.Fatalf("segredo %q", secret)
	}
	// only the SHA-256 is stored
	if got := s.store.DeployTokenHash("loja"); got == secret || got != hashToken(secret) {
		t.Errorf("o banco deve guardar só o hash: %q", got)
	}
	// the secret is not shown again
	if body := do(h, "GET", "/apps/loja", nil, c).Body.String(); strings.Contains(body, secret) {
		t.Error("a página normal da app não pode mostrar o segredo")
	}
	// create twice is refused, regenerate/off work
	csrf := csrfOf(t, h, "/apps/loja", c)
	if w := do(h, "POST", "/apps/loja/hook", url.Values{"csrf": {csrf}, "action": {"create"}}, c); w.Code != http.StatusSeeOther || !strings.Contains(w.Header().Get("Location"), "Falha") {
		t.Errorf("create repetido: %d %s", w.Code, w.Header().Get("Location"))
	}
	if w := do(h, "POST", "/apps/loja/hook", url.Values{"csrf": {csrf}, "action": {"bogus"}}, c); !strings.Contains(w.Header().Get("Location"), "Falha") {
		t.Errorf("ação inválida: %s", w.Header().Get("Location"))
	}
	if w := do(h, "POST", "/apps/loja/hook", url.Values{"csrf": {csrf}, "action": {"off"}}, c); w.Code != http.StatusSeeOther || s.store.HasDeployToken("loja") {
		t.Errorf("off: %d", w.Code)
	}
	if w := do(h, "POST", "/apps/nao-existe/hook", url.Values{"csrf": {csrf}, "action": {"create"}}, c); w.Code != http.StatusNotFound {
		t.Errorf("app inexistente: %d", w.Code)
	}
}

func TestDeployHookStartsDeployAndRejectsBadTokens(t *testing.T) {
	s, h := newTestServer(t)
	c := setup(t, s, h, nil)
	newHookApp(t, s, "loja")
	newHookApp(t, s, "api")
	secret := activateHook(t, s, h, c, "loja", "create")

	// wrong, malformed and empty tokens are all the same 404
	for _, bad := range []string{"brd_" + strings.Repeat("a", 43), "outro", "brd_", ""} {
		if w := hookPost(h, "/hooks/deploy", bad, "203.0.113.7"); w.Code != http.StatusNotFound {
			t.Errorf("token %q: %d", bad, w.Code)
		}
	}
	if w := hookPost(h, "/hooks/deploy/"+"brd_"+strings.Repeat("b", 43), "", "203.0.113.8"); w.Code != http.StatusNotFound {
		t.Errorf("caminho com segredo errado: %d", w.Code)
	}
	if a, _ := s.store.Get("loja"); a.Status != store.StatusIdle {
		t.Fatalf("nenhuma tentativa ruim pode publicar: %s", a.Status)
	}

	// Bearer form
	w := hookPost(h, "/hooks/deploy", secret, "203.0.113.9")
	if w.Code != http.StatusAccepted || !strings.Contains(w.Body.String(), "loja") {
		t.Fatalf("Bearer: %d %q", w.Code, w.Body.String())
	}
	waitIdle(t, s, "loja")
	// path form (EasyPanel style) and the other app untouched
	if w := hookPost(h, "/hooks/deploy/"+secret, "", "203.0.113.9"); w.Code != http.StatusAccepted {
		t.Fatalf("caminho: %d %q", w.Code, w.Body.String())
	}
	waitIdle(t, s, "loja")
	if a, _ := s.store.Get("api"); a.Status != store.StatusIdle {
		t.Errorf("o token de uma app não publica a outra: %s", a.Status)
	}
	found := false
	for _, e := range s.store.Events(50) {
		if e.Resource == "loja" && strings.Contains(e.Message, "URL de deploy") {
			found = true
		}
	}
	if !found {
		t.Error("o deploy deveria registrar que veio da URL de deploy")
	}

	// GET never deploys; a body above 1 KiB is refused without deploying
	r := httptest.NewRequest("GET", "/hooks/deploy", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	if rec.Code != http.StatusMethodNotAllowed && rec.Code != http.StatusNotFound {
		t.Errorf("GET: %d", rec.Code)
	}
	big := httptest.NewRequest("POST", "/hooks/deploy", strings.NewReader(strings.Repeat("x", 4096)))
	big.RemoteAddr = "203.0.113.10:1"
	big.Header.Set("Authorization", "Bearer "+secret)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, big)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("corpo grande: %d", rec.Code)
	}
}

func TestDeployHookRegeneratedAndDisabledAre404(t *testing.T) {
	s, h := newTestServer(t)
	c := setup(t, s, h, nil)
	newHookApp(t, s, "loja")
	first := activateHook(t, s, h, c, "loja", "create")
	second := activateHook(t, s, h, c, "loja", "regenerate")
	if first == second {
		t.Fatal("regenerar deve trocar o segredo")
	}
	if w := hookPost(h, "/hooks/deploy", first, "203.0.113.20"); w.Code != http.StatusNotFound {
		t.Errorf("segredo antigo: %d", w.Code)
	}
	csrf := csrfOf(t, h, "/apps/loja", c)
	do(h, "POST", "/apps/loja/hook", url.Values{"csrf": {csrf}, "action": {"off"}}, c)
	if w := hookPost(h, "/hooks/deploy", second, "203.0.113.21"); w.Code != http.StatusNotFound {
		t.Errorf("desativado: %d", w.Code)
	}
	if a, _ := s.store.Get("loja"); a.Status != store.StatusIdle {
		t.Errorf("nada deveria ter sido publicado: %s", a.Status)
	}
}

func TestDeployHookLockoutIsSeparateFromLogin(t *testing.T) {
	s, h := newTestServer(t)
	c := setup(t, s, h, nil)
	newHookApp(t, s, "loja")
	secret := activateHook(t, s, h, c, "loja", "create")
	const ip = "203.0.113.30"
	for i := 0; i < 5; i++ {
		if w := hookPost(h, "/hooks/deploy", "brd_"+strings.Repeat("c", 43), ip); w.Code != http.StatusNotFound {
			t.Fatalf("tentativa %d: %d", i, w.Code)
		}
	}
	// the hook is locked for that address, even with the right secret ...
	if w := hookPost(h, "/hooks/deploy", secret, ip); w.Code != http.StatusTooManyRequests {
		t.Errorf("deveria estar bloqueado: %d", w.Code)
	}
	// ... another address is fine ...
	if w := hookPost(h, "/hooks/deploy", secret, "203.0.113.31"); w.Code != http.StatusAccepted {
		t.Errorf("outro IP: %d", w.Code)
	}
	waitIdle(t, s, "loja")
	// ... and the login of the locked address is not affected.
	r := httptest.NewRequest("POST", "/login", strings.NewReader(url.Values{"username": {"admin"}, "password": {testPassword}}.Encode()))
	r.RemoteAddr = ip + ":1"
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	if rec.Code != http.StatusSeeOther {
		t.Errorf("o login não pode ser bloqueado pelo gatilho: %d", rec.Code)
	}
	// and the reverse: failed logins do not lock the hook
	for i := 0; i < 6; i++ {
		lr := httptest.NewRequest("POST", "/login", strings.NewReader(url.Values{"username": {"admin"}, "password": {"errada"}}.Encode()))
		lr.RemoteAddr = "203.0.113.32:1"
		lr.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		h.ServeHTTP(httptest.NewRecorder(), lr)
	}
	if w := hookPost(h, "/hooks/deploy", secret, "203.0.113.32"); w.Code != http.StatusAccepted {
		t.Errorf("login bloqueado não pode afetar o gatilho: %d", w.Code)
	}
	waitIdle(t, s, "loja")
}

func TestDeployHookHiddenBeforeSetup(t *testing.T) {
	_, h := newTestServer(t) // not configured yet
	if w := hookPost(h, "/hooks/deploy/brd_"+strings.Repeat("d", 43), "", "203.0.113.40"); w.Code != http.StatusNotFound {
		t.Errorf("antes da configuração: %d", w.Code)
	}
}

func TestHookBearerNotTreatedAsPanelToken(t *testing.T) {
	s, h := newTestServer(t)
	setup(t, s, h, nil)
	// A wrong Bearer on the hook is a 404 of the hook, not the 401 + login-lockout of the CLI API.
	w := hookPost(h, "/hooks/deploy", "brd_"+strings.Repeat("e", 43), "203.0.113.50")
	if w.Code != http.StatusNotFound {
		t.Errorf("Bearer do gatilho: %d", w.Code)
	}
}
