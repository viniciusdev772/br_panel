package server

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/viniciusdev772/br_panel/internal/store"
)

// A login is an Argon2id pass: only a few may run at once, the rest wait and are then refused,
// so many addresses asking together cannot take the server's memory.
func TestLoginChecksAreBounded(t *testing.T) {
	s, h := newTestServer(t)
	setup(t, s, h, nil)
	s.loginWait = 20 * time.Millisecond
	for range cap(s.loginSem) {
		s.loginSem <- struct{}{}
	}
	form := url.Values{"username": {"admin"}, "password": {testPassword}}
	if w := do(h, "POST", "/login", form); w.Code != http.StatusServiceUnavailable || sessionCookie(w) != nil {
		t.Fatalf("com todas as vagas ocupadas: %d", w.Code)
	}
	for range cap(s.loginSem) {
		<-s.loginSem
	}
	if w := do(h, "POST", "/login", form); w.Code != http.StatusSeeOther || sessionCookie(w) == nil {
		t.Fatalf("com vaga livre: %d %s", w.Code, w.Body.String())
	}
	if len(s.loginSem) != 0 {
		t.Errorf("a vaga não foi devolvida: %d", len(s.loginSem))
	}
}

func TestHSTSOnlyOverHTTPS(t *testing.T) {
	_, h := newTestServer(t)
	get := func(remote string) string {
		r := httptest.NewRequest("GET", "/api/v1/session", nil)
		r.RemoteAddr = remote
		r.Header.Set("X-Forwarded-Proto", "https")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Header().Get("Strict-Transport-Security")
	}
	if v := get("127.0.0.1:5000"); !strings.HasPrefix(v, "max-age=") {
		t.Errorf("atrás do nginx com https: %q", v)
	}
	if v := get("198.51.100.7:5000"); v != "" {
		t.Errorf("cliente remoto em http não pode forjar o https: %q", v)
	}
}

// Without an announced token the wizard is closed: an empty token must never match.
func TestSetupRefusesEmptyToken(t *testing.T) {
	s, h := newTestServer(t)
	s.setupToken = ""
	for _, tok := range []string{"", " "} {
		form := url.Values{"token": {tok}, "username": {"admin"}, "password": {testPassword}, "password2": {testPassword}}
		if w := do(h, "POST", "/setup", form); w.Code != http.StatusForbidden || sessionCookie(w) != nil {
			t.Errorf("token %q: %d", tok, w.Code)
		}
	}
	if s.configured.Load() {
		t.Fatal("o painel foi configurado sem o código de instalação")
	}
}

// The invitation command is run by a shell (pasted by the user, or as root over SSH): a Host
// header is never trusted to be part of it.
func TestPanelHostRefusesShellText(t *testing.T) {
	s, _ := newTestServer(t)
	s.detectIP = func() (string, error) { return "", errors.New("sem rede") }
	for host, want := range map[string]string{
		"painel.example.com:8080": "painel.example.com",
		"192.0.2.10":              "192.0.2.10",
		"[2001:db8::1]:8080":      "2001:db8::1",
		"x;reboot;:8080":          "",
		"$(id).example.com":       "",
		"a'b.example.com:8080":    "",
		"a`id`.example.com":       "",
		"x&&id":                   "",
		"a|sh":                    "",
		"":                        "",
	} {
		r := httptest.NewRequest("POST", "/servers/invite", nil)
		r.Host = host
		if got := s.panelHost(r); got != want {
			t.Errorf("Host %q: %q, esperado %q", host, got, want)
		}
	}
}

// The viewer is code from the image: headers that act on the panel's own origin do not pass.
func TestScreenProxyDropsOriginWideHeaders(t *testing.T) {
	s, h := newTestServer(t)
	setup(t, s, h, nil)
	viewer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Clear-Site-Data", `"cookies", "storage"`)
		w.Header().Set("Reporting-Endpoints", `x="https://example.com/r"`)
		w.Header().Set("Content-Security-Policy-Report-Only", "default-src 'none'; report-to x")
		_, _ = io.WriteString(w, "ok")
	}))
	defer viewer.Close()
	port, _ := strconv.Atoi(viewer.URL[strings.LastIndex(viewer.URL, ":")+1:])
	if err := s.store.Create(store.App{Name: "win", Runtime: store.RuntimeDocker, Port: port, Replicas: 1,
		Docker: store.DockerSpec{Source: "image", Image: "dockurr/windows:6.06", ContainerPort: 8006}}); err != nil {
		t.Fatal(err)
	}
	s.store.SetKind("win", "Template: Windows (máquina virtual)")
	panel := httptest.NewServer(h)
	defer panel.Close()
	res, err := http.Get(panel.URL + "/tela/win/" + s.screenToken("win", time.Now().Add(time.Hour)) + "/")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusOK || string(body) != "ok" {
		t.Fatalf("proxy: %d %s", res.StatusCode, body)
	}
	for _, k := range []string{"Clear-Site-Data", "Reporting-Endpoints", "Content-Security-Policy-Report-Only"} {
		if v := res.Header.Get(k); v != "" {
			t.Errorf("%s do contêiner chegou ao navegador: %q", k, v)
		}
	}
}
