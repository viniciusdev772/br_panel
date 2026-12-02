package store

import (
	"bytes"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/viniciusdev772/br_panel/internal/secretbox"
)

func testBox(t *testing.T) *secretbox.Box {
	t.Helper()
	b, err := secretbox.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// A database at the version before the Docker runtime gets the new columns and tables with their
// defaults: the app keeps running on systemd, with the ports it had.
func TestMigrationM11OnVersion10Database(t *testing.T) {
	path := filepath.Join(t.TempDir(), "v10.db")
	old, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	const v10 = 10
	for _, m := range migrations[:v10] {
		if _, err := old.Exec(m); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := old.Exec(fmt.Sprintf("PRAGMA user_version = %d", v10)); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO apps (name, repo, branch, build_cmd, start_cmd, port, domain, auto_deploy, env, status, replicas, created_at) VALUES ('velho', 'https://github.com/o/r', 'main', '', 'x', 3001, '', 0, '', 'deployed', 3, 1)`,
		`INSERT INTO databases (name, kind, port, username, password, created_at) VALUES ('pg', 'postgres', 5433, 'u', 'p', 1)`,
		`INSERT INTO events (ts, kind, resource, message) VALUES (1, 'deploy', 'velho', 'Deploy concluído')`,
	} {
		if _, err := old.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	old.Close()

	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	a, ok := s.Get("velho")
	if !ok || a.Runtime != RuntimeSystemd || a.IsDocker() || !reflect.DeepEqual(a.Docker, DockerSpec{}) || a.PortOff != 0 || a.ActiveN != 0 || a.ActiveRelease != 0 {
		t.Fatalf("app antigo: %+v ok=%v", a, ok)
	}
	if a.Slots() != 3 || a.InstancePort(2) != 3003 || a.LastPort() != 3003 {
		t.Errorf("portas do app antigo mudaram: slots %d, porta 2 = %d", a.Slots(), a.InstancePort(2))
	}
	if d, ok := s.GetDatabase("pg"); !ok || d.Runtime != "" || d.Image != "" {
		t.Errorf("banco antigo: %+v", d)
	}
	if ev := s.Events(5); len(ev) != 1 || ev[0].Topic != "" || ev[0].Level != "" || ev[0].Message != "Deploy concluído" {
		t.Errorf("eventos: %+v", ev)
	}
	var v int
	if err := s.db.QueryRow(`PRAGMA user_version`).Scan(&v); err != nil || v != len(migrations) {
		t.Errorf("user_version = %d, quero %d", v, len(migrations))
	}
	for _, table := range []string{"releases", "registries"} {
		var n int
		if err := s.db.QueryRow(`SELECT COUNT(*) FROM ` + table).Scan(&n); err != nil {
			t.Errorf("tabela %s: %v", table, err)
		}
	}
}

func TestDockerAppRoundTripAndRuntimeIsImmutable(t *testing.T) {
	s, _ := newTestStore(t)
	spec := DockerSpec{Source: "image", Image: "mirror.gcr.io/library/nginx:alpine", ContainerPort: 80, Stride: 2, CapAdd: []string{"NET_BIND_SERVICE"},
		Publish: []PublishedPort{{Host: 2222, Container: 22, Proto: "tcp"}}, HealthPath: "/up"}
	a := App{Name: "site", Repo: "-", Branch: "main", Port: 3100, Replicas: 2, Runtime: RuntimeDocker, Docker: spec}
	if err := s.Create(a); err != nil {
		t.Fatal(err)
	}
	got, _ := s.Get("site")
	if !got.IsDocker() || !reflect.DeepEqual(got.Docker, spec) {
		t.Fatalf("Create/Get: %+v", got)
	}
	if got.Slots() != 4 { // blue/green: two blocks of stride 2
		t.Errorf("slots = %d", got.Slots())
	}

	// UpdateConfig writes the spec but never the runtime, and never the live-state columns.
	if err := s.ActivateRelease("site", mustRelease(t, s, "site").ID, 2, 2, 2); err != nil {
		t.Fatal(err)
	}
	edit := got
	edit.Runtime = RuntimeSystemd
	edit.Docker.HealthPath = "/saude"
	edit.PortOff, edit.ActiveN, edit.ActiveRelease = 0, 0, 0
	if err := s.UpdateConfig(edit); err != nil {
		t.Fatal(err)
	}
	again, _ := s.Get("site")
	if !again.IsDocker() {
		t.Error("UpdateConfig não pode trocar o runtime")
	}
	if again.Docker.HealthPath != "/saude" {
		t.Errorf("o spec deveria ser salvo: %+v", again.Docker)
	}
	if again.PortOff != 2 || again.ActiveN != 2 || again.ActiveRelease == 0 {
		t.Errorf("UpdateConfig não pode mexer no estado vivo: %+v", again)
	}

	// A systemd app stores no spec at all.
	sys := App{Name: "plain", Repo: "https://github.com/o/r", Branch: "main", StartCmd: "x", Port: 3200}
	if err := s.Create(sys); err != nil {
		t.Fatal(err)
	}
	var col string
	if err := s.db.QueryRow(`SELECT docker FROM apps WHERE name = 'plain'`).Scan(&col); err != nil || col != "" {
		t.Errorf("coluna docker de um app systemd = %q (%v)", col, err)
	}
}

func TestDamagedDockerJSONIsIgnored(t *testing.T) {
	s, _ := newTestStore(t)
	if err := s.Create(App{Name: "site", Repo: "-", Branch: "main", Port: 3100, Runtime: RuntimeDocker}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE apps SET docker = '{nao e json' WHERE name = 'site'`); err != nil {
		t.Fatal(err)
	}
	a, ok := s.Get("site")
	if !ok || !reflect.DeepEqual(a.Docker, DockerSpec{}) {
		t.Errorf("valor danificado deveria virar spec vazio: %+v ok=%v", a.Docker, ok)
	}
}

func TestDockerSpecHelpers(t *testing.T) {
	for _, c := range []struct {
		spec  DockerSpec
		repo  bool
		green bool
	}{
		{DockerSpec{Source: "dockerfile"}, true, true},
		{DockerSpec{Source: "dockerfile", DockerfileInline: "FROM scratch"}, false, true},
		{DockerSpec{Source: "auto"}, true, true},
		{DockerSpec{Source: "image", Image: "x"}, false, true},
		{DockerSpec{Source: "compose"}, true, true},
		{DockerSpec{Source: "compose", ComposeInline: "services: {}"}, false, true},
		{DockerSpec{Source: "image", Strategy: "recreate"}, false, false},
		{DockerSpec{Source: "image", Strategy: "bluegreen"}, false, true},
	} {
		if c.spec.NeedsRepo() != c.repo || c.spec.IsBlueGreen() != c.green {
			t.Errorf("%+v: NeedsRepo=%v IsBlueGreen=%v", c.spec, c.spec.NeedsRepo(), c.spec.IsBlueGreen())
		}
	}
}

func TestPortMath(t *testing.T) {
	docker := func(a App) App { a.Runtime = RuntimeDocker; return a }
	cases := []struct {
		name                        string
		app                         App
		color, stride, slots, port0 int
		last                        int
		ranges                      [][2]int
		overlapsLo, overlapsHi      int
		overlaps                    bool
	}{
		{name: "systemd, 1 réplica", app: App{Port: 3000, Replicas: 1}, color: 1, stride: 1, slots: 1, port0: 3000, last: 3000,
			ranges: [][2]int{{3000, 3000}}},
		{name: "systemd, 0 réplicas = 1", app: App{Port: 3000}, color: 1, stride: 1, slots: 1, port0: 3000, last: 3000,
			ranges: [][2]int{{3000, 3000}}},
		{name: "systemd, 3 réplicas", app: App{Port: 3000, Replicas: 3}, color: 3, stride: 3, slots: 3, port0: 3000, last: 3002,
			ranges: [][2]int{{3000, 3002}}},
		{name: "systemd, autoscale máx 4", app: App{Port: 3000, Replicas: 1, AutoScale: AutoScale{Enabled: true, Min: 1, Max: 4}}, color: 4, stride: 4, slots: 4, port0: 3000, last: 3000,
			ranges: [][2]int{{3000, 3003}}},
		{name: "systemd ignora PortOff do banco", app: App{Port: 3000, Replicas: 2, PortOff: 0}, color: 2, stride: 2, slots: 2, port0: 3000, last: 3001,
			ranges: [][2]int{{3000, 3001}}},
		{name: "docker bluegreen, 1 réplica", app: docker(App{Port: 3000, Replicas: 1}), color: 1, stride: 1, slots: 2, port0: 3000, last: 3000,
			ranges: [][2]int{{3000, 3001}}},
		{name: "docker bluegreen, 3 réplicas", app: docker(App{Port: 3000, Replicas: 3}), color: 3, stride: 3, slots: 6, port0: 3000, last: 3002,
			ranges: [][2]int{{3000, 3005}}},
		{name: "docker recreate, 3 réplicas", app: docker(App{Port: 3000, Replicas: 3, Docker: DockerSpec{Strategy: "recreate"}}), color: 3, stride: 3, slots: 3, port0: 3000, last: 3002,
			ranges: [][2]int{{3000, 3002}}},
		{name: "docker usa o stride fixo, não as réplicas", app: docker(App{Port: 3000, Replicas: 1, Docker: DockerSpec{Stride: 4}}), color: 1, stride: 4, slots: 8, port0: 3000, last: 3000,
			ranges: [][2]int{{3000, 3007}}},
		{name: "docker com bloco vivo na segunda cor", app: docker(App{Port: 3000, Replicas: 2, PortOff: 2, ActiveN: 2, Docker: DockerSpec{Stride: 2}}), color: 2, stride: 2, slots: 4, port0: 3002, last: 3003,
			ranges: [][2]int{{3000, 3003}}},
		{name: "bloco vivo fora da reserva (estratégia mudou para recreate)", app: docker(App{Port: 3000, Replicas: 2, PortOff: 2, ActiveN: 2, Docker: DockerSpec{Stride: 2, Strategy: "recreate"}}), color: 2, stride: 2, slots: 2, port0: 3002, last: 3003,
			ranges: [][2]int{{3000, 3001}, {3002, 3003}}, overlapsLo: 3003, overlapsHi: 3010, overlaps: true},
		{name: "bloco vivo maior que a reserva (réplicas aumentaram)", app: docker(App{Port: 3000, Replicas: 4, PortOff: 0, ActiveN: 5, Docker: DockerSpec{Stride: 2, Strategy: "recreate"}}), color: 4, stride: 2, slots: 2, port0: 3000, last: 3004,
			ranges: [][2]int{{3000, 3001}, {3000, 3004}}, overlapsLo: 3004, overlapsHi: 3004, overlaps: true},
		{name: "sem porta, sem reserva", app: docker(App{Replicas: 2}), color: 2, stride: 2, slots: 4, port0: 0 + 0, last: 1,
			ranges: nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			a := c.app
			if got := a.ColorSlots(); got != c.color {
				t.Errorf("ColorSlots = %d, quero %d", got, c.color)
			}
			if got := a.Stride(); got != c.stride {
				t.Errorf("Stride = %d, quero %d", got, c.stride)
			}
			if got := a.Slots(); got != c.slots {
				t.Errorf("Slots = %d, quero %d", got, c.slots)
			}
			if a.Port > 0 {
				if got := a.InstancePort(0); got != c.port0 {
					t.Errorf("InstancePort(0) = %d, quero %d", got, c.port0)
				}
			}
			if got := a.LastPort(); got != c.last {
				t.Errorf("LastPort = %d, quero %d", got, c.last)
			}
			if got := a.ReservedRanges(); !reflect.DeepEqual(got, c.ranges) {
				t.Errorf("ReservedRanges = %v, quero %v", got, c.ranges)
			}
			if c.overlaps != (c.overlapsHi != 0) {
				t.Fatal("caso mal escrito")
			}
			if c.overlaps && !a.Overlaps(c.overlapsLo, c.overlapsHi) {
				t.Errorf("Overlaps(%d,%d) deveria ser verdadeiro", c.overlapsLo, c.overlapsHi)
			}
		})
	}
	// Adjacent ranges do not overlap.
	a := App{Port: 3000, Replicas: 2}
	if a.Overlaps(3002, 3005) || !a.Overlaps(3001, 3005) || !a.CoversPort(3000) || a.CoversPort(2999) {
		t.Error("Overlaps/CoversPort erram nas bordas")
	}
}

// UsedPorts counts a live block that sticks out of the reservation until a deploy moves it.
func TestUsedPortsKeepsOldLiveBlock(t *testing.T) {
	s, _ := newTestStore(t)
	a := App{Name: "site", Repo: "-", Branch: "main", Port: 3100, Replicas: 2, Runtime: RuntimeDocker, Docker: DockerSpec{Stride: 2}}
	if err := s.Create(a); err != nil {
		t.Fatal(err)
	}
	rel := mustRelease(t, s, "site")
	if err := s.ActivateRelease("site", rel.ID, 2, 2, 2); err != nil {
		t.Fatal(err)
	}
	used := s.UsedPorts()
	for p := 3100; p <= 3103; p++ {
		if !used[p] {
			t.Errorf("porta %d (duas cores de 2) deve estar reservada", p)
		}
	}
	if used[3104] {
		t.Error("3104 não é do app")
	}
	// The strategy becomes recreate: the reservation shrinks to [3100,3101] but the containers
	// still listen on 3102-3103, which must stay reserved.
	cur, _ := s.Get("site")
	cur.Docker.Strategy = "recreate"
	if err := s.UpdateConfig(cur); err != nil {
		t.Fatal(err)
	}
	used = s.UsedPorts()
	for p := 3100; p <= 3103; p++ {
		if !used[p] {
			t.Errorf("depois de recreate, a porta %d ainda está em uso pelo bloco vivo", p)
		}
	}
}

func mustRelease(t *testing.T, s *Store, app string) Release {
	t.Helper()
	s.UseKey(testBox(t))
	r, err := s.BeginRelease(app, "teste", "abc123", "mensagem", ReleaseSnapshot{Env: "A=1"})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.FinishRelease(r.ID, ReleaseRetired, "brpanel/"+app+":r"+fmt.Sprint(r.Seq), "sha256:img", ""); err != nil {
		t.Fatal(err)
	}
	r, _ = s.GetRelease(app, r.Seq)
	return r
}

func TestReleaseLifecycle(t *testing.T) {
	s, dir := newTestStore(t)
	s.UseKey(testBox(t))
	if err := s.Create(App{Name: "site", Repo: "-", Branch: "main", Port: 3100, Runtime: RuntimeDocker}); err != nil {
		t.Fatal(err)
	}
	snap := ReleaseSnapshot{Env: "SEGREDO=valor-super-secreto\nB=2", Spec: DockerSpec{Source: "image", Image: "x"}, StartCmd: "run", MemoryMB: 256, CPUPercent: 50, ContainerPort: 8080, ComposeModel: "compose/model-1.json"}
	r1, err := s.BeginRelease("site", "manual", "c1", "primeira", snap)
	if err != nil {
		t.Fatal(err)
	}
	if r1.Seq != 1 || r1.Status != ReleaseBuilding || r1.Finished != (time.Time{}) || r1.Snapshot.Env != snap.Env || !reflect.DeepEqual(r1.Snapshot.Spec, snap.Spec) {
		t.Fatalf("r1 = %+v", r1)
	}
	// The env is sealed in the file, readable only through the key.
	raw, _ := os.ReadFile(filepath.Join(dir, "t.db"))
	wal, _ := os.ReadFile(filepath.Join(dir, "t.db-wal"))
	if bytes.Contains(raw, []byte("valor-super-secreto")) || bytes.Contains(wal, []byte("valor-super-secreto")) {
		t.Error("o env da release foi gravado em texto puro")
	}
	var col string
	if err := s.db.QueryRow(`SELECT snapshot FROM releases WHERE id = ?`, r1.ID).Scan(&col); err != nil || strings.Contains(col, "valor-super-secreto") || !strings.Contains(col, secretbox.Prefix) {
		t.Errorf("snapshot na coluna: %q (%v)", col, err)
	}

	r2, _ := s.BeginRelease("site", "push", "c2", "segunda", ReleaseSnapshot{})
	r3, _ := s.BeginRelease("site", "push", "c3", "terceira", ReleaseSnapshot{})
	if r2.Seq != 2 || r3.Seq != 3 {
		t.Errorf("seq: %d %d", r2.Seq, r3.Seq)
	}
	other, _ := s.BeginRelease("outro", "x", "", "", ReleaseSnapshot{})
	if other.Seq != 1 {
		t.Errorf("a sequência é por app, veio %d", other.Seq)
	}

	// A building or failed release cannot be activated; another app's release neither.
	if err := s.ActivateRelease("site", r1.ID, 0, 1, 1); err == nil {
		t.Error("release ainda em build não pode ser ativada")
	}
	if err := s.FinishRelease(r2.ID, ReleaseFailed, "", "", "build quebrou"); err != nil {
		t.Fatal(err)
	}
	if err := s.ActivateRelease("site", r2.ID, 0, 1, 1); err == nil {
		t.Error("release com falha não pode ser ativada")
	}
	if err := s.ActivateRelease("site", other.ID, 0, 1, 1); err == nil {
		t.Error("release de outro app não pode ser ativada")
	}
	if got, _ := s.GetRelease("site", 2); got.Error != "build quebrou" || got.Finished.IsZero() {
		t.Errorf("release com falha: %+v", got)
	}

	// Activate 1, then 3: the first becomes retired, the app's live columns follow.
	if err := s.FinishRelease(r1.ID, ReleaseRetired, "brpanel/site:r1", "sha256:a", ""); err != nil {
		t.Fatal(err)
	}
	if err := s.FinishRelease(r3.ID, ReleaseRetired, "brpanel/site:r3", "sha256:c", ""); err != nil {
		t.Fatal(err)
	}
	if err := s.ActivateRelease("site", r1.ID, 0, 2, 2); err != nil {
		t.Fatal(err)
	}
	if act, ok := s.ActiveRelease("site"); !ok || act.Seq != 1 || act.PortOff != 0 || act.Stride != 2 || act.Instances != 2 {
		t.Errorf("ativa = %+v", act)
	}
	if err := s.ActivateRelease("site", r3.ID, 2, 2, 3); err != nil {
		t.Fatal(err)
	}
	act, _ := s.ActiveRelease("site")
	if act.Seq != 3 || act.PortOff != 2 || act.Instances != 3 {
		t.Errorf("ativa = %+v", act)
	}
	if old, _ := s.GetRelease("site", 1); old.Status != ReleaseRetired {
		t.Errorf("a anterior deveria estar aposentada: %s", old.Status)
	}
	app, _ := s.Get("site")
	if app.ActiveRelease != r3.ID || app.PortOff != 2 || app.ActiveN != 3 {
		t.Errorf("colunas vivas do app: %+v", app)
	}
	if list := s.ListReleases("site", 2); len(list) != 2 || list[0].Seq != 3 || list[1].Seq != 2 {
		t.Errorf("ListReleases newest first, limit 2: %+v", list)
	}
	if _, ok := s.GetRelease("site", 99); ok {
		t.Error("release inexistente")
	}

	// Deleting the app deletes its releases (and only its).
	if err := s.Delete("site"); err != nil {
		t.Fatal(err)
	}
	if len(s.ListReleases("site", 0)) != 0 || len(s.ListReleases("outro", 0)) != 1 {
		t.Error("Delete apaga as releases do app e só elas")
	}
}

// A first release whose activation failed after ActivateRelease must not stay "in service".
func TestRetractRelease(t *testing.T) {
	s, _ := newTestStore(t)
	s.UseKey(testBox(t))
	if err := s.Create(App{Name: "site", Repo: "-", Branch: "main", Port: 3100, Runtime: RuntimeDocker}); err != nil {
		t.Fatal(err)
	}
	r, _ := s.BeginRelease("site", "manual", "", "", ReleaseSnapshot{})
	if err := s.FinishRelease(r.ID, ReleaseRetired, "brpanel/site:r1", "sha256:x", ""); err != nil {
		t.Fatal(err)
	}
	if err := s.ActivateRelease("site", r.ID, 0, 1, 2); err != nil {
		t.Fatal(err)
	}
	if err := s.RetractRelease("site", r.ID, "nginx falhou"); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.ActiveRelease("site"); ok {
		t.Error("a release continua no ar")
	}
	a, _ := s.Get("site")
	if a.ActiveRelease != 0 || a.ActiveN != 0 || a.PortOff != 0 {
		t.Errorf("estado vivo não foi limpo: %+v", a)
	}
	got, _ := s.GetRelease("site", r.Seq)
	if got.Status != ReleaseFailed || got.Error != "nginx falhou" {
		t.Errorf("release = %+v", got)
	}
}

func TestPruneReleasesAndImageRefs(t *testing.T) {
	s, _ := newTestStore(t)
	s.UseKey(testBox(t))
	if err := s.Create(App{Name: "site", Repo: "-", Branch: "main", Port: 3100, Runtime: RuntimeDocker}); err != nil {
		t.Fatal(err)
	}
	var ids []int64
	for i := 1; i <= 6; i++ {
		r, err := s.BeginRelease("site", "t", "", "", ReleaseSnapshot{})
		if err != nil {
			t.Fatal(err)
		}
		tag := fmt.Sprintf("brpanel/site:r%d", i)
		if err := s.FinishRelease(r.ID, ReleaseRetired, tag, "sha256:"+tag, ""); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, r.ID)
	}
	// r1 is the active one (the oldest), r2 failed, r6 is a rollback release reusing r2's... no: r1's tag.
	if err := s.ActivateRelease("site", ids[0], 0, 1, 1); err != nil {
		t.Fatal(err)
	}
	if err := s.FinishRelease(ids[1], ReleaseFailed, "brpanel/site:r2", "", "falhou"); err != nil {
		t.Fatal(err)
	}
	if err := s.FinishRelease(ids[5], ReleaseRetired, "brpanel/site:r1", "sha256:brpanel/site:r1", ""); err != nil { // reuses r1's tag
		t.Fatal(err)
	}
	pruned := s.PruneReleases("site", 2) // window = r6, r5; r1 stays because it is active
	var seqs []int
	for _, p := range pruned {
		seqs = append(seqs, p.Seq)
	}
	if !reflect.DeepEqual(seqs, []int{4, 3, 2}) {
		t.Fatalf("podadas = %v, quero [4 3 2]", seqs)
	}
	if pruned[0].Image != "brpanel/site:r4" {
		t.Errorf("a release podada devolve a imagem que tinha: %q", pruned[0].Image)
	}
	if got, _ := s.GetRelease("site", 3); got.Status != ReleasePruned || got.Image != "" || got.ImageID != "" {
		t.Errorf("linha podada: %+v", got)
	}
	if got, _ := s.GetRelease("site", 1); got.Status != ReleaseActive {
		t.Errorf("a ativa nunca é podada: %s", got.Status)
	}
	if again := s.PruneReleases("site", 2); len(again) != 0 {
		t.Errorf("podar de novo não devolve nada: %v", again)
	}
	if s.ImageReferenced("brpanel/site:r4") {
		t.Error("r4 foi podada: a tag não é mais referenciada")
	}
	if !s.ImageReferenced("brpanel/site:r1") { // used by r1 (active) and r6 (rollback release)
		t.Error("r1 é usada pela ativa e pela de rollback")
	}
	if s.ImageReferenced("") || s.ImageReferenced("brpanel/site:r2") {
		t.Error("r2 está podada; vazio nunca é referência")
	}
}

// Failed deploys do not take places of the rollback window: after a run of failures and one
// success, the previous good version is still there to go back to.
func TestPruneReleasesFailuresDoNotPushOutGoodVersions(t *testing.T) {
	s, _ := newTestStore(t)
	s.UseKey(testBox(t))
	if err := s.Create(App{Name: "site", Repo: "-", Branch: "main", Port: 3100, Runtime: RuntimeDocker}); err != nil {
		t.Fatal(err)
	}
	status := []string{ReleaseRetired, ReleaseRetired, ReleaseRetired, ReleaseFailed, ReleaseFailed, ReleaseFailed, ReleaseRetired}
	var ids []int64
	for i, st := range status {
		r, err := s.BeginRelease("site", "t", "", "", ReleaseSnapshot{})
		if err != nil {
			t.Fatal(err)
		}
		if err := s.FinishRelease(r.ID, st, fmt.Sprintf("brpanel/site:r%d", i+1), "", ""); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, r.ID)
	}
	if err := s.ActivateRelease("site", ids[6], 0, 1, 1); err != nil { // v7 is the new one in service
		t.Fatal(err)
	}
	var seqs []int
	for _, p := range s.PruneReleases("site", 3) {
		seqs = append(seqs, p.Seq)
	}
	// window: v7 (active), v3, v2; v6 and v5 are recent failures (history); v4 and v1 go.
	if !reflect.DeepEqual(seqs, []int{4, 1}) {
		t.Fatalf("podadas = %v, quero [4 1]", seqs)
	}
	if got, _ := s.GetRelease("site", 3); got.Status != ReleaseRetired {
		t.Errorf("a última versão boa antes das falhas foi podada: %s", got.Status)
	}
}

func TestPruneKeepsOnlyRecentRowsOfHistory(t *testing.T) {
	s, _ := newTestStore(t)
	s.UseKey(testBox(t))
	for i := 1; i <= maxReleaseRows+10; i++ {
		r, err := s.BeginRelease("site", "t", "", "", ReleaseSnapshot{})
		if err != nil {
			t.Fatal(err)
		}
		_ = s.FinishRelease(r.ID, ReleaseRetired, "", "", "")
	}
	s.PruneReleases("site", 3)
	if n := len(s.ListReleases("site", 0)); n != maxReleaseRows {
		t.Errorf("linhas = %d, quero %d", n, maxReleaseRows)
	}
}

func TestSweepBuildingMarksInterruptedBuildsAtOpen(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "t.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	s.UseKey(testBox(t))
	building, _ := s.BeginRelease("site", "t", "", "", ReleaseSnapshot{})
	done, _ := s.BeginRelease("site", "t", "", "", ReleaseSnapshot{})
	_ = s.FinishRelease(done.ID, ReleaseRetired, "i", "id", "")
	s.Close()

	s, err = Open(path) // the panel restarted
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	s.UseKey(testBox(t))
	if got, _ := s.GetRelease("site", building.Seq); got.Status != ReleaseFailed || got.Error == "" || got.Finished.IsZero() {
		t.Errorf("build interrompido: %+v", got)
	}
	if got, _ := s.GetRelease("site", done.Seq); got.Status != ReleaseRetired {
		t.Errorf("uma release pronta não muda: %+v", got)
	}
}

func TestBeginReleaseWithoutKeyRefusesSecretsButAllowsEmptyEnv(t *testing.T) {
	s, _ := newTestStore(t)
	if _, err := s.BeginRelease("site", "t", "", "", ReleaseSnapshot{Env: "A=1"}); err != ErrNoKey {
		t.Errorf("com env e sem chave deveria dar ErrNoKey, veio %v", err)
	}
	if _, err := s.BeginRelease("site", "t", "", "", ReleaseSnapshot{}); err != nil {
		t.Errorf("sem segredo não precisa de chave: %v", err)
	}
}

func TestRegistries(t *testing.T) {
	s, dir := newTestStore(t)
	g := Registry{Name: "ghcr", Server: "ghcr.io", Username: "ana", Password: "ghp_senha-muito-secreta"}
	if err := s.AddRegistry(g); err != ErrNoKey {
		t.Fatalf("sem chave deveria recusar, veio %v", err)
	}
	if len(s.ListRegistries()) != 0 {
		t.Error("nada pode ter sido gravado sem a chave")
	}
	box := testBox(t)
	s.UseKey(box)
	if err := s.AddRegistry(g); err != nil {
		t.Fatal(err)
	}
	if err := s.AddRegistry(g); err != ErrExists {
		t.Errorf("nome repetido: %v", err)
	}
	got, ok := s.GetRegistry("ghcr")
	if !ok || got.Password != g.Password || got.Server != "ghcr.io" || got.Username != "ana" || got.Created.IsZero() {
		t.Fatalf("GetRegistry: %+v ok=%v", got, ok)
	}
	if list := s.ListRegistries(); len(list) != 1 || list[0].Password != g.Password {
		t.Errorf("ListRegistries: %+v", list)
	}
	// The password is not in the database file (including the write-ahead log).
	if _, err := s.db.Exec(`PRAGMA wal_checkpoint(FULL)`); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"t.db", "t.db-wal"} {
		raw, _ := os.ReadFile(filepath.Join(dir, f))
		if bytes.Contains(raw, []byte(g.Password)) {
			t.Errorf("a senha está em texto puro em %s", f)
		}
	}
	var col string
	if err := s.db.QueryRow(`SELECT password FROM registries`).Scan(&col); err != nil || !strings.HasPrefix(col, secretbox.Prefix) {
		t.Errorf("coluna = %q (%v)", col, err)
	}

	// Another key (the key file was replaced): the registry is listed, the password reads empty.
	s.UseKey(testBox(t))
	if got, ok := s.GetRegistry("ghcr"); !ok || got.Password != "" {
		t.Errorf("com a chave errada a senha deve vir vazia: %+v", got)
	}
	s.UseKey(box)
	if err := s.DeleteRegistry("ghcr"); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.GetRegistry("ghcr"); ok {
		t.Error("registro apagado")
	}
}

func TestAddEventTAndSubscribe(t *testing.T) {
	s, _ := newTestStore(t)
	var mu sync.Mutex
	var got []Event
	done := make(chan struct{})
	s.Subscribe(func(e Event) {
		if e.Message == "boom" {
			panic("assinante com defeito") // must not stop the following events
		}
		mu.Lock()
		got = append(got, e)
		n := len(got)
		mu.Unlock()
		if n == 3 {
			close(done)
		}
	})
	s.AddEvent("deploy", "web", "um")
	s.AddEventT(TopicDeployFail, "error", "deploy", "web", "boom")
	s.AddEventT(TopicDeployOK, "info", "deploy", "web", "dois")
	s.AddEventT(TopicBackupFail, "error", "backup", "pg", "três")
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatalf("assinante recebeu só %d eventos", len(got))
	}
	mu.Lock()
	defer mu.Unlock()
	if got[0].Message != "um" || got[0].Topic != "" || got[1].Topic != TopicDeployOK || got[1].Level != "info" || got[2].Topic != TopicBackupFail {
		t.Errorf("ordem/campos: %+v", got)
	}
	// The feed keeps topic and level.
	ev := s.Events(10)
	if len(ev) != 4 || ev[0].Topic != TopicBackupFail || ev[3].Topic != "" {
		t.Errorf("Events: %+v", ev)
	}
}

// A subscriber that never returns must not block the caller of AddEventT.
func TestSlowSubscriberDoesNotBlockEvents(t *testing.T) {
	s, _ := newTestStore(t)
	block := make(chan struct{})
	t.Cleanup(func() { close(block) })
	s.Subscribe(func(Event) { <-block })
	start := time.Now()
	for i := 0; i < subQueue+50; i++ {
		s.AddEventT(TopicCrash, "warn", "app", "web", "x")
	}
	if time.Since(start) > 10*time.Second {
		t.Errorf("AddEventT ficou preso no assinante lento: %v", time.Since(start))
	}
}

func TestEventsAfterCloseDoNotPanic(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	s.Subscribe(func(Event) {})
	s.Close()
	s.AddEvent("app", "x", "depois de fechar") // the insert fails quietly; no send on a closed channel
	s.Subscribe(func(Event) {})
}
