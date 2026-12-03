package dbengine

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// The standard-port forward works on the database's own server too: the same socket and service
// units, written by the agent, and it is gone with the database.
func TestRemoteForwardOfTheStandardPort(t *testing.T) {
	h := newRemoteHarness(t)
	m, f := h.m, h.f
	g := createRemoteReady(t, h, "cache", Redis, CreateOpts{})
	f.listenOn = func(_ string, port int) bool { return port != 6379 }
	if err := writeFakeBin(f.bin, map[string]string{"systemd-socket-proxyd": "#!/bin/sh\nexit 0\n"}); err != nil {
		t.Fatal(err)
	}
	if st := m.ForwardState(g); st.Active || !st.Possible || st.Port != 6379 {
		t.Fatalf("estado inicial: %+v", st)
	}
	if err := m.EnableForward("cache"); err != nil {
		t.Fatal(err)
	}
	sock := read(t, filepath.Join(f.remote, "units", "brpanelfwd-cache.socket"))
	svc := read(t, filepath.Join(f.remote, "units", "brpanelfwd-cache.service"))
	if !strings.Contains(sock, "ListenStream=127.0.0.1:6379") ||
		!strings.Contains(svc, filepath.Join(f.bin, "systemd-socket-proxyd")+" 127.0.0.1:"+strconv.Itoa(g.Port)) ||
		!strings.Contains(svc, "Requires=brpaneldb-cache.service") {
		t.Errorf("units:\n%s\n%s", sock, svc)
	}
	if !strings.Contains(strings.Join(f.ctls, "\n"), "enable --now brpanelfwd-cache.socket") {
		t.Errorf("systemctl: %v", f.ctls)
	}
	if st := m.ForwardState(g); !st.Active {
		t.Error("deveria constar como ativo")
	}
	if err := m.DisableForward("cache"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(f.remote, "units", "brpanelfwd-cache.socket")); err == nil {
		t.Error("o socket deveria sumir")
	}
	// Left on, the forward goes away with the database.
	if err := m.EnableForward("cache"); err != nil {
		t.Fatal(err)
	}
	if err := m.Delete("cache"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(f.remote, "units", "brpanelfwd-cache.service")); err == nil {
		t.Error("o repasse deveria sumir junto com o banco")
	}
}
