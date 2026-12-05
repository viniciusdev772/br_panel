package templates

import (
	"strings"
	"testing"
)

func mustGet(t *testing.T, id string) Template {
	t.Helper()
	tpl, ok := Get(id)
	if !ok {
		t.Fatalf("modelo %s não existe", id)
	}
	return tpl
}

func TestCheckFitWindows(t *testing.T) {
	win := mustGet(t, "windows")
	small := Host{MemMB: 3900, Cores: 2, Arch: "amd64"} // a "4 GB" plan
	big := Host{MemMB: 32000, Cores: 8, Arch: "amd64"}
	arm := Host{MemMB: 16000, Cores: 4, Arch: "arm64"}
	cases := []struct {
		name    string
		answers map[string]string
		host    Host
		want    string // "" = fits
	}{
		{"padrão num servidor grande", map[string]string{}, big, ""},
		{"Windows 11 num servidor de 4 GB", map[string]string{"VERSION": "11", "RAM_SIZE": "2G"}, small, "pelo menos 5 GB"},
		{"Tiny11 num servidor de 4 GB", map[string]string{"VERSION": "tiny11", "RAM_SIZE": "2G"}, small, ""},
		{"memória que não cabe", map[string]string{"VERSION": "xp", "RAM_SIZE": "8G"}, small, "Memória para o Windows"},
		{"Windows 11 com 2 GB", map[string]string{"VERSION": "11", "RAM_SIZE": "2G"}, big, "escolha pelo menos \"4 GB"},
		{"núcleos demais", map[string]string{"CPU_CORES": "16"}, big, "16 núcleos"},
		{"XP em ARM", map[string]string{"VERSION": "xp", "RAM_SIZE": "1G"}, arm, "não existe para o processador"},
		{"Windows 11 em ARM", map[string]string{"VERSION": "11", "RAM_SIZE": "4G"}, arm, ""},
		{"servidor desconhecido", map[string]string{"VERSION": "2025", "RAM_SIZE": "32G", "CPU_CORES": "16"}, Host{}, ""},
	}
	for _, c := range cases {
		err := win.CheckFit(c.answers, c.host)
		switch {
		case c.want == "" && err != nil:
			t.Errorf("%s: recusado: %v", c.name, err)
		case c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)):
			t.Errorf("%s: esperava erro com %q, veio %v", c.name, c.want, err)
		}
	}
}

func TestWindowsImageFollowsTheProcessor(t *testing.T) {
	win := mustGet(t, "windows")
	for arch, want := range map[string]string{"amd64": "dockurr/windows:6.06", "arm64": "dockurr/windows-arm:6.06", "": "dockurr/windows:6.06"} {
		p, err := win.Instantiate(Input{Name: "win", Runtime: RuntimeDocker, Arch: arch})
		if err != nil {
			t.Fatal(err)
		}
		if p.Docker.Image != want {
			t.Errorf("%q: imagem %s, esperava %s", arch, p.Docker.Image, want)
		}
	}
}

func TestAndroidVersionComesFromTheQuestion(t *testing.T) {
	and := mustGet(t, "android")
	p, err := and.Instantiate(Input{Name: "cel", Runtime: RuntimeDocker, Fields: map[string]string{"ANDROID_VERSION": "emulator_playstore_12.0"}})
	if err != nil {
		t.Fatal(err)
	}
	if p.Docker.Image != "budtmo/docker-android:emulator_playstore_12.0" {
		t.Errorf("imagem %s", p.Docker.Image)
	}
	if !strings.Contains(p.Env, "EMULATOR_DATA_PARTITION=2048m") {
		t.Errorf("espaço para apps fora das variáveis: %s", p.Env)
	}
	// An explicit version still wins (the CLI's --version).
	if p, err = and.Instantiate(Input{Name: "cel", Runtime: RuntimeDocker, Version: "emulator_11.0"}); err != nil || p.Docker.Image != "budtmo/docker-android:emulator_11.0" {
		t.Errorf("versão explícita: %v %v", p.Docker.Image, err)
	}
	if _, err := and.Instantiate(Input{Name: "cel", Runtime: RuntimeDocker, Fields: map[string]string{"ANDROID_VERSION": "emulator_14.0;id"}}); err == nil {
		t.Error("versão fora da lista aceita")
	}
}

func TestDesktopImageComesFromTheQuestion(t *testing.T) {
	desk := mustGet(t, "desktop-linux")
	p, err := desk.Instantiate(Input{Name: "desk", Runtime: RuntimeDocker, Fields: map[string]string{"DESKTOP": "debian-vnc-xfce-chromium-g3:13"}})
	if err != nil {
		t.Fatal(err)
	}
	if p.Docker.Image != "accetto/debian-vnc-xfce-chromium-g3:13" {
		t.Errorf("imagem %s", p.Docker.Image)
	}
	if p, _ := desk.Instantiate(Input{Name: "desk", Runtime: RuntimeDocker}); p.Docker == nil || p.Docker.Image != "accetto/ubuntu-vnc-xfce-firefox-g3:24.04" {
		t.Errorf("imagem padrão: %+v", p.Docker)
	}
	if desk.DockerImage() != "accetto/ubuntu-vnc-xfce-firefox-g3:24.04" {
		t.Errorf("DockerImage: %s", desk.DockerImage())
	}
	if _, err := desk.Instantiate(Input{Name: "desk", Runtime: RuntimeDocker, Fields: map[string]string{"DESKTOP": "evil/image:latest"}}); err == nil {
		t.Error("imagem fora da lista aceita")
	}
}

func TestValidateRefusesUnsafeImageChoices(t *testing.T) {
	base := mustGet(t, "desktop-linux")
	for _, bad := range []string{"../x:1", "Ubuntu:1", "a b:1", "x:-1", "x@sha256:abc"} {
		tpl := base
		tpl.Fields = append([]Field(nil), base.Fields...)
		f := tpl.Fields[0]
		f.Choices = []Choice{{Value: bad, Label: "x"}}
		f.Default = bad
		tpl.Fields[0] = f
		if err := Validate(tpl); err == nil {
			t.Errorf("opção de imagem %q aceita", bad)
		}
	}
}

func TestMemText(t *testing.T) {
	for mb, want := range map[int]string{512: "512 MB", 1024: "1 GB", 3584: "3,5 GB", 5120: "5 GB"} {
		if got := MemText(mb); got != want {
			t.Errorf("%d: %s", mb, got)
		}
	}
}
