package cli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestCLILBCommands(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	var got []string
	sample := LBGroupInfo{
		Domain:        "api.example.com",
		Leader:        "api",
		DNSConfigured: true,
		DNSRecords:    []string{"192.0.2.10", "192.0.2.20"},
		Members: []LBMemberInfo{
			{App: "api", Node: "srv1", PublicIP: "192.0.2.10", Leader: true, Healthy: true, InDNS: true},
			{App: "api-srv2", Node: "srv2", PublicIP: "192.0.2.20", Leader: false, Healthy: true, InDNS: true},
		},
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		got = append(got, r.Method+" "+r.URL.Path+" "+r.PostForm.Encode())
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/lb":
			_ = json.NewEncoder(w).Encode([]LBGroupInfo{sample})
		case r.Method == http.MethodGet && r.URL.Path == "/api/lb/api.example.com":
			_ = json.NewEncoder(w).Encode(sample)
		case r.Method == http.MethodPost && r.URL.Path == "/lb/api.example.com/add":
			http.Redirect(w, r, "/?msg="+url.QueryEscape("api-srv2 adicionado ao balanceamento DNS de api.example.com."), http.StatusSeeOther)
		case r.Method == http.MethodPost && r.URL.Path == "/lb/api.example.com/remove":
			http.Redirect(w, r, "/?msg="+url.QueryEscape("api-srv2 removido do balanceamento DNS de api.example.com."), http.StatusSeeOther)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	if err := saveConfig(config{Server: srv.URL, Token: "brp_teste"}); err != nil {
		t.Fatal(err)
	}

	code, out, errOut := runReal(t, "", "lb", "list")
	if code != 0 {
		t.Fatalf("lb list: code=%d out=%q err=%q", code, out, errOut)
	}
	if !strings.Contains(out, "api.example.com") || !strings.Contains(out, "2/2") || !strings.Contains(out, "192.0.2.20") {
		t.Errorf("saída lb list inesperada:\n%s", out)
	}

	code, out, errOut = runReal(t, "", "lb", "show", "api.example.com")
	if code != 0 {
		t.Fatalf("lb show: code=%d out=%q err=%q", code, out, errOut)
	}
	if !strings.Contains(out, "api-srv2") || !strings.Contains(out, "líder") || !strings.Contains(out, "192.0.2.10") {
		t.Errorf("saída lb show inesperada:\n%s", out)
	}

	code, out, errOut = runReal(t, "", "lb", "add", "api.example.com", "api-srv2")
	if code != 0 {
		t.Fatalf("lb add: code=%d out=%q err=%q", code, out, errOut)
	}
	if !strings.Contains(out, "adicionado") {
		t.Errorf("saída lb add inesperada:\n%s", out)
	}

	code, out, errOut = runReal(t, "", "lb", "remove", "api.example.com", "api-srv2")
	if code != 0 {
		t.Fatalf("lb remove: code=%d out=%q err=%q", code, out, errOut)
	}
	if !strings.Contains(out, "removido") {
		t.Errorf("saída lb remove inesperada:\n%s", out)
	}

	want := []string{
		"GET /api/lb ",
		"GET /api/lb/api.example.com ",
		"POST /lb/api.example.com/add app=api-srv2",
		"POST /lb/api.example.com/remove app=api-srv2",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("chamadas:\ngot:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}
