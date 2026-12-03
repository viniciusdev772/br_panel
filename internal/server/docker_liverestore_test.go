package server

import (
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The admin's own "live-restore": false is overridden only by this explicit action; the other keys
// stay, a backup is kept and the Engine is reloaded (no restart).
func TestDockerLiveRestoreToggle(t *testing.T) {
	s, h, c, _, calls := dockerTestServer(t)
	dir := t.TempDir()
	s.dk.daemonPath = filepath.Join(dir, "daemon.json")
	dockerd := filepath.Join(dir, "dockerd")
	if err := os.WriteFile(dockerd, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	s.dk.dockerd = dockerd
	if err := os.WriteFile(s.dk.daemonPath, []byte(`{"live-restore": false, "debug": true}`), 0o644); err != nil {
		t.Fatal(err)
	}
	csrf := csrfOf(t, h, "/docker", c)
	post := func(on string) *http.Response {
		return do(h, "POST", "/docker/daemon", url.Values{"csrf": {csrf}, "action": {"live-restore"}, "on": {on}}, c).Result()
	}
	read := func() map[string]any {
		b, _ := os.ReadFile(s.dk.daemonPath)
		var m map[string]any
		if err := json.Unmarshal(b, &m); err != nil {
			t.Fatalf("%v: %s", err, b)
		}
		return m
	}

	if r := post("1"); r.StatusCode != http.StatusSeeOther || !strings.Contains(r.Header.Get("Location"), "ligado") {
		t.Fatalf("ligar: %d %s", r.StatusCode, r.Header.Get("Location"))
	}
	if m := read(); m["live-restore"] != true || m["debug"] != true {
		t.Errorf("daemon.json: %v", m)
	}
	if strings.Join(*calls, ",") != "reload" {
		t.Errorf("deveria só recarregar: %v", *calls)
	}
	if b, _ := filepath.Glob(s.dk.daemonPath + ".brpanel-*"); len(b) != 1 {
		t.Errorf("cópia de segurança: %v", b)
	}
	// Again: nothing written, nothing reloaded.
	if r := post("1"); !strings.Contains(r.Header.Get("Location"), "j%C3%A1+est%C3%A1+ligado") && !strings.Contains(r.Header.Get("Location"), "já+está+ligado") {
		t.Errorf("segunda vez: %s", r.Header.Get("Location"))
	}
	if strings.Join(*calls, ",") != "reload" {
		t.Errorf("nada a recarregar: %v", *calls)
	}
	if r := post("0"); r.StatusCode != http.StatusSeeOther || read()["live-restore"] != false {
		t.Errorf("desligar: %d %v", r.StatusCode, read())
	}
	// Bad value, broken file: refused, file untouched.
	if r := post("talvez"); r.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("valor inválido: %d", r.StatusCode)
	}
	_ = os.WriteFile(s.dk.daemonPath, []byte("{quebrado"), 0o644)
	if r := post("1"); r.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("arquivo quebrado: %d", r.StatusCode)
	}
	if b, _ := os.ReadFile(s.dk.daemonPath); string(b) != "{quebrado" {
		t.Error("arquivo ilegível não pode ser alterado")
	}
}
