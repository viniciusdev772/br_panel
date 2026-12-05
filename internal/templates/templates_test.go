package templates

import (
	"github.com/viniciusdev772/br_panel/internal/validate"
	"strings"
	"testing"
)

// Every entry must be installable as an ordinary app: valid, single-line commands, unique ids.
func TestCatalogIsValid(t *testing.T) {
	seen := map[string]bool{}
	for _, tp := range All() {
		if err := Validate(tp); err != nil {
			t.Error(err)
		}
		if seen[tp.ID] {
			t.Errorf("id repetido: %s", tp.ID)
		}
		seen[tp.ID] = true
		for _, c := range []string{tp.Build, tp.Start} {
			if len(c) > 500 || strings.ContainsAny(c, "\r\n") {
				t.Errorf("%s: comando precisa de uma linha só e até 500 caracteres: %q", tp.ID, c)
			}
		}
		for _, m := range tp.Mounts {
			if m.Name == "" || m.Target == "" {
				t.Errorf("%s: montagem incompleta", tp.ID)
			}
		}
		// Whatever a start line reads from the storage must be declared.
		if strings.Contains(tp.Start, "$VOLUME_DATA") && len(tp.Mounts) == 0 {
			t.Errorf("%s usa $VOLUME_DATA sem montagem", tp.ID)
		}
	}
	if _, ok := Get("n8n"); !ok {
		t.Error("o n8n precisa estar no catálogo")
	}
}

func TestInstantiate(t *testing.T) {
	n8n, _ := Get("n8n")
	p, err := n8n.Instantiate(Input{Name: "n8n", Domain: "flows.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	if p.Repo != "template:n8n" || p.Build != n8n.Build || len(p.Mounts) != 1 {
		t.Errorf("plano: %+v", p)
	}
	for _, want := range []string{"TPL_VERSION=latest", "WEBHOOK_URL=https://flows.example.com/", "N8N_PROXY_HOPS=1", "N8N_ENCRYPTION_KEY="} {
		if !strings.Contains(p.Env, want) {
			t.Errorf("faltou %q em:\n%s", want, p.Env)
		}
	}
	if strings.Contains(p.Env, "N8N_SECURE_COOKIE") {
		t.Error("com domínio o cookie seguro deve continuar ligado")
	}
	// Without a domain the cookie must work over plain http, and no webhook URL is invented.
	q, _ := n8n.Instantiate(Input{Name: "n8n"})
	if !strings.Contains(q.Env, "N8N_SECURE_COOKIE=false") || strings.Contains(q.Env, "WEBHOOK_URL") {
		t.Errorf("sem domínio:\n%s", q.Env)
	}
	// Secrets are random per install and never the same twice.
	a, b := keyOf(p.Env, "N8N_ENCRYPTION_KEY"), keyOf(q.Env, "N8N_ENCRYPTION_KEY")
	if len(a) != 64 || a == b {
		t.Errorf("segredo fraco ou repetido: %q %q", a, b)
	}
	// Git-based: the version becomes the branch/tag.
	kuma, _ := Get("uptime-kuma")
	k, err := kuma.Instantiate(Input{Name: "status", Version: "2.5.8"})
	if err != nil || k.Branch != "2.5.8" || k.Repo != kuma.Repo {
		t.Errorf("uptime-kuma: %+v %v", k, err)
	}
}

func keyOf(env, key string) string {
	for _, l := range strings.Split(env, "\n") {
		if v, ok := strings.CutPrefix(l, key+"="); ok {
			return v
		}
	}
	return ""
}

func TestVersionIsInjectionSafe(t *testing.T) {
	n8n, _ := Get("n8n")
	for _, v := range []string{"1.0;rm -rf /", "$(id)", "`id`", "a b", "../x", "-rf", "x\nBAD=1", "1..2", strings.Repeat("1", 41)} {
		if _, err := n8n.Instantiate(Input{Name: "x", Version: v}); err == nil {
			t.Errorf("versão %q deveria ser recusada", v)
		}
	}
	for _, v := range []string{"latest", "2.45.7", "v1.2.3-rc.1", "28.3.0"} {
		if _, err := n8n.Instantiate(Input{Name: "x", Version: v}); err != nil {
			t.Errorf("versão %q deveria valer: %v", v, err)
		}
	}
}

func TestForRepo(t *testing.T) {
	if tp, ok := ForRepo("template:gitea"); !ok || tp.ID != "gitea" {
		t.Error("referência template:")
	}
	if tp, ok := ForRepo("https://github.com/louislam/uptime-kuma.git"); !ok || tp.ID != "uptime-kuma" {
		t.Error("repositório de template git")
	}
	for _, r := range []string{"template:nao-existe", "https://github.com/o/r", "template:"} {
		if _, ok := ForRepo(r); ok {
			t.Errorf("%q não é de template", r)
		}
	}
}

// Every Docker preset must pass the same checks the install applies to an app made by hand: a valid
// image reference (also with the version substituted), no socket mounts, ports in range.
func TestDockerPresetsAreValid(t *testing.T) {
	docker := 0
	for _, tp := range All() {
		d := tp.Docker
		if d == nil {
			continue
		}
		docker++
		p, err := tp.Instantiate(Input{Name: "app", Domain: "app.example.com", Runtime: RuntimeDocker, Fields: sampleAnswers(tp)})
		if err != nil {
			t.Errorf("%s: %v", tp.ID, err)
			continue
		}
		dp := p.Docker
		if dp == nil || p.Runtime != RuntimeDocker {
			t.Errorf("%s: plano sem receita Docker: %+v", tp.ID, p)
			continue
		}
		if strings.Contains(dp.Image, "{{") || strings.Contains(dp.Compose, "{{") || strings.Contains(p.Env, "{{domain}}") {
			t.Errorf("%s: sobrou um marcador sem substituir", tp.ID)
		}
		if dp.Image != "" {
			if err := validate.ImageRef(dp.Image, "app"); err != nil {
				t.Errorf("%s: %v", tp.ID, err)
			}
			if strings.HasPrefix(dp.Image, "brpanel/") || strings.Contains(dp.Image, "docker.sock") {
				t.Errorf("%s: imagem proibida", tp.ID)
			}
		}
		if err := validate.ContainerPort(dp.Port); err != nil || dp.Port == 0 {
			t.Errorf("%s: porta %d", tp.ID, dp.Port)
		}
		if err := validate.HealthPath(dp.HealthPath); err != nil {
			t.Errorf("%s: %v", tp.ID, err)
		}
		if err := validate.DockerUser(dp.User); err != nil {
			t.Errorf("%s: %v", tp.ID, err)
		}
		if _, err := validate.Caps(dp.Caps); err != nil {
			t.Errorf("%s: %v", tp.ID, err)
		}
		if dp.Cmd != "" {
			if _, err := validate.CommandWords(dp.Cmd); err != nil {
				t.Errorf("%s: %v", tp.ID, err)
			}
		}
		if _, err := validate.ParseEnv(p.Env); err != nil {
			t.Errorf("%s: variáveis: %v", tp.ID, err)
		}
		for _, m := range dp.Mounts {
			if err := validate.MountName(m.Name); err != nil {
				t.Errorf("%s: %v", tp.ID, err)
			}
			if err := validate.ContainerMount(m.Target); err != nil {
				t.Errorf("%s: %v", tp.ID, err)
			}
		}
		for _, n := range dp.Needs {
			if err := validate.Name(n.Name); err != nil {
				t.Errorf("%s: %v", tp.ID, err)
			}
			if !strings.Contains(p.Env, n.Var+"=${{"+n.Name+".URL}}") {
				t.Errorf("%s: a variável %s não aponta para o banco:\n%s", tp.ID, n.Var, p.Env)
			}
		}
		if dp.Compose != "" && !strings.Contains(dp.Compose, "\n  "+dp.ComposeService+":") {
			t.Errorf("%s: o compose não tem o serviço %s", tp.ID, dp.ComposeService)
		}
		// Instantiating twice never repeats a secret.
		q, _ := tp.Instantiate(Input{Name: "app", Domain: "app.example.com", Runtime: RuntimeDocker, Fields: sampleAnswers(tp)})
		for _, e := range d.Env {
			if e.Secret && keyOf(p.Env, e.Key) == keyOf(q.Env, e.Key) {
				t.Errorf("%s: o segredo %s se repetiu", tp.ID, e.Key)
			}
		}
	}
	for _, id := range []string{"n8n", "uptime-kuma", "gitea", "vaultwarden", "grafana", "filebrowser", "it-tools", "adminer", "pgweb", "minio", "umami", "wordpress", "ghost"} {
		tp, ok := Get(id)
		if !ok || !tp.HasDocker() {
			t.Errorf("%s precisa estar no catálogo com receita Docker", id)
		}
	}
	if docker < 13 {
		t.Errorf("receitas Docker: %d", docker)
	}
}

// TestDockerPresetsListenOnIPv4 pins the fixes for images that bind "::" by default and exit on a
// host with IPv6 off (checked on a real daemon), and keeps MinIO off the images MinIO withdrew.
func TestDockerPresetsListenOnIPv4(t *testing.T) {
	env := func(id, key string) string {
		tp, _ := Get(id)
		for _, e := range tp.Docker.Env {
			if e.Key == key {
				return e.Value
			}
		}
		return ""
	}
	if env("n8n", "N8N_LISTEN_ADDRESS") != "0.0.0.0" {
		t.Error("n8n em contêiner precisa de N8N_LISTEN_ADDRESS=0.0.0.0")
	}
	if env("ghost", "server__host") != "0.0.0.0" {
		t.Error("ghost precisa de server__host=0.0.0.0")
	}
	if ad, _ := Get("adminer"); !strings.Contains(ad.Docker.Cmd, "0.0.0.0:8080") {
		t.Errorf("adminer escuta em [::] sem o comando próprio: %q", ad.Docker.Cmd)
	}
	n8n, _ := Get("n8n")
	for _, e := range n8n.Env {
		if e.Key == "N8N_LISTEN_ADDRESS" {
			t.Error("a forma systemd do n8n usa $HOST no comando; a variável não pode vazar para ela")
		}
	}
	for _, tp := range All() {
		if tp.Docker != nil && (strings.Contains(tp.Docker.Image, "quay.io/minio") || strings.HasPrefix(tp.Docker.Image, "minio/")) {
			t.Errorf("%s usa uma imagem que a MinIO retirou: %s", tp.ID, tp.Docker.Image)
		}
	}
}

func TestInstantiateRuntimes(t *testing.T) {
	n8n, _ := Get("n8n")
	if got := n8n.Runtimes(); len(got) != 2 || got[0] != RuntimeSystemd || n8n.DefaultRuntime() != RuntimeSystemd {
		t.Errorf("runtimes do n8n: %v", got)
	}
	p, err := n8n.Instantiate(Input{Name: "flows", Runtime: RuntimeDocker, Version: "2.50.5"})
	if err != nil || p.Docker.Image != "n8nio/n8n:2.50.5" || p.Repo != "" || p.Build != "" || p.Start != "" || len(p.Mounts) != 0 {
		t.Errorf("n8n docker: %+v %v", p, err)
	}
	if strings.Contains(p.Env, "TPL_VERSION") {
		t.Error("o contêiner não usa TPL_VERSION")
	}
	if _, err := n8n.Instantiate(Input{Name: "x", Runtime: RuntimeDocker, Version: "1;rm -rf /"}); err == nil {
		t.Error("versão perigosa no contêiner")
	}
	if _, err := n8n.Instantiate(Input{Name: "x", Runtime: "podman"}); err == nil {
		t.Error("execução inválida")
	}
	vw, _ := Get("vaultwarden")
	if vw.DefaultRuntime() != RuntimeDocker {
		t.Error("vaultwarden só roda em Docker")
	}
	if _, err := vw.Instantiate(Input{Name: "x", Runtime: RuntimeSystemd}); err == nil || !strings.Contains(err.Error(), "Docker") {
		t.Errorf("vaultwarden em systemd: %v", err)
	}
	if _, err := vw.Instantiate(Input{Name: "x"}); err == nil || !strings.Contains(err.Error(), "domínio") {
		t.Errorf("vaultwarden sem domínio: %v", err)
	}
	if v, err := vw.Instantiate(Input{Name: "x", Domain: "senhas.example.com"}); err != nil || v.Runtime != RuntimeDocker || !strings.Contains(v.Docker.Image, ":1.") {
		t.Errorf("padrão: %+v %v", v, err)
	}
	um, _ := Get("umami")
	u, err := um.Instantiate(Input{Name: "stats"})
	if err != nil || len(u.Docker.Needs) != 1 || u.Docker.Needs[0].Name != "stats-pg" || !strings.Contains(u.Env, "DATABASE_URL=${{stats-pg.URL}}") {
		t.Errorf("umami: %+v %v", u, err)
	}
	wp, _ := Get("wordpress")
	w, err := wp.Instantiate(Input{Name: "blog"})
	if err != nil || !strings.Contains(w.Docker.Compose, "image: wordpress:6.9-apache") || w.Docker.Image != "" {
		t.Errorf("wordpress: %+v %v", w, err)
	}
}

func TestValidateRejectsBadDockerPresets(t *testing.T) {
	base := Template{ID: "x", Name: "X", Summary: "s", Category: "c"}
	for name, d := range map[string]DockerPreset{
		"sem imagem nem compose": {Port: 80},
		"imagem e compose":       {Image: "a:1", Compose: "services: {}", ComposeService: "a", Port: 80},
		"porta zero":             {Image: "a:1"},
		"compose sem serviço":    {Compose: "services: {}", Port: 80},
		"versão sem padrão":      {Image: "a:{{version}}", Port: 80},
		"socket":                 {Image: "a:1", Port: 80, Mounts: []DockerMount{{Name: "s", Target: "/var/run/docker.sock"}}},
		"destino relativo":       {Image: "a:1", Port: 80, Mounts: []DockerMount{{Name: "s", Target: "data"}}},
		"banco desconhecido":     {Image: "a:1", Port: 80, Needs: []DBNeed{{Kind: "oracle", Var: "X"}}},
		"disco do servidor":      {Image: "a:1", Port: 80, Devices: []string{"/dev/sda"}},
		"tun":                    {Image: "a:1", Port: 80, Devices: []string{"/dev/net/tun"}},
		"kvm duas vezes":         {Image: "a:1", Port: 80, Devices: []string{KVMDevice, KVMDevice}},
		"shm enorme":             {Image: "a:1", Port: 80, ShmMB: 1 << 20},
		"desligar para sempre":   {Image: "a:1", Port: 80, StopTimeout: 100000},
		"arquitetura estranha":   {Image: "a:1", Port: 80, Arch: []string{"mips"}},
	} {
		tp := base
		tp.Docker = &d
		if Validate(tp) == nil {
			t.Errorf("%s: deveria ser recusado", name)
		}
	}
	tp := base
	tp.Docker = &DockerPreset{Image: "a:1", Port: 80}
	if err := Validate(tp); err != nil {
		t.Errorf("receita só Docker válida: %v", err)
	}
	for _, path := range []string{"/vnc.html", "//evil.example/x", "https://evil.example", "../x", "a/../../b", "vnc.html?x=<script>", "vnc.html#x", " vnc.html"} {
		tp := base
		tp.Docker = &DockerPreset{Image: "a:1", Port: 80}
		tp.Screen = &Screen{Path: path}
		if Validate(tp) == nil {
			t.Errorf("tela %q deveria ser recusada", path)
		}
	}
	tp.Screen = &Screen{Path: "vnc.html?autoconnect=true&resize=scale"}
	if err := Validate(tp); err != nil {
		t.Errorf("tela válida: %v", err)
	}
	tp.Docker = nil
	tp.Start = "x"
	tp.Files = map[string]string{"a": "b"}
	if Validate(tp) == nil {
		t.Error("tela sem receita Docker deveria ser recusada")
	}
}

// The emulators reach the plan with /dev/kvm, the bigger /dev/shm and the shutdown time, and a
// list question only accepts its own options (its value lands in an env file).
func TestEmulatorPresetsAndChoices(t *testing.T) {
	win, ok := Get("windows")
	if !ok || !win.NeedsKVM() || win.Screen == nil {
		t.Fatalf("windows: %+v", win)
	}
	p, err := win.Instantiate(Input{Name: "win", Runtime: RuntimeDocker, Fields: map[string]string{"VERSION": "10", "PASSWORD": "senha-de-exemplo"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Docker.Devices) != 1 || p.Docker.Devices[0] != KVMDevice || p.Docker.StopTimeout != 120 {
		t.Errorf("plano: %+v", p.Docker)
	}
	if !strings.Contains(p.Env, "VERSION=10\n") || !strings.Contains(p.Env, "RAM_SIZE=4G") || strings.Contains(p.Env, "LANGUAGE=") {
		t.Errorf("env:\n%s", p.Env)
	}
	for _, bad := range []string{"12", "11; rm -rf /", "11\nX=1", "$(id)"} {
		if _, err := win.Instantiate(Input{Name: "win", Runtime: RuntimeDocker, Fields: map[string]string{"VERSION": bad}}); err == nil {
			t.Errorf("versão %q deveria ser recusada", bad)
		}
	}
	// The Android image's entrypoint is `sh -c`: the command must reach it as one word, the script.
	and, _ := Get("android")
	words, err := validate.CommandWords(and.Docker.Cmd)
	if err != nil || len(words) != 1 || !strings.HasPrefix(words[0], "mkdir -p /tmp/brpanel-bin && ") || !strings.HasSuffix(words[0], `exec "$APP_PATH/mixins/scripts/run.sh"`) {
		t.Errorf("comando do Android: %v %q", err, words)
	}
	desk, _ := Get("desktop-linux")
	if desk.NeedsKVM() || desk.Docker.ShmMB != 512 {
		t.Errorf("desktop: %+v", desk.Docker)
	}
	bad := Template{ID: "x", Name: "X", Summary: "s", Category: "c", Docker: &DockerPreset{Image: "a:1", Port: 80},
		Fields: []Field{{Key: "A", Label: "A", Kind: FieldChoice, Default: "z", Choices: []Choice{{Value: "a", Label: "A"}}}}}
	if Validate(bad) == nil {
		t.Error("padrão fora das opções deveria ser recusado")
	}
	bad.Fields[0].Default, bad.Fields[0].Choices = "a", []Choice{{Value: "a", Label: "A"}, {Value: "a$(id)", Label: "B"}}
	if Validate(bad) == nil {
		t.Error("opção com caractere perigoso deveria ser recusada")
	}
}

func TestEndpointsReachThePlan(t *testing.T) {
	m, _ := Get("minio")
	p, err := m.Instantiate(Input{Name: "s3", Domain: "m.example.com", Domains: map[string]string{"api": "s3.example.com"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Docker.Endpoints) != 1 || p.Docker.Endpoints[0] != (PlanEndpoint{Label: "API S3", Domain: "s3.example.com", Port: 9000}) {
		t.Fatalf("endpoints: %+v", p.Docker.Endpoints)
	}

	tpl := Template{ID: "x", Name: "X", Summary: "s", Category: "c", Docker: &DockerPreset{Image: "alpine:3.20", Port: 80,
		Env:       []EnvVar{{Key: "API_URL", Value: "https://{{domain_api}}", When: "domain_api"}, {Key: "HOST", Value: "{{domain}}"}},
		Endpoints: []Endpoint{{ID: "api", Label: "API", Port: 81}}}}
	if err := Validate(tpl); err != nil {
		t.Fatal(err)
	}
	p, _ = tpl.Instantiate(Input{Name: "x", Domain: "a.example.com", Domains: map[string]string{"api": "b.example.com"}})
	if p.Env != "API_URL=https://b.example.com\nHOST=a.example.com" {
		t.Errorf("env: %q", p.Env)
	}
	if p, _ = tpl.Instantiate(Input{Name: "x"}); strings.Contains(p.Env, "API_URL") {
		t.Errorf("sem domínio da API a variável some: %q", p.Env)
	}

	for _, bad := range []Endpoint{{ID: "API", Label: "x", Port: 81}, {ID: "api", Port: 81}, {ID: "api", Label: "x", Port: 80}, {ID: "api", Label: "x", Port: 0}} {
		b := tpl
		d := *tpl.Docker
		d.Endpoints = []Endpoint{bad}
		b.Docker = &d
		if Validate(b) == nil {
			t.Errorf("endpoint %+v deveria ser recusado", bad)
		}
	}
}
