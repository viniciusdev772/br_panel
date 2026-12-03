package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/viniciusdev772/br_panel/internal/secretbox"
	"github.com/viniciusdev772/br_panel/internal/store"
)

const (
	oldRepo = "https://github.com/o/r.git"
	oldHash = "$2a$10$abcdefghijklmnopqrstuuCQmsqTI6oU5JQFVQLzNuR3KQhYlHZ3S"
)

// richPanel builds the database of an old panel with one of everything the adoption carries.
func richPanel(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	box, err := secretbox.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(dir, "brpanel.db"))
	if err != nil {
		t.Fatal(err)
	}
	st.UseKey(box)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(st.Create(store.App{Name: "api", Repo: oldRepo, Branch: "main", StartCmd: "node x.js", Port: 3001, Domain: "api.example.com", Env: "SEGREDO=abc ", Replicas: 2}))
	must(st.SetWeb("api", store.Web{Domains: []store.WebDomain{{Name: "www.example.com", To: "api.example.com", Permanent: true}},
		Users: []store.WebUser{{Name: "ana", Hash: oldHash}}, Maintenance: true, MaintTitle: "Voltamos já", MaintText: "Em manutenção"}))
	_, err = st.AddMount(store.Mount{App: "api", Name: "dados", Kind: store.MountVolume, Target: "data"})
	must(err)
	_, err = st.AddMount(store.Mount{App: "api", Name: "conf", Kind: store.MountFile, Target: "conf/app.ini", Content: "a=1\n"})
	must(err)
	_, err = st.AddJob(store.Job{App: "api", Name: "limpa", Schedule: "0 3 * * *", Command: "node limpa.js", Enabled: true, Timeout: 120})
	must(err)
	must(st.SetVolumeBackup("api", "daily"))
	must(st.SetDeployToken("api", strings.Repeat("ab", 32)))
	_, err = st.AddBackupTarget(store.BackupTarget{Name: "nuvem", Endpoint: "https://s3.example.com", Region: "us-east-1", Bucket: "b", AccessKey: "AK", SecretKey: "SK-secreta"})
	must(err)

	must(st.SetAppBackupTarget("api", "nuvem"))
	must(st.Create(store.App{Name: "kuma", Repo: "template:uptime-kuma", Branch: "main", Port: 3005, StartCmd: "node s.js"}))
	spec := store.DockerSpec{Source: "image", Image: "nginx:alpine", Registry: "meureg", ContainerPort: 80, Stride: 2}
	must(st.Create(store.App{Name: "dk", Repo: "", Branch: "main", Port: 3010, Runtime: store.RuntimeDocker, Docker: spec, Env: "TOKEN=tk"}))
	rel, err := st.BeginRelease("dk", "deploy", "abc", "msg", store.ReleaseSnapshot{Env: "TOKEN=tk", Spec: spec})
	must(err)
	must(st.FinishRelease(rel.ID, store.ReleaseRetired, "brpanel/dk:r1", "sha256:aa", ""))
	rel2, err := st.BeginRelease("dk", "deploy", "def", "msg2", store.ReleaseSnapshot{Env: "TOKEN=tk2", Spec: spec})
	must(err)
	must(st.FinishRelease(rel2.ID, store.ReleaseRetired, "brpanel/dk:r2", "sha256:bb", ""))
	must(st.ActivateRelease("dk", rel2.ID, 2, 2, 1))
	must(st.AddRegistry(store.Registry{Name: "meureg", Server: "registry.example.com", Username: "u", Password: "p-secreta"}))

	must(st.CreateDatabase(store.Database{Name: "pg", Kind: "postgres", Port: 5433, Username: "app", Password: "senha-do-banco", DBName: "app"}))
	must(st.SetDatabaseSchedule("pg", "daily"))
	must(st.SetDatabaseBackupTarget("pg", "nuvem"))
	must(st.Close())
	return dir
}

func TestCollectAdoptsEverything(t *testing.T) {
	dir := richPanel(t)
	b, warnings, err := collectAdoptable(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(b.Apps) != 3 || len(b.Databases) != 1 || len(b.Registries) != 1 || len(b.Targets) != 1 {
		t.Fatalf("bundle: %d apps %d bancos %d registros %d destinos", len(b.Apps), len(b.Databases), len(b.Registries), len(b.Targets))
	}
	if b.DataDir != dir || b.UnitDir == "" {
		t.Errorf("pastas: %q %q", b.DataDir, b.UnitDir)
	}
	by := map[string]int{}
	for i, a := range b.Apps {
		by[a.Name] = i
	}
	api := b.Apps[by["api"]]
	if api.Env != "SEGREDO=abc " || api.Replicas != 2 || api.Domain != "api.example.com" || len(api.Mounts) != 2 || len(api.Jobs) != 1 ||
		api.VolumeBkp != "daily" || api.BackupTgt != "nuvem" || api.DeployTok != strings.Repeat("ab", 32) {
		t.Errorf("api: %+v", api)
	}
	var web store.Web
	if err := json.Unmarshal(api.Web, &web); err != nil || len(web.Domains) != 1 || len(web.Users) != 1 || web.Users[0].Hash != oldHash || !web.Maintenance || web.MaintTitle != "Voltamos já" {
		t.Errorf("web: %v %+v", err, web)
	}
	if b.Apps[by["kuma"]].Repo != "template:uptime-kuma" {
		t.Error("modelo perdeu o repositório")
	}
	dk := b.Apps[by["dk"]]
	if dk.Runtime != store.RuntimeDocker || len(dk.Releases) != 2 || dk.PortOff != 2 || dk.ActiveN != 1 {
		t.Fatalf("docker: %+v", dk)
	}
	active := 0
	for _, r := range dk.Releases {
		if r.Active {
			active++
			if r.Seq != 2 {
				t.Errorf("a versão ativa deveria ser a 2: %d", r.Seq)
			}
		}
		var snap store.ReleaseSnapshot
		if err := json.Unmarshal(r.Snapshot, &snap); err != nil || !strings.HasPrefix(snap.Env, "TOKEN=tk") {
			t.Errorf("fotografia da versão %d sem o ambiente aberto: %v %q", r.Seq, err, snap.Env)
		}
	}
	if active != 1 {
		t.Errorf("versões ativas: %d", active)
	}
	if b.Databases[0].Password != "senha-do-banco" || b.Databases[0].BackupSchedule != "daily" || b.Databases[0].BackupTarget != "nuvem" {
		t.Errorf("banco: %+v", b.Databases[0])
	}
	if b.Registries[0].Password != "p-secreta" || b.Targets[0].SecretKey != "SK-secreta" {
		t.Errorf("segredos selados não foram abertos: %+v %+v", b.Registries[0], b.Targets[0])
	}
	if !strings.Contains(strings.Join(warnings, "\n"), "não vão junto") {
		t.Errorf("faltou o aviso do que não vai: %v", warnings)
	}
	if _, _, err := collectAdoptable(t.TempDir()); err == nil {
		t.Error("pasta sem banco deveria dar erro")
	}
	// The original is untouched (the copy absorbed the migrations).
	if _, err := os.Stat(filepath.Join(dir, "brpanel.db")); err != nil {
		t.Fatal(err)
	}
}

func TestBridgeDataDir(t *testing.T) {
	root := t.TempDir()
	old := filepath.Join(root, "velho")
	if err := os.MkdirAll(filepath.Join(old, "apps"), 0o755); err != nil {
		t.Fatal(err)
	}
	// Same folder: nothing to do.
	if err := bridgeApply(old, old); err != nil {
		t.Fatal(err)
	}
	// A path that does not exist yet becomes a link, and the files show through it.
	p := filepath.Join(root, "novo", "dados")
	if err := bridgeCheck(p, old); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(p); err == nil {
		t.Fatal("bridgeCheck não pode mudar nada")
	}
	if err := bridgeApply(p, old); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(p, "apps")); err != nil {
		t.Fatalf("o conteúdo não aparece pelo link: %v", err)
	}
	if err := bridgeApply(p, old); err != nil { // again: idempotent
		t.Fatal(err)
	}
	// An empty folder is replaced.
	e := filepath.Join(root, "vazia")
	_ = os.Mkdir(e, 0o755)
	if err := bridgeApply(e, old); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Lstat(e); fi.Mode()&os.ModeSymlink == 0 {
		t.Error("pasta vazia deveria virar link")
	}
	// A folder with content, a link elsewhere, nesting and nonsense are refused untouched.
	full := filepath.Join(root, "cheia")
	_ = os.MkdirAll(filepath.Join(full, "x"), 0o755)
	other := filepath.Join(root, "outro")
	_ = os.Symlink(full, other)
	for _, bad := range []string{full, other, filepath.Join(old, "dentro"), root, "relativo", "/"} {
		if err := bridgeCheck(bad, old); err == nil {
			t.Errorf("%q deveria ser recusado", bad)
		}
	}
	if _, err := os.Stat(filepath.Join(full, "x")); err != nil {
		t.Fatal("a pasta com conteúdo foi tocada")
	}
}
