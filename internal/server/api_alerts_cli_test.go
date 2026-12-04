package server

import (
	"net"
	"strconv"
	"strings"
	"testing"

	"github.com/viniciusdev772/br_panel/internal/alerts"
)

func TestCLIAlertsAndEmailChannel(t *testing.T) {
	s, h := newTestServer(t)
	setup(t, s, h, nil)
	if err := alerts.EnsureDefaults(s.store); err != nil {
		t.Fatal(err)
	}
	sink := newSMTPSink(t)
	port := strconv.Itoa(sink.ln.Addr().(*net.TCPAddr).Port)

	// The password comes from stdin; with --user and no --password-stdin the CLI refuses.
	code, _, errs := runCLI(t, s, "", "notify", "add", "mail", "--type", "email", "--host", "127.0.0.1", "--port", port, "--tls", "none", "--private",
		"--user", "u", "--from", "p@example.com", "--to", "a@example.com")
	if code == 0 || !strings.Contains(errs, "password-stdin") {
		t.Fatalf("sem --password-stdin: %d %s", code, errs)
	}
	code, out, errs := runCLI(t, s, "senha-de-exemplo\n", "notify", "add", "mail", "--type", "email", "--host", "127.0.0.1", "--port", port, "--tls", "none", "--private",
		"--from", "p@example.com", "--to", "a@example.com,b@example.com", "--password-stdin")
	if code != 0 {
		t.Fatalf("notify add email: %d %s %s", code, out, errs)
	}
	if code, out, errs = runCLI(t, s, "", "notify", "test", "mail", "--yes"); code != 0 {
		t.Fatalf("notify test: %d %s %s", code, out, errs)
	}
	if code, out, _ = runCLI(t, s, "", "notify", "list"); code != 0 || strings.Contains(out, "senha-de-exemplo") || !strings.Contains(out, "a@example.com") {
		t.Fatalf("notify list: %s", out)
	}

	if code, out, errs = runCLI(t, s, "", "alerts", "rules"); code != 0 || !strings.Contains(out, "CPU do servidor alta") {
		t.Fatalf("alerts rules: %d %s %s", code, out, errs)
	}
	if code, out, errs = runCLI(t, s, "", "alerts", "rule-set", "cpu-loja", "--target-kind", "app", "--target", "loja", "--metric", "cpu", "--threshold", "150", "--for", "300", "--severity", "critical", "--channels", "mail"); code != 0 {
		t.Fatalf("rule-set: %d %s %s", code, out, errs)
	}
	var id int64
	for _, r := range s.store.ListAlertRules() {
		if r.Name == "cpu-loja" {
			id = r.ID
			if r.Threshold != 150 || r.ForSeconds != 300 || len(r.Channels) != 1 {
				t.Fatalf("regra: %+v", r)
			}
		}
	}
	if id == 0 {
		t.Fatal("regra não criada")
	}
	// the same name edits the rule
	if code, _, errs = runCLI(t, s, "", "alerts", "rule-set", "cpu-loja", "--threshold", "180", "--channels", ""); code != 0 {
		t.Fatalf("editar: %d %s", code, errs)
	}
	if r, _ := s.store.GetAlertRule(id); r.Threshold != 180 || len(r.Channels) != 0 || r.Metric != "cpu" {
		t.Fatalf("edição: %+v", r)
	}
	code, out, errs = runCLI(t, s, "", "alerts", "rule-set", "ruim", "--metric", "cpu;x")
	if code == 0 {
		t.Fatalf("métrica inválida deveria falhar: %s", errs)
	}
	if code, _, _ = runCLI(t, s, "", "alerts", "rule-toggle", strconv.FormatInt(id, 10)); code != 0 {
		t.Fatal("toggle")
	}
	if r, _ := s.store.GetAlertRule(id); r.Enabled {
		t.Fatal("toggle deveria desligar")
	}
	if code, out, _ = runCLI(t, s, "", "alerts"); code != 0 || !strings.Contains(out, "Nenhum alerta ativo") {
		t.Fatalf("alerts: %s", out)
	}
	if code, _, _ = runCLI(t, s, "", "alerts", "defaults"); code != 0 {
		t.Fatal("defaults")
	}
}
