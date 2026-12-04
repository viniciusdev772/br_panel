package ai

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// One approval must never run two commands: calls that share an id get distinct ones, and a
// history sent back with a repeated id runs nothing.
func TestOneApprovalNeverRunsTwoCalls(t *testing.T) {
	del := json.RawMessage(`{"args":["loja"]}`)
	p := &scripted{turns: []Msg{
		{Role: "assistant", Calls: []Call{{ID: "x", Name: "restart", Args: json.RawMessage(`{}`)}, {ID: "x", Name: "delete", Args: del}, {Name: "delete", Args: del}}},
		{Role: "assistant", Text: "fim"},
	}}
	var ran []string
	a := &Agent{P: p, Tools: []Tool{{Name: "restart", Confirm: true}, {Name: "delete", Confirm: true}},
		Exec: func(_ context.Context, name string, _ json.RawMessage, _ bool) string {
			ran = append(ran, name)
			return "ok"
		}}
	var confirms []string
	emit := func(e Event) {
		if e.T == "confirm" {
			confirms = append(confirms, e.ID)
		}
	}
	hist, err := a.Run(context.Background(), []Msg{{Role: "user", Text: "reinicia"}}, nil, emit)
	if err != nil {
		t.Fatal(err)
	}
	if len(confirms) != 3 || confirms[0] == confirms[1] || confirms[1] == confirms[2] || confirms[2] == "" {
		t.Fatalf("each call needs its own id to be approved: %q", confirms)
	}
	if _, err = a.Run(context.Background(), hist, map[string]bool{"x": true}, emit); err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(ran) != "[restart]" {
		t.Errorf("approving the first call ran %v", ran)
	}

	// A history that comes back with a repeated id (the browser holds it): nothing runs.
	ran = nil
	tampered := []Msg{{Role: "user", Text: "x"}, {Role: "assistant", Calls: []Call{
		{ID: "y", Name: "restart", Args: json.RawMessage(`{}`)}, {ID: "y", Name: "delete", Args: del}}}}
	p.turns = []Msg{{Role: "assistant", Text: "fim"}}
	hist, err = a.Run(context.Background(), tampered, map[string]bool{"y": true}, emit)
	if err != nil {
		t.Fatal(err)
	}
	if len(ran) != 0 || !strings.HasPrefix(hist[1].Calls[1].Out, "ERRO") {
		t.Errorf("repeated id: ran = %v, out = %q", ran, hist[1].Calls[1].Out)
	}
}

func TestTurnDropsCallsBeyondTheLimit(t *testing.T) {
	var calls []Call
	for i := 0; i < MaxCalls+20; i++ {
		calls = append(calls, Call{ID: fmt.Sprint("c", i), Name: "read", Args: json.RawMessage(`{}`)})
	}
	p := &scripted{turns: []Msg{{Role: "assistant", Calls: calls}, {Role: "assistant", Text: "fim"}}}
	n := 0
	a := &Agent{P: p, Tools: []Tool{{Name: "read"}}, Exec: func(context.Context, string, json.RawMessage, bool) string { n++; return "ok" }}
	if _, err := a.Run(context.Background(), []Msg{{Role: "user", Text: "x"}}, nil, func(Event) {}); err != nil {
		t.Fatal(err)
	}
	if n != MaxCalls {
		t.Errorf("ran %d calls, want %d", n, MaxCalls)
	}
}

// A redirect must not carry the key (x-api-key is not dropped by net/http) or the conversation to
// another host.
func TestProviderDoesNotFollowRedirects(t *testing.T) {
	var hits atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.Header.Get("x-api-key") != "" || r.Header.Get("Authorization") != "" {
			t.Errorf("the key followed the redirect: %v", r.Header)
		}
	}))
	defer other.Close()
	// "localhost" instead of 127.0.0.1 makes it another host for net/http.
	target := strings.Replace(other.URL, "127.0.0.1", "localhost", 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target+r.URL.Path, http.StatusTemporaryRedirect)
	}))
	defer srv.Close()
	for _, format := range Formats {
		p, err := New(format, srv.URL, "sk-segredo", "m")
		if err != nil {
			t.Fatal(err)
		}
		_, err = p.Turn(context.Background(), Request{Msgs: []Msg{{Role: "user", Text: "oi"}}}, nil)
		if err == nil || !strings.Contains(err.Error(), "307") {
			t.Errorf("%s: err = %v, want the 307 reported", format, err)
		}
	}
	if hits.Load() != 0 {
		t.Errorf("the redirect was followed %d time(s)", hits.Load())
	}
}

func TestStreamIsBounded(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		chunk := `data: {"choices":[{"delta":{"content":"` + strings.Repeat("a", 64<<10) + `"}}]}` + "\n\n"
		for i := 0; i < 2*maxStream/len(chunk); i++ {
			if _, err := w.Write([]byte(chunk)); err != nil {
				return
			}
		}
	}))
	defer srv.Close()
	p, _ := New(FormatChat, srv.URL, "k", "m")
	m, _ := p.Turn(context.Background(), Request{Msgs: []Msg{{Role: "user", Text: "oi"}}}, nil)
	if len(m.Text) > maxStream {
		t.Errorf("kept %d bytes of an endless answer, limit is %d", len(m.Text), maxStream)
	}
}
