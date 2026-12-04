package server

import (
	"context"
	"encoding/json"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/viniciusdev772/br_panel/internal/agent"
	"github.com/viniciusdev772/br_panel/internal/cluster"
	"github.com/viniciusdev772/br_panel/internal/node"
	"github.com/viniciusdev772/br_panel/internal/store"
)

const adoptHash = "$2a$10$abcdefghijklmnopqrstuuCQmsqTI6oU5JQFVQLzNuR3KQhYlHZ3S"

func rawOf(t *testing.T, v any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// fullBundle is what an old panel with one of everything sends.
func fullBundle(t *testing.T, unitDir string) cluster.AdoptBundle {
	spec := store.DockerSpec{Source: "image", Image: "nginx:alpine", Registry: "meureg", ContainerPort: 80, Stride: 2}
	web := store.Web{Domains: []store.WebDomain{{Name: "www.loja.example.com", To: "loja.example.com", Permanent: true}},
		Users: []store.WebUser{{Name: "ana", Hash: adoptHash}}, Maintenance: true, MaintTitle: "Voltamos já", MaintText: "Em manutenção"}
	snap := func(env string) json.RawMessage {
		return rawOf(t, store.ReleaseSnapshot{Env: env, Spec: spec, ContainerPort: 80})
	}
	return cluster.AdoptBundle{
		DataDir: "/var/lib/brpanel", UnitDir: unitDir,
		Apps: []cluster.AdoptApp{
			{Name: "loja", Repo: "https://github.com/o/loja.git", Branch: "main", StartCmd: "node s.js", Port: 3001, Domain: "loja.example.com", Env: "CHAVE=valor", Replicas: 2,
				Web: rawOf(t, web), VolumeBkp: "daily", BackupTgt: "nuvem", DeployTok: strings.Repeat("ab", 32),
				AutoScale: rawOf(t, store.AutoScale{Enabled: true, Min: 1, Max: 4, TargetCPU: 60}),
				Mounts: []cluster.AdoptMount{{Name: "dados", Kind: "volume", Target: "data"}, {Name: "conf", Kind: "file", Target: "conf/a.ini", Content: "a=1\n"},
					{Name: "logs", Kind: "bind", Source: "/srv/logs", Target: "logs"}},
				Jobs: []cluster.AdoptJob{{Name: "limpa", Schedule: "0 3 * * *", Command: "node limpa.js", Enabled: true, Timeout: 120}}},
			{Name: "kuma", Repo: "template:uptime-kuma", Branch: "main", StartCmd: "node s.js", Port: 3005, Domain: "status.example.com"},
			{Name: "dk", Branch: "main", Port: 3010, Runtime: "docker", Docker: rawOf(t, spec), PortOff: 2, ActiveN: 1, Env: "TOKEN=tk",
				Mounts: []cluster.AdoptMount{{Name: "html", Kind: "volume", Target: "/usr/share/nginx/html"}, {Name: "b", Kind: "bind", Source: "/srv/b", Target: "/b"}},
				Releases: []cluster.AdoptRelease{
					{Seq: 1, Created: 1700000000, Finished: 1700000100, Image: "brpanel/dk:r1", ImageID: "sha256:aa", Status: "retired", PortOff: 0, Stride: 2, Instances: 1, Snapshot: snap("TOKEN=a")},
					{Seq: 2, Created: 1700001000, Finished: 1700001100, Image: "brpanel/dk:r2", ImageID: "sha256:bb", Status: "active", PortOff: 2, Stride: 2, Instances: 1, Active: true, Snapshot: snap("TOKEN=b")}}},
		},
		Databases: []cluster.AdoptDatabase{
			{Name: "pg", Kind: "postgres", Port: 5433, Username: "app", Password: "senha-do-banco", DBName: "app", BackupSchedule: "daily", BackupTarget: "nuvem"},
			{Name: "cache", Kind: "redis", Port: 6380, Username: "", Password: "senha-redis", Runtime: "docker", Image: "redis:7-alpine"}},
		Registries: []cluster.AdoptRegistry{{Name: "meureg", Server: "registry.example.com", Username: "u", Password: "p-secreta"}},
		Targets:    []cluster.AdoptTarget{{Name: "nuvem", Endpoint: "https://s3.example.com", Region: "us-east-1", Bucket: "bucket-exemplo", AccessKey: "AK", SecretKey: "SK-secreta"}},
	}
}

func adoptPanel(t *testing.T) (*Server, string, string, string, context.Context) {
	s, h := newTestServer(t)
	c := setup(t, s, h, nil)
	csrf := sessionOf(t, h, c).CSRF
	set := s.settings()
	set.ClusterPort = strconv.Itoa(freePort(t))
	set.PublicIP = "127.0.0.1"
	set.UnitDir = t.TempDir()
	if err := s.applySettings(set); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	s.runCtx = ctx
	w := doJSON(h, "POST", "/servers/invite", url.Values{"name": {"velho"}}, csrf, c)
	var inv inviteResult
	if err := json.Unmarshal(w.Body.Bytes(), &inv); err != nil || !inv.OK {
		t.Fatalf("convite: %d %s", w.Code, w.Body.String())
	}
	m := regexp.MustCompile(`--pinnedpubkey '([^']+)' https://([^/]+)/agent/install.sh \| sudo sh -s -- (brj_[0-9a-f]{64})$`).FindStringSubmatch(inv.Command)
	return s, m[2], m[1], m[3], ctx
}

func TestAdoptEverything(t *testing.T) {
	s, addr, pin, token, ctx := adoptPanel(t)
	unit := s.settings().UnitDir
	hello := node.Hello{OS: "linux", Arch: "amd64"}
	b := fullBundle(t, unit)

	// The preflight judges the bundle and reveals the folders, without spending the invitation or
	// recording anything.
	plan, err := agent.AdoptCheck(ctx, addr, pin, token, hello, b)
	if err != nil || plan.Name != "velho" || len(plan.Roots) < 2 || plan.Roots[0] != s.cfg.DataDir || plan.Roots[1] != unit {
		t.Fatalf("preflight: %+v %v", plan, err)
	}
	if _, found := s.store.Get("loja"); found || len(s.store.ListNodes()) != 0 || len(s.store.PendingInvites()) != 1 {
		t.Fatal("o preflight não pode deixar rastro nem gastar o convite")
	}

	if _, err := agent.AdoptAll(ctx, t.TempDir(), addr, pin, token, hello, b); err != nil {
		t.Fatal(err)
	}
	if len(s.store.PendingInvites()) != 0 {
		t.Error("o convite deveria ter sido gasto")
	}

	loja, ok := s.store.Get("loja")
	if !ok || loja.Node != "velho" || loja.Status != store.StatusDeployed || loja.Env != "CHAVE=valor" || loja.Replicas != 2 {
		t.Fatalf("loja: %+v", loja)
	}
	if !loja.Web.HasDomain("www.loja.example.com") || !loja.Web.HasUser("ana") || !loja.Web.Maintenance || loja.Web.MaintTitle != "Voltamos já" || loja.Web.Users[0].Hash != adoptHash {
		t.Errorf("web: %+v", loja.Web)
	}
	if !loja.AutoScale.Enabled || loja.AutoScale.Max != 4 {
		t.Errorf("autoscale: %+v", loja.AutoScale)
	}
	if got := s.store.ListMounts("loja"); len(got) != 3 || got[1].Content != "a=1\n" || got[2].Source != "/srv/logs" {
		t.Errorf("pastas: %+v", got)
	}
	if got := s.store.ListJobs("loja"); len(got) != 1 || got[0].Command != "node limpa.js" || got[0].Timeout != 120 {
		t.Errorf("tarefas: %+v", got)
	}
	if s.store.VolumeBackup("loja") != "daily" || s.store.AppBackupTarget("loja") != "nuvem" || s.store.DeployTokenHash("loja") != strings.Repeat("ab", 32) {
		t.Error("agendamento de backup, destino ou segredo de publicação perdidos")
	}
	if d, own := s.store.DomainOwner("www.loja.example.com"); !own || d != "loja" {
		t.Errorf("domínio extra: %q %v", d, own)
	}
	if k, _ := s.store.Get("kuma"); k.Repo != "template:uptime-kuma" || k.Node != "velho" {
		t.Errorf("modelo: %+v", k)
	}
	dk, _ := s.store.Get("dk")
	if !dk.IsDocker() || dk.Docker.Image != "nginx:alpine" || dk.PortOff != 2 || dk.ActiveN != 1 || dk.Node != "velho" || dk.Status != store.StatusDeployed {
		t.Fatalf("docker: %+v", dk)
	}
	rels := s.store.ListReleases("dk", 0)
	if len(rels) != 2 || rels[0].Seq != 2 || rels[0].Snapshot.Env != "TOKEN=b" || rels[1].Snapshot.Env != "TOKEN=a" {
		t.Fatalf("versões: %+v", rels)
	}
	if act, ok := s.store.ActiveRelease("dk"); !ok || act.Seq != 2 || dk.ActiveRelease != act.ID {
		t.Errorf("versão ativa: %+v %v (app aponta %d)", act, ok, dk.ActiveRelease)
	}
	pg, ok := s.store.GetDatabase("pg")
	if !ok || pg.Node != "velho" || pg.Status != store.DBReady || pg.Password != "senha-do-banco" || pg.BackupSchedule != "daily" || s.store.DatabaseBackupTarget("pg") != "nuvem" {
		t.Errorf("banco: %+v", pg)
	}
	if c, _ := s.store.GetDatabase("cache"); c.Runtime != "docker" || c.Image != "redis:7-alpine" || c.Node != "velho" {
		t.Errorf("banco docker: %+v", c)
	}
	if g, ok := s.store.GetRegistry("meureg"); !ok || g.Password != "p-secreta" {
		t.Errorf("registro: %+v", g)
	}
	if tg, ok := s.store.BackupTargetByName("nuvem"); !ok || tg.SecretKey != "SK-secreta" || tg.Broken {
		t.Errorf("destino: %+v", tg)
	}
	// Ports of the new server are accounted for (the app's block, the databases).
	used := s.store.UsedPortsOn("velho")
	if !used[3001] || !used[5433] || !used[6380] {
		t.Errorf("portas do servidor adotado: %v", used)
	}
}

func TestAdoptRefusesHostileAndConflicting(t *testing.T) {
	s, addr, pin, token, ctx := adoptPanel(t)
	unit := s.settings().UnitDir
	hello := node.Hello{OS: "linux", Arch: "amd64"}
	if err := s.store.Create(store.App{Name: "api", Repo: "https://github.com/o/r.git", Branch: "main", Port: 3001, Domain: "api.example.com"}); err != nil {
		t.Fatal(err)
	}
	if err := s.store.CreateDatabase(store.Database{Name: "banco-aqui", Kind: "postgres", Port: 5432, Username: "u", Password: "p"}); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name string
		mut  func(*cluster.AdoptBundle)
		want string
	}{
		{"nome de banco igual ao de app", func(b *cluster.AdoptBundle) { b.Databases[0].Name = "api" }, "api: já existe"},
		{"nome igual a banco daqui", func(b *cluster.AdoptBundle) { b.Apps[1].Name = "banco-aqui" }, "banco-aqui: já existe"},
		{"domínio extra de outra app", func(b *cluster.AdoptBundle) {
			b.Apps[0].Web = rawOf(t, store.Web{Domains: []store.WebDomain{{Name: "api.example.com"}}})
		}, "api.example.com já é da aplicação api"},
		{"hash de senha com injeção", func(b *cluster.AdoptBundle) {
			b.Apps[0].Web = rawOf(t, store.Web{Users: []store.WebUser{{Name: "ana", Hash: "x\nlocation / { }"}}})
		}, "não é um hash válido"},
		{"pasta fora do permitido", func(b *cluster.AdoptBundle) { b.Apps[0].Mounts[0].Target = "../../etc" }, "pasta \"dados\""},
		{"origem de bind protegida", func(b *cluster.AdoptBundle) { b.Apps[2].Mounts[1].Source = "/etc" }, "protegido"},
		{"comando de tarefa com byte nulo", func(b *cluster.AdoptBundle) { b.Apps[0].Jobs[0].Command = "a\x00b" }, "tarefa"},
		{"agenda inválida", func(b *cluster.AdoptBundle) { b.Apps[0].Jobs[0].Schedule = "* * *" }, "tarefa"},
		{"unit dir diferente", func(b *cluster.AdoptBundle) { b.UnitDir = "/outra/pasta" }, "pasta de serviços do systemd"},
		{"registro ausente", func(b *cluster.AdoptBundle) { b.Registries = nil }, "registro Docker meureg"},
		{"destino ausente", func(b *cluster.AdoptBundle) { b.Targets = nil }, "destino de backup nuvem"},
		{"imagem inválida", func(b *cluster.AdoptBundle) {
			b.Apps[2].Docker = rawOf(t, store.DockerSpec{Source: "image", Image: "x; rm -rf /"})
		}, "dk:"},
		{"banco com tipo inválido", func(b *cluster.AdoptBundle) { b.Databases[0].Kind = "oracle" }, "tipo de banco"},
		{"banco com nome SQL malicioso", func(b *cluster.AdoptBundle) { b.Databases[0].DBName = "a;drop" }, "pg:"},
		{"modelo desconhecido", func(b *cluster.AdoptBundle) { b.Apps[1].Repo = "template:nao-existe" }, "desconhecido"},
		{"versão em app systemd", func(b *cluster.AdoptBundle) {
			b.Apps[0].Releases = []cluster.AdoptRelease{{Seq: 1, Status: "active"}}
		}, "só apps Docker"},
		{"versão com imagem maliciosa", func(b *cluster.AdoptBundle) { b.Apps[2].Releases[0].Image = "a b;c" }, "versão 1"},
		{"segredo de publicação inválido", func(b *cluster.AdoptBundle) { b.Apps[0].DeployTok = "xyz" }, "segredo da URL"},
		// Fields the form never takes or validates per source: none is recorded unchecked.
		{"dispositivo do servidor", func(b *cluster.AdoptBundle) {
			b.Apps[2].Docker = rawOf(t, store.DockerSpec{Source: "image", Image: "nginx:alpine", Registry: "meureg", Devices: []string{"/dev/sda"}})
		}, "dispositivo"},
		{"Dockerfile fora do código", func(b *cluster.AdoptBundle) {
			b.Apps[2].Docker = rawOf(t, store.DockerSpec{Source: "image", Image: "nginx:alpine", Registry: "meureg", Dockerfile: "../../etc/shadow"})
		}, "Dockerfile"},
		{"target que vira opção", func(b *cluster.AdoptBundle) {
			b.Apps[2].Docker = rawOf(t, store.DockerSpec{Source: "image", Image: "nginx:alpine", Registry: "meureg", Target: "--output=/x"})
		}, "target"},
		{"pasta do certificado sobre o socket", func(b *cluster.AdoptBundle) {
			b.Apps[2].Docker = rawOf(t, store.DockerSpec{Source: "image", Image: "nginx:alpine", Registry: "meureg", TLSDir: "/var/run/docker.sock"})
		}, "pasta do certificado"},
		{"versão com dispositivo na fotografia", func(b *cluster.AdoptBundle) {
			b.Apps[2].Releases[0].Snapshot = rawOf(t, store.ReleaseSnapshot{Spec: store.DockerSpec{Source: "image", Devices: []string{"/dev/sda"}}})
		}, "versão 1"},
		{"versão com capacidade proibida na fotografia", func(b *cluster.AdoptBundle) {
			b.Apps[2].Releases[0].Snapshot = rawOf(t, store.ReleaseSnapshot{Spec: store.DockerSpec{Source: "image", CapAdd: []string{"SYS_ADMIN"}}})
		}, "versão 1"},
		{"destino de backup nos metadados da nuvem", func(b *cluster.AdoptBundle) { b.Targets[0].Endpoint = "http://169.254.169.254" }, "destino de backup nuvem"},
		{"destino de backup no próprio servidor", func(b *cluster.AdoptBundle) { b.Targets[0].Endpoint = "http://localhost:9000" }, "destino de backup nuvem"},
		{"destino de backup em loopback IPv6", func(b *cluster.AdoptBundle) { b.Targets[0].Endpoint = "http://[::1]:9000" }, "destino de backup nuvem"},
		{"tipo de projeto com quebra de linha", func(b *cluster.AdoptBundle) { b.Apps[0].Kind = "Node\nx" }, "tipo de projeto"},
		// A database name becomes a unit, a container and a folder under <data>.
		// A rollback runs the snapshot's whole spec: what the app's own spec may not carry, neither may it.
		{"versão com imagem reservada na fotografia", func(b *cluster.AdoptBundle) {
			b.Apps[2].Releases[0].Snapshot = rawOf(t, store.ReleaseSnapshot{Spec: store.DockerSpec{Source: "image", Image: "brpanel/outra:r1"}})
		}, "versão 1"},
		{"versão com porta publicada inválida na fotografia", func(b *cluster.AdoptBundle) {
			b.Apps[2].Releases[0].Snapshot = rawOf(t, store.ReleaseSnapshot{Spec: store.DockerSpec{Source: "image",
				Publish: []store.PublishedPort{{Host: 2222, Container: 22, HostIP: "10.0.0.5"}}}})
		}, "versão 1"},
		{"porta publicada em IPv6 de todas as interfaces", func(b *cluster.AdoptBundle) {
			b.Apps[2].Docker = rawOf(t, store.DockerSpec{Source: "image", Image: "nginx:alpine", Registry: "meureg", Strategy: "recreate",
				Publish: []store.PublishedPort{{Host: 2525, Container: 25, HostIP: "::"}}})
		}, "porta publicada"},
		{"porta publicada com protocolo desconhecido", func(b *cluster.AdoptBundle) {
			b.Apps[2].Docker = rawOf(t, store.DockerSpec{Source: "image", Image: "nginx:alpine", Registry: "meureg", Strategy: "recreate",
				Publish: []store.PublishedPort{{Host: 2525, Container: 25, Proto: "sctp"}}})
		}, "porta publicada"},
		{"versão com origem inválida na fotografia", func(b *cluster.AdoptBundle) {
			b.Apps[2].Releases[0].Snapshot = rawOf(t, store.ReleaseSnapshot{Spec: store.DockerSpec{Source: "x; sh"}})
		}, "versão 1"},
		{"versão com limite de memória negativo na fotografia", func(b *cluster.AdoptBundle) {
			b.Apps[2].Releases[0].Snapshot = rawOf(t, store.ReleaseSnapshot{Spec: store.DockerSpec{Source: "image"}, MemoryMB: -5})
		}, "versão 1"},
		{"banco com nome que sai da pasta", func(b *cluster.AdoptBundle) { b.Databases[0].Name = "../../etc" }, "nome inválido"},
		{"banco com nome de unit malicioso", func(b *cluster.AdoptBundle) { b.Databases[0].Name = "pg\nExecStart=/bin/sh" }, "nome inválido"},
	}
	for _, tc := range cases {
		b := fullBundle(t, unit)
		tc.mut(&b)
		_, err := agent.AdoptCheck(ctx, addr, pin, token, hello, b)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: esperava %q, veio %v", tc.name, tc.want, err)
		}
	}
	// None of that spent the invitation or left a trace.
	if _, found := s.store.Get("loja"); found || len(s.store.ListNodes()) != 0 || len(s.store.PendingInvites()) != 1 {
		t.Fatal("recusa não pode gastar o convite nem deixar rastro")
	}
	// The real request refuses the same way (409, the invitation stays valid).
	b := fullBundle(t, unit)
	b.Databases[0].Name = "api"
	if _, err := agent.AdoptAll(ctx, t.TempDir(), addr, pin, token, hello, b); err == nil || !strings.Contains(err.Error(), "Nada foi alterado") {
		t.Fatalf("adoção com conflito: %v", err)
	}
	if len(s.store.PendingInvites()) != 1 {
		t.Fatal("o convite foi gasto por uma adoção recusada")
	}
}

func TestAdoptIsAtomic(t *testing.T) {
	s, addr, pin, token, ctx := adoptPanel(t)
	b := fullBundle(t, s.settings().UnitDir)
	// Passes validation but fails in the transaction: two mounts with the same name.
	b.Apps[0].Mounts = append(b.Apps[0].Mounts, cluster.AdoptMount{Name: "dados", Kind: "volume", Target: "outra"})
	_, _ = agent.AdoptAll(ctx, t.TempDir(), addr, pin, token, node.Hello{OS: "linux", Arch: "amd64"}, b)
	for _, n := range []string{"loja", "kuma", "dk"} {
		if _, found := s.store.Get(n); found {
			t.Errorf("%s ficou registrada apesar da falha: adoção deveria ser tudo ou nada", n)
		}
	}
	if _, found := s.store.GetDatabase("pg"); found {
		t.Error("banco ficou registrado apesar da falha")
	}
	if _, ok := s.store.GetRegistry("meureg"); ok {
		t.Error("registro ficou registrado apesar da falha")
	}
}
