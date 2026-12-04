package server

import (
	"bufio"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/viniciusdev772/br_panel/internal/store"
)

// fakeViewer is the container's viewer: it records what reached it, redirects /old, sets a cookie
// and answers a WebSocket upgrade with an echo of one line.
func fakeViewer(t *testing.T) (*httptest.Server, *http.Request) {
	t.Helper()
	seen := &http.Request{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*seen = *r.Clone(r.Context())
		switch {
		case r.Header.Get("Upgrade") == "websocket":
			conn, buf, err := w.(http.Hijacker).Hijack()
			if err != nil {
				return
			}
			defer conn.Close()
			_, _ = buf.WriteString("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n\r\n")
			_ = buf.Flush()
			line, _ := buf.ReadString('\n')
			_, _ = buf.WriteString("eco:" + line)
			_ = buf.Flush()
		case r.URL.Path == "/old":
			http.Redirect(w, r, "/vnc.html", http.StatusFound)
		default:
			w.Header().Set("Set-Cookie", "x=1; Path=/")
			w.Header().Set("X-Frame-Options", "DENY")
			_, _ = io.WriteString(w, "tela ok")
		}
	}))
	t.Cleanup(srv.Close)
	return srv, seen
}

func TestScreenProxy(t *testing.T) {
	s, h := newTestServer(t)
	c := setup(t, s, h, nil)
	viewer, seen := fakeViewer(t)
	port, _ := strconv.Atoi(viewer.URL[strings.LastIndex(viewer.URL, ":")+1:])
	win := store.App{Name: "win", Runtime: store.RuntimeDocker, Port: port, Replicas: 1, Docker: store.DockerSpec{Source: "image", Image: "dockurr/windows:6.06", ContainerPort: 8006}}
	plain := store.App{Name: "site", Runtime: store.RuntimeDocker, Port: port, Replicas: 1, Docker: store.DockerSpec{Source: "image", Image: "nginx:1.27", ContainerPort: 80}}
	for _, a := range []store.App{win, plain} {
		if err := s.store.Create(a); err != nil {
			t.Fatal(err)
		}
	}
	s.store.SetKind("win", "Template: Windows (máquina virtual)")

	// The link needs a session; an app without a screen has none.
	if w := doJSON(h, "GET", "/api/v1/apps/win/screen", nil, ""); w.Code == http.StatusOK {
		t.Fatal("link da tela sem sessão")
	}
	if w := doJSON(h, "GET", "/api/v1/apps/site/screen", nil, "", c); w.Code != http.StatusNotFound {
		t.Errorf("app sem tela: %d", w.Code)
	}
	w := doJSON(h, "GET", "/api/v1/apps/win/screen", nil, "", c)
	var v screenView
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil || !strings.HasPrefix(v.URL, "/tela/win/") {
		t.Fatalf("link: %d %s", w.Code, w.Body.String())
	}
	base := strings.TrimSuffix(v.URL, "/") // the Windows viewer opens at the root

	// A noVNC screen gets its WebSocket path with the prefix (noVNC 1.5 builds it from the host root).
	// It also carries the viewer's password, so nobody types it.
	s.store.SetKind("site", "Template: Celular Android (emulador)")
	site, _ := s.store.Get("site")
	site.Env = "VNC_PASSWORD=a b&c"
	if err := s.store.UpdateConfig(site); err != nil {
		t.Fatal(err)
	}
	w = doJSON(h, "GET", "/api/v1/apps/site/screen", nil, "", c)
	var nv screenView
	if err := json.Unmarshal(w.Body.Bytes(), &nv); err != nil || !strings.Contains(nv.URL, "&path=tela/site/") || !strings.Contains(nv.URL, "/websockify&password=a+b%26c") || strings.Contains(nv.URL, "{{") {
		t.Errorf("link do noVNC: %s", w.Body.String())
	}
	s.store.SetKind("site", "")

	panel := httptest.NewServer(h)
	defer panel.Close()
	noRedirect := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	get := func(path string, hdr map[string]string) *http.Response {
		t.Helper()
		req, _ := http.NewRequest("GET", panel.URL+path, nil)
		for k, v := range hdr {
			req.Header.Set(k, v)
		}
		res, err := noRedirect.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}

	tok := strings.Split(base, "/")[3]
	expired := s.screenToken("win", time.Now().Add(-time.Minute))
	other := s.screenToken("site", time.Now().Add(time.Hour))
	for _, p := range []string{"/tela/win/x.y/", "/tela/win/" + expired + "/", "/tela/win/" + other + "/", "/tela/site/" + other + "/",
		"/tela/win/" + tok + "a/", "/tela/../win/" + tok + "/"} {
		if res := get(p, nil); res.StatusCode == http.StatusOK {
			t.Errorf("%s: %d", p, res.StatusCode)
		}
	}

	res := get(base, nil)
	if res.StatusCode != http.StatusFound || res.Header.Get("Location") != base+"/" {
		t.Errorf("sem a barra final: %d %q", res.StatusCode, res.Header.Get("Location"))
	}

	res = get(base+"/app/ui.js?x=1", map[string]string{"Cookie": "brpanel_session=segredo", "Authorization": "Basic dTpzZWdyZWRv", "Origin": "null"})
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusOK || string(body) != "tela ok" {
		t.Fatalf("proxy: %d %s", res.StatusCode, body)
	}
	if seen.URL.Path != "/app/ui.js" || seen.URL.RawQuery != "x=1" || seen.Header.Get("Cookie") != "" || seen.Header.Get("Authorization") != "" || seen.Header.Get("Origin") != "" {
		t.Errorf("o contêiner recebeu: %s %v", seen.URL, seen.Header)
	}
	if csp := res.Header.Get("Content-Security-Policy"); !strings.HasPrefix(csp, "sandbox ") || strings.Contains(csp, "allow-same-origin") || len(res.Header.Values("Content-Security-Policy")) != 1 {
		t.Errorf("CSP: %v", res.Header.Values("Content-Security-Policy"))
	}
	if res.Header.Get("X-Frame-Options") != "" || res.Header.Get("Set-Cookie") != "" {
		t.Errorf("cabeçalhos do contêiner vazaram: %v", res.Header)
	}

	res = get(base+"/old", nil)
	if loc := res.Header.Get("Location"); loc != base+"/vnc.html" {
		t.Errorf("redirecionamento: %q", loc)
	}

	form := url.Values{"a": {"b"}}
	if res, err := http.PostForm(panel.URL+base+"/x", form); err != nil || res.StatusCode == http.StatusOK {
		t.Errorf("POST na tela: %v %v", err, res)
	}

	// The WebSocket of the viewer goes through and back.
	conn, err := net.Dial("tcp", strings.TrimPrefix(panel.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	_, _ = io.WriteString(conn, "GET "+base+"/websockify HTTP/1.1\r\nHost: painel\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Version: 13\r\nSec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\n\r\n")
	br := bufio.NewReader(conn)
	status, _ := br.ReadString('\n')
	if !strings.Contains(status, "101") {
		t.Fatalf("upgrade: %q", status)
	}
	for {
		l, err := br.ReadString('\n')
		if err != nil || l == "\r\n" {
			break
		}
	}
	_, _ = io.WriteString(conn, "oi\n")
	if echo, _ := br.ReadString('\n'); echo != "eco:oi\n" {
		t.Errorf("eco: %q", echo)
	}
	if seen.URL.Path != "/websockify" {
		t.Errorf("caminho do websocket: %q", seen.URL.Path)
	}
}
