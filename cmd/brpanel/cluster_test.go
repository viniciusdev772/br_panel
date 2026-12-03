package main

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/viniciusdev772/br_panel/internal/store"
)

func oldPanel(t *testing.T, apps ...store.App) string {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "brpanel.db"))
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range apps {
		if err := st.Create(a); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.AddMount(store.Mount{App: "vol", Name: "dados", Kind: store.MountVolume, Target: "data"}); err != nil && len(apps) > 3 {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestCollectAdoptable(t *testing.T) {
	const repo = "https://github.com/o/r.git"
	dir := oldPanel(t,
		store.App{Name: "api", Repo: repo, Branch: "main", StartCmd: "node x.js", Port: 3001, Domain: "api.example.com", Env: "SEGREDO=abc", Replicas: 2},
		store.App{Name: "site", Repo: repo, Branch: "main", Port: 3003},
	)
	apps, problems, _, err := collectAdoptable(dir)
	if err != nil || len(problems) != 0 || len(apps) != 2 {
		t.Fatalf("apps=%+v problemas=%v err=%v", apps, problems, err)
	}
	if apps[0].Name != "api" || apps[0].Env != "SEGREDO=abc" || apps[0].Replicas != 2 || apps[0].Domain != "api.example.com" {
		t.Errorf("campos perdidos: %+v", apps[0])
	}

	dir = oldPanel(t,
		store.App{Name: "ok", Repo: repo, Branch: "main", Port: 3001},
		store.App{Name: "dk", Repo: repo, Branch: "main", Port: 3002, Runtime: store.RuntimeDocker, Docker: store.DockerSpec{Source: "image", Image: "nginx:alpine"}},
		store.App{Name: "vol", Repo: repo, Branch: "main", Port: 3003},
		store.App{Name: "dbref", Repo: repo, Branch: "main", Port: 3004, Env: "URL=${{pg.URL}}"},
		store.App{Name: "tpl", Repo: "template:uptime-kuma", Branch: "main", Port: 3005},
	)
	apps, problems, _, err = collectAdoptable(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(apps) != 1 || apps[0].Name != "ok" {
		t.Errorf("só 'ok' pode ser adotada: %+v", apps)
	}
	got := strings.Join(problems, "\n")
	for _, want := range []string{"dk: aplicação Docker", "vol: usa pasta guardada", "dbref: usa variáveis de banco", "tpl: aplicação de modelo"} {
		if !strings.Contains(got, want) {
			t.Errorf("faltou %q:\n%s", want, got)
		}
	}
	if _, _, _, err := collectAdoptable(t.TempDir()); err == nil {
		t.Error("pasta sem banco deveria dar erro")
	}
}
