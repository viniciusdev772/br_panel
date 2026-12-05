package server

import (
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/viniciusdev772/br_panel/internal/sysinfo"
	"github.com/viniciusdev772/br_panel/internal/templates"
)

// fakeVirt points the KVM detection at a fake /dev and /proc for the test.
func fakeVirt(t *testing.T, kvm bool, flags string) {
	t.Helper()
	oldDev, oldProc := sysinfo.DevRoot, sysinfo.ProcRoot
	t.Cleanup(func() { sysinfo.DevRoot, sysinfo.ProcRoot = oldDev, oldProc })
	sysinfo.DevRoot, sysinfo.ProcRoot = t.TempDir(), t.TempDir()
	if kvm {
		if err := os.WriteFile(filepath.Join(sysinfo.DevRoot, "kvm"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(sysinfo.ProcRoot, "cpuinfo"), []byte("flags\t\t: "+flags+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestCheckVirt(t *testing.T) {
	win, _ := templates.Get("windows")
	and, _ := templates.Get("android")
	desk, _ := templates.Get("desktop-linux")
	for _, c := range []struct {
		name string
		t    templates.Template
		v    *sysinfo.Virt
		want string // "" = accepted
	}{
		{"desconhecido segue", win, nil, ""},
		{"com KVM", win, &sysinfo.Virt{Arch: "amd64", KVM: true}, ""},
		{"VPS sem aninhada", win, &sysinfo.Virt{Arch: "amd64", InVM: true}, "nested virtualization"},
		{"módulo faltando", win, &sysinfo.Virt{Arch: "amd64", CPUFlag: true}, "modprobe"},
		{"BIOS", win, &sysinfo.Virt{Arch: "amd64"}, "BIOS"},
		{"Android em ARM", and, &sysinfo.Virt{Arch: "arm64", KVM: true}, "arm64"},
		{"Windows em ARM (imagem própria)", win, &sysinfo.Virt{Arch: "arm64", KVM: true}, ""},
		{"desktop sem KVM", desk, &sysinfo.Virt{Arch: "amd64", InVM: true}, ""},
	} {
		err := checkVirt(c.t, c.v, "")
		switch {
		case c.want == "" && err != nil:
			t.Errorf("%s: %v", c.name, err)
		case c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)):
			t.Errorf("%s: %v (queria %q)", c.name, err, c.want)
		}
	}
}

// Installing an emulator on a server without KVM is refused before anything is created, with the
// reason; with KVM the app gets /dev/kvm, the shutdown time and the screen of the template.
func TestTemplateInstallEmulatorNeedsKVM(t *testing.T) {
	if runtime.GOARCH != "amd64" {
		t.Skip("os emuladores do catálogo são amd64")
	}
	s, h, c, _ := dbDockerServer(t)
	csrf := csrfOf(t, h, "/templates", c)

	fakeVirt(t, false, "fpu hypervisor")
	r := tplPost(t, h, c, csrf, "windows", url.Values{"name": {"win"}})
	if r.Code != http.StatusUnprocessableEntity || !strings.Contains(r.Body, "KVM") || s.store.CountApps() != 0 {
		t.Fatalf("sem KVM: %d %s (apps %d)", r.Code, r.Body, s.store.CountApps())
	}

	fakeVirt(t, true, "fpu vmx hypervisor")
	r = tplPost(t, h, c, csrf, "windows", url.Values{"name": {"win"}, "field_VERSION": {"10"}, "field_RAM_SIZE": {"6G"}})
	if r.Code != http.StatusSeeOther {
		t.Fatalf("com KVM: %d %s", r.Code, r.Body)
	}
	waitIdle(t, s, "win")
	a, _ := s.store.Get("win")
	if len(a.Docker.Devices) != 1 || a.Docker.Devices[0] != "/dev/kvm" || a.Docker.StopTimeout != 120 || a.Docker.ContainerPort != 8006 {
		t.Errorf("app: %+v", a.Docker)
	}
	if !strings.Contains(a.Env, "VERSION=10") || !strings.Contains(a.Env, "RAM_SIZE=6G") || !strings.Contains(a.Env, "PASSWORD=") {
		t.Errorf("env:\n%s", a.Env)
	}
	if r := tplPost(t, h, c, csrf, "windows", url.Values{"name": {"win2"}, "field_VERSION": {"11; reboot"}}); r.Code != http.StatusUnprocessableEntity {
		t.Errorf("opção fora da lista: %d", r.Code)
	}

	// On a "4 GB" server, Windows 11 is refused before anything is created, naming a lighter
	// choice; Tiny11 with 2 GB fits.
	if err := os.WriteFile(filepath.Join(sysinfo.ProcRoot, "meminfo"), []byte("MemTotal:        3900000 kB\nMemAvailable:    3000000 kB\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	r = tplPost(t, h, c, csrf, "windows", url.Values{"name": {"win3"}, "field_VERSION": {"11"}, "field_RAM_SIZE": {"2G"}})
	if r.Code != http.StatusUnprocessableEntity || !strings.Contains(r.Body, "pelo menos 5 GB") {
		t.Errorf("Windows 11 em servidor de 4 GB: %d %s", r.Code, r.Body)
	}
	if _, ok := s.store.Get("win3"); ok {
		t.Error("a app foi criada mesmo recusada")
	}
	r = tplPost(t, h, c, csrf, "windows", url.Values{"name": {"win3"}, "field_VERSION": {"tiny11"}, "field_RAM_SIZE": {"2G"}})
	if r.Code != http.StatusSeeOther {
		t.Errorf("Tiny11 em servidor de 4 GB: %d %s", r.Code, r.Body)
	}
	waitIdle(t, s, "win3")

	// The servers list says whether emulators run here, in words.
	w := doJSON(h, "GET", "/api/v1/servers", nil, "", c)
	var sv struct {
		Servers []struct {
			KVMNote string `json:"kvm_note"`
			Host    struct {
				Virt struct{ KVM bool } `json:"virt"`
			} `json:"host"`
		} `json:"servers"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &sv); err != nil || len(sv.Servers) == 0 || !sv.Servers[0].Host.Virt.KVM || !strings.Contains(sv.Servers[0].KVMNote, "tem KVM") {
		t.Errorf("servidores: %v %s", err, w.Body.String())
	}
}
