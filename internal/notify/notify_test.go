package notify

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// capture is a fake receiver that records the last request.
type capture struct {
	srv    *httptest.Server
	method string
	path   string
	header http.Header
	body   []byte
	calls  atomic.Int32
}

func newCapture(t *testing.T, status func(n int32) int) *capture {
	t.Helper()
	c := &capture{}
	c.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := c.calls.Add(1)
		c.method, c.path, c.header = r.Method, r.URL.Path, r.Header.Clone()
		c.body, _ = io.ReadAll(r.Body)
		code := http.StatusOK
		if status != nil {
			code = status(n)
		}
		w.WriteHeader(code)
	}))
	t.Cleanup(c.srv.Close)
	return c
}

func plain(t *testing.T) {
	t.Helper()
	old, oldDelay := newClient, retryDelay
	newClient = func(Channel) *http.Client { return &http.Client{Timeout: time.Second, CheckRedirect: sameHostRedirect} }
	retryDelay = time.Millisecond
	t.Cleanup(func() { newClient, retryDelay = old, oldDelay })
}

var ev = Event{Topic: "deploy_fail", Level: "error", App: "loja", Message: "Deploy falhou", Time: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)}

func decode(t *testing.T, b []byte) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("corpo não é JSON: %v: %s", err, b)
	}
	return m
}

func TestDiscordPayload(t *testing.T) {
	plain(t)
	c := newCapture(t, nil)
	if err := Send(context.Background(), Channel{Kind: Discord, URL: c.srv.URL + "/api/webhooks/1/x", Private: true}, ev); err != nil {
		t.Fatal(err)
	}
	m := decode(t, c.body)
	if c.method != "POST" || c.path != "/api/webhooks/1/x" || c.header.Get("Content-Type") != "application/json" {
		t.Fatalf("pedido: %s %s %v", c.method, c.path, c.header)
	}
	embeds := m["embeds"].([]any)
	e := embeds[0].(map[string]any)
	if m["content"] != "Deploy falhou — loja" || e["title"] != "Deploy falhou — loja" || e["description"] != "Deploy falhou" ||
		e["color"] != float64(0xef4444) || e["timestamp"] != "2026-01-02T03:04:05Z" {
		t.Fatalf("payload do Discord: %s", c.body)
	}
	if p := m["allowed_mentions"].(map[string]any)["parse"].([]any); len(p) != 0 {
		t.Fatalf("menções precisam estar desligadas: %s", c.body)
	}
}

func TestSlackPayload(t *testing.T) {
	plain(t)
	c := newCapture(t, nil)
	if err := Send(context.Background(), Channel{Kind: Slack, URL: c.srv.URL + "/services/T/B/x", Private: true}, ev); err != nil {
		t.Fatal(err)
	}
	m := decode(t, c.body)
	if len(m) != 1 || m["text"] != "*Deploy falhou* — loja\nDeploy falhou" {
		t.Fatalf("payload do Slack: %s", c.body)
	}
	// A message must never mention anyone: Slack reads <!channel> unless < > & are escaped.
	bad := ev
	bad.Message = "erro <!channel> & <@U123>"
	if err := Send(context.Background(), Channel{Kind: Slack, URL: c.srv.URL + "/services/T/B/x", Private: true}, bad); err != nil {
		t.Fatal(err)
	}
	if m := decode(t, c.body); m["text"] != "*Deploy falhou* — loja\nerro &lt;!channel&gt; &amp; &lt;@U123&gt;" {
		t.Fatalf("payload do Slack sem escape: %s", c.body)
	}
}

func TestTelegramPayload(t *testing.T) {
	plain(t)
	c := newCapture(t, nil)
	old := telegramBase
	telegramBase = c.srv.URL
	t.Cleanup(func() { telegramBase = old })
	ch := Channel{Kind: Telegram, Token: "123456:ABCDEFGHIJKLMNOPQRSTUVWX", Chat: "-100123"}
	if err := Validate(ch); err != nil {
		t.Fatal(err)
	}
	if err := Send(context.Background(), ch, ev); err != nil {
		t.Fatal(err)
	}
	if c.path != "/bot123456:ABCDEFGHIJKLMNOPQRSTUVWX/sendMessage" {
		t.Fatalf("caminho: %s", c.path)
	}
	m := decode(t, c.body)
	if m["chat_id"] != "-100123" || m["text"] != "Deploy falhou — loja\nDeploy falhou" || m["disable_web_page_preview"] != true {
		t.Fatalf("payload do Telegram: %s", c.body)
	}
}

func TestNtfyHeaders(t *testing.T) {
	plain(t)
	c := newCapture(t, nil)
	if err := Send(context.Background(), Channel{Kind: Ntfy, URL: c.srv.URL + "/meu-topico", Token: "tk_abc", Private: true}, ev); err != nil {
		t.Fatal(err)
	}
	if string(c.body) != "Deploy falhou" || c.path != "/meu-topico" {
		t.Fatalf("corpo/caminho: %q %s", c.body, c.path)
	}
	h := c.header
	if h.Get("Title") != "Deploy falhou - loja" || h.Get("Priority") != "high" || h.Get("Tags") != "rotating_light,deploy_fail" || h.Get("Authorization") != "Bearer tk_abc" {
		t.Fatalf("cabeçalhos: %v", h)
	}
	ok := Event{Topic: "deploy_ok", Level: "info", App: "loja", Message: "Deploy concluído"}
	if err := Send(context.Background(), Channel{Kind: Ntfy, URL: c.srv.URL + "/t", Private: true}, ok); err != nil {
		t.Fatal(err)
	}
	if c.header.Get("Priority") != "low" || c.header.Get("Title") != "Deploy concluido - loja" || c.header.Get("Authorization") != "" {
		t.Fatalf("cabeçalhos: %v", c.header)
	}
}

func TestWebhookPayload(t *testing.T) {
	plain(t)
	c := newCapture(t, nil)
	if err := Send(context.Background(), Channel{Kind: Webhook, URL: c.srv.URL + "/in", Private: true}, ev); err != nil {
		t.Fatal(err)
	}
	m := decode(t, c.body)
	want := map[string]any{"event": "deploy_fail", "app": "loja", "message": "Deploy falhou", "time": "2026-01-02T03:04:05Z"}
	if len(m) != len(want) {
		t.Fatalf("campos: %s", c.body)
	}
	for k, v := range want {
		if m[k] != v {
			t.Fatalf("%s = %v, queria %v", k, m[k], v)
		}
	}
}

func TestRetryOnceOnServerError(t *testing.T) {
	plain(t)
	c := newCapture(t, func(n int32) int {
		if n == 1 {
			return 503
		}
		return 200
	})
	if err := Send(context.Background(), Channel{Kind: Webhook, URL: c.srv.URL, Private: true}, ev); err != nil {
		t.Fatal(err)
	}
	if c.calls.Load() != 2 {
		t.Fatalf("tentativas: %d", c.calls.Load())
	}
	// a client error is final: no retry
	c2 := newCapture(t, func(int32) int { return 400 })
	if err := Send(context.Background(), Channel{Kind: Webhook, URL: c2.srv.URL, Private: true}, ev); err == nil || c2.calls.Load() != 1 {
		t.Fatalf("400 não deve repetir: err=%v calls=%d", err, c2.calls.Load())
	}
	// and so is a second failure
	c3 := newCapture(t, func(int32) int { return 500 })
	if err := Send(context.Background(), Channel{Kind: Webhook, URL: c3.srv.URL, Private: true}, ev); err == nil || c3.calls.Load() != 2 {
		t.Fatalf("500 repete uma vez só: err=%v calls=%d", err, c3.calls.Load())
	}
}

func TestErrorDoesNotLeakSecret(t *testing.T) {
	plain(t)
	err := Send(context.Background(), Channel{Kind: Webhook, URL: "http://127.0.0.1:1/segredo-no-caminho", Private: true}, ev)
	if err == nil || strings.Contains(err.Error(), "segredo-no-caminho") {
		t.Fatalf("o erro não pode mostrar o endereço: %v", err)
	}
}

func TestRedirectToOtherHostIsNotFollowed(t *testing.T) {
	plain(t)
	other := newCapture(t, nil)
	redir := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.srv.URL+"/roubado", http.StatusTemporaryRedirect)
	}))
	defer redir.Close()
	_ = Send(context.Background(), Channel{Kind: Webhook, URL: redir.URL, Private: true}, ev)
	if other.calls.Load() != 0 {
		t.Fatal("o redirecionamento para outro host foi seguido")
	}
}

func TestPrivateAddressesRefusedWithoutFlag(t *testing.T) {
	old := retryDelay
	retryDelay = time.Millisecond
	defer func() { retryDelay = old }()
	c := newCapture(t, nil) // 127.0.0.1
	// https scheme is required without the flag, so use the real client against a loopback http server:
	// the scheme check fires first, and the dialer refuses loopback even over a (TLS) server.
	if err := Send(context.Background(), Channel{Kind: Webhook, URL: c.srv.URL}, ev); err == nil || c.calls.Load() != 0 {
		t.Fatalf("http sem a opção de rede privada deve ser recusado: %v", err)
	}
	tls := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer tls.Close()
	if err := Send(context.Background(), Channel{Kind: Webhook, URL: tls.URL}, ev); err == nil || !strings.Contains(err.Error(), "privada") {
		t.Fatalf("endereço de loopback deve ser recusado pelo dialer: %v", err)
	}
}

func TestValidate(t *testing.T) {
	tok := "123456:ABCDEFGHIJKLMNOPQRSTUVWX"
	cases := []struct {
		name string
		ch   Channel
		ok   bool
	}{
		{"discord ok", Channel{Kind: Discord, URL: "https://discord.com/api/webhooks/1/abc"}, true},
		{"discord outro host", Channel{Kind: Discord, URL: "https://evil.example.com/api/webhooks/1/abc"}, false},
		{"discord http", Channel{Kind: Discord, URL: "http://discord.com/api/webhooks/1/abc"}, false},
		{"slack ok", Channel{Kind: Slack, URL: "https://hooks.slack.com/services/T/B/x"}, true},
		{"slack outro", Channel{Kind: Slack, URL: "https://example.com/services/T/B/x"}, false},
		{"telegram ok", Channel{Kind: Telegram, Token: tok, Chat: "@meucanal"}, true},
		{"telegram token ruim", Channel{Kind: Telegram, Token: "abc", Chat: "1"}, false},
		{"telegram chat ruim", Channel{Kind: Telegram, Token: tok, Chat: "x y"}, false},
		{"ntfy ok", Channel{Kind: Ntfy, URL: "https://ntfy.sh/meu-topico"}, true},
		{"ntfy sem topico", Channel{Kind: Ntfy, URL: "https://ntfy.sh/"}, false},
		{"ntfy http privado", Channel{Kind: Ntfy, URL: "http://10.0.0.5/meu-topico", Private: true}, true},
		{"ntfy http", Channel{Kind: Ntfy, URL: "http://10.0.0.5/meu-topico"}, false},
		{"webhook ok", Channel{Kind: Webhook, URL: "https://example.com/in"}, true},
		{"webhook com usuario", Channel{Kind: Webhook, URL: "https://u:p@example.com/in"}, false},
		{"private em slack", Channel{Kind: Slack, URL: "https://hooks.slack.com/services/T/B/x", Private: true}, false},
		{"tipo", Channel{Kind: "sms", URL: "https://example.com"}, false},
	}
	for _, c := range cases {
		if err := Validate(c.ch); (err == nil) != c.ok {
			t.Errorf("%s: err=%v", c.name, err)
		}
	}
}
