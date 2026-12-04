package server

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/viniciusdev772/br_panel/internal/alerts"
	"github.com/viniciusdev772/br_panel/internal/notify"
	"github.com/viniciusdev772/br_panel/internal/store"
)

func TestAlertRoutesNeedSessionAndCSRF(t *testing.T) {
	s, h := newTestServer(t)
	c := setup(t, s, h, nil)
	if err := alerts.EnsureDefaults(s.store); err != nil {
		t.Fatal(err)
	}
	before := len(s.store.ListAlertRules())
	first := s.store.ListAlertRules()[0]
	posts := map[string]url.Values{
		"/alerts/rules":                               {"name": {"x"}, "kind": {"threshold"}, "metric": {"cpu.used"}},
		"/alerts/rules/defaults":                      {},
		"/alerts/rules/" + id64(first.ID) + "/toggle": {},
		"/alerts/rules/" + id64(first.ID) + "/delete": {},
	}
	for path, form := range posts {
		if w := do(h, "POST", path, form); w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/login" {
			t.Errorf("%s sem sessão: %d", path, w.Code)
		}
		if w := do(h, "POST", path, form, c); w.Code != http.StatusForbidden {
			t.Errorf("%s sem CSRF: %d", path, w.Code)
		}
	}
	got, _ := s.store.GetAlertRule(first.ID)
	if len(s.store.ListAlertRules()) != before || got.Enabled != first.Enabled {
		t.Fatal("nada pode mudar sem sessão ou CSRF")
	}
	for _, p := range []string{"/api/v1/alerts", "/api/v1/alerts/rules"} {
		if w := do(h, "GET", p, nil); w.Code != http.StatusSeeOther {
			t.Errorf("%s sem sessão: %d", p, w.Code)
		}
	}
}

func TestAlertRuleLifecycle(t *testing.T) {
	s, h := newTestServer(t)
	c := setup(t, s, h, nil)
	csrf := csrfOf(t, h, "", c)
	if err := alerts.EnsureDefaults(s.store); err != nil {
		t.Fatal(err)
	}
	post := func(path string, form url.Values) (int, map[string]any) {
		form.Set("csrf", csrf)
		w := doJSON(h, "POST", path, form, csrf, c)
		var m map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &m)
		return w.Code, m
	}

	// invalid rules are refused with the reason
	for _, bad := range []url.Values{
		{"name": {""}, "kind": {"threshold"}, "metric": {"cpu.used"}},
		{"name": {"x"}, "kind": {"threshold"}, "metric": {"cpu; reboot"}},
		{"name": {"x"}, "kind": {"threshold"}, "metric": {"cpu.used"}, "threshold": {"abc"}},
		{"name": {"x\ny"}, "kind": {"threshold"}, "metric": {"cpu.used"}},
		{"name": {"x"}, "kind": {"threshold"}, "metric": {"cpu.used"}, "channels": {"999"}},
	} {
		if code, m := post("/alerts/rules", bad); code != http.StatusUnprocessableEntity || m["error"] == "" {
			t.Errorf("deveria recusar %v: %d %v", bad, code, m)
		}
	}

	n := len(s.store.ListAlertRules())
	code, m := post("/alerts/rules", url.Values{"name": {"CPU do app"}, "kind": {"threshold"}, "target_kind": {"app"}, "target": {"loja"}, "metric": {"cpu"}, "op": {">"}, "threshold": {"150,5"}, "for_seconds": {"120"}, "severity": {"critical"}})
	if code != http.StatusOK || m["ok"] != true {
		t.Fatalf("criar: %d %v", code, m)
	}
	rules := s.store.ListAlertRules()
	if len(rules) != n+1 {
		t.Fatal("regra não criada")
	}
	r := rules[len(rules)-1]
	if r.Threshold != 150.5 || r.ForSeconds != 120 || r.Severity != "critical" || r.Target != "loja" || r.Builtin || !r.Enabled {
		t.Fatalf("regra: %+v", r)
	}

	// edit changes only what was posted
	if code, _ = post("/alerts/rules", url.Values{"id": {id64(r.ID)}, "threshold": {"200"}}); code != http.StatusOK {
		t.Fatalf("editar: %d", code)
	}
	e, _ := s.store.GetAlertRule(r.ID)
	if e.Threshold != 200 || e.Name != "CPU do app" || e.Target != "loja" {
		t.Fatalf("edição: %+v", e)
	}

	post("/alerts/rules/"+id64(r.ID)+"/toggle", url.Values{})
	if e, _ = s.store.GetAlertRule(r.ID); e.Enabled {
		t.Fatal("toggle deveria desligar")
	}
	post("/alerts/rules/"+id64(r.ID)+"/delete", url.Values{})
	if _, ok := s.store.GetAlertRule(r.ID); ok {
		t.Fatal("delete")
	}
	if w := do(h, "POST", "/alerts/rules/9999/toggle", url.Values{"csrf": {csrf}}, c); w.Code != http.StatusNotFound {
		t.Errorf("regra inexistente: %d", w.Code)
	}

	// defaults come back
	builtin := s.store.ListAlertRules()[0]
	_ = s.store.DeleteAlertRule(builtin.ID)
	if code, _ = post("/alerts/rules/defaults", url.Values{}); code != http.StatusOK || len(s.store.ListAlertRules()) != n {
		t.Fatalf("restaurar: %d %d/%d", code, len(s.store.ListAlertRules()), n)
	}

	// reads
	w := doJSON(h, "GET", "/api/v1/alerts/rules", nil, "", c)
	var rv struct {
		Rules    []store.AlertRule `json:"rules"`
		Channels []map[string]any  `json:"channels"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &rv); err != nil || len(rv.Rules) != n || rv.Channels == nil {
		t.Fatalf("regras: %v %s", err, w.Body.String())
	}
	id, _ := s.store.AddAlertRule(store.AlertRule{Name: "t", Kind: "threshold", TargetKind: "host", Metric: "cpu.used", Op: ">", Severity: "warn", Enabled: true})
	_, _ = s.store.OpenAlert(store.Alert{RuleID: id, RuleName: "t", Severity: "warn", Target: "host:local", Started: time.Now().Unix(), Message: "m"})
	w = doJSON(h, "GET", "/api/v1/alerts", nil, "", c)
	var av struct {
		Active  []store.Alert `json:"active"`
		History []store.Alert `json:"history"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &av); err != nil || len(av.Active) != 1 || av.History == nil || av.Active[0].Resolved != nil {
		t.Fatalf("alertas: %v %s", err, w.Body.String())
	}
}

// smtpSink is a minimal SMTP server that stores the last message.
type smtpSink struct {
	ln   net.Listener
	mu   sync.Mutex
	data string
}

func newSMTPSink(t *testing.T) *smtpSink {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	k := &smtpSink{ln: ln}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				r := bufio.NewReader(c)
				c.Write([]byte("220 sink\r\n"))
				for {
					l, err := r.ReadString('\n')
					if err != nil {
						return
					}
					switch up := strings.ToUpper(strings.TrimSpace(l)); {
					case up == "DATA":
						c.Write([]byte("354 go\r\n"))
						var b strings.Builder
						for {
							d, err := r.ReadString('\n')
							if err != nil || d == ".\r\n" {
								break
							}
							b.WriteString(d)
						}
						k.mu.Lock()
						k.data = b.String()
						k.mu.Unlock()
						c.Write([]byte("250 ok\r\n"))
					case up == "QUIT":
						c.Write([]byte("221 bye\r\n"))
						return
					default:
						c.Write([]byte("250 ok\r\n"))
					}
				}
			}()
		}
	}()
	return k
}

func TestEmailChannelAddTestAndAlertDelivery(t *testing.T) {
	s, h := newTestServer(t)
	c := setup(t, s, h, nil)
	csrf := csrfOf(t, h, "", c)
	sink := newSMTPSink(t)
	port := strconv.Itoa(sink.ln.Addr().(*net.TCPAddr).Port)

	form := url.Values{"name": {"email"}, "kind": {"email"}, "host": {"127.0.0.1"}, "port": {port}, "tls": {"none"}, "private": {"on"},
		"from": {"painel@example.com"}, "to": {"ana@example.com,bia@example.com"}, "password": {"senha-de-exemplo"}}
	if w := addChannel(t, h, c, csrf, form); strings.Contains(w.Header().Get("Location"), "salvo") {
		t.Fatalf("criar: %s", w.Header().Get("Location"))
	}
	chans := s.store.ListNotifyChannels()
	if len(chans) != 1 || chans[0].Config.Pass != "senha-de-exemplo" || len(chans[0].Config.To) != 2 {
		t.Fatalf("canal: %+v", chans)
	}
	body := do(h, "GET", "/api/notify", nil, c).Body.String()
	if strings.Contains(body, "senha-de-exemplo") || !strings.Contains(body, "ana@example.com") {
		t.Errorf("a API não pode mostrar a senha: %s", body)
	}
	// bad address / injection is refused
	bad := url.Values{"name": {"e2"}, "kind": {"email"}, "host": {"127.0.0.1"}, "port": {port}, "tls": {"none"}, "private": {"on"}, "from": {"a@example.com\r\nBcc: x@y.z"}, "to": {"ana@example.com"}}
	if w := addChannel(t, h, c, csrf, bad); !strings.Contains(w.Header().Get("Location"), "salvo") || len(s.store.ListNotifyChannels()) != 1 {
		t.Errorf("deveria recusar injeção: %s", w.Header().Get("Location"))
	}

	// the same "Testar" route as the other channels
	if w := do(h, "POST", "/notify/"+id64(chans[0].ID)+"/test", url.Values{"csrf": {csrf}}, c); !strings.Contains(w.Header().Get("Location"), "enviada") {
		t.Fatalf("teste: %s", w.Header().Get("Location"))
	}
	sink.mu.Lock()
	got := sink.data
	sink.mu.Unlock()
	if !strings.Contains(got, "Subject:") || !strings.Contains(got, "funciona") {
		t.Errorf("e-mail de teste: %q", got)
	}

	// alerts reach the channel, honoring the rule's channel list
	err := s.sendAlert(context.Background(), []int64{chans[0].ID + 100}, notify.Event{Topic: "alert", Message: "nao deve sair"})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.sendAlert(context.Background(), nil, notify.Event{Topic: "alert", Level: "warn", App: "local", Message: "CPU alta: 95%"}); err != nil {
		t.Fatal(err)
	}
	sink.mu.Lock()
	defer sink.mu.Unlock()
	if !strings.Contains(sink.data, "CPU alta") {
		t.Errorf("alerta não chegou: %q", sink.data)
	}
}
