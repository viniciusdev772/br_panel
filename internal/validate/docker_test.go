package validate

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestImageRef(t *testing.T) {
	digest := "@sha256:" + strings.Repeat("a", 64)
	ok := []string{
		"nginx", "nginx:1.27", "nginx:alpine", "library/nginx", "mirror.gcr.io/library/alpine:3.20",
		"public.ecr.aws/docker/library/nginx:alpine", "ghcr.io/dono/app:v1.2.3-rc.1", "localhost:5000/img:tag",
		"registro.exemplo.com:5000/time/app", "postgres:17" + digest, "postgres" + digest, "a_b/c__d/e-f.g",
		"192.0.2.10:5000/app:1", "brpanel", "docker.io/library/nginx", "Registro.Exemplo.com/app",
		"cafe:1", "dono/cafe", // hexadecimal names are fine with a tag or a namespace
	}
	for _, ref := range ok {
		if err := ImageRef(ref, ""); err != nil {
			t.Errorf("%q deveria valer: %v", ref, err)
		}
	}
	bad := map[string]string{
		"vazio": "", "espaço": "nginx latest", "nova linha": "nginx\nx", "opção": "--privileged", "hífen inicial": "-nginx",
		"maiúscula no repo": "ghcr.io/Dono/app", "dois pontos": "nginx::1", "tag vazia": "nginx:", "tag inválida": "nginx:-x",
		"tag com barra": "nginx:a/b", "digest curto": "nginx@sha256:abc", "digest sha512": "nginx@sha512:" + strings.Repeat("a", 128),
		"digest maiúsculo": "nginx@sha256:" + strings.Repeat("A", 64), "esquema": "https://ghcr.io/dono/app", "credencial": "user:pass@ghcr.io/app",
		"barra dupla": "ghcr.io//app", "barra final": "dono/app/", "ponto ponto": "dono/../app", "ponto inicial": "dono/.app",
		"longo": strings.Repeat("a", 256), "unicode": "imagem-é", "nul": "nginx\x00", "injeção shell": "nginx;id", "crase": "nginx`id`",
		"cifrão": "nginx$IP", "host inválido": "-bad.example.com/app", "porta inválida": "host.example.com:99999/app",
		"porta zero": "host.example.com:0/app",
		// The daemon resolves these to a local image by ID: another app's release, for instance.
		"id completo": "sha256:" + strings.Repeat("a", 64), "prefixo de id": "3f2a", "id de um dígito": "0",
	}
	for name, ref := range bad {
		if ImageRef(ref, "") == nil {
			t.Errorf("%s: %q deveria falhar", name, ref)
		}
	}
}

func TestImageRefReservedNamespace(t *testing.T) {
	for _, tc := range []struct {
		ref, own string
		ok       bool
	}{
		{"brpanel/meuapp:r3", "meuapp", true},
		{"brpanel/meuapp", "meuapp", true},
		{"brpanel/meuapp@sha256:" + strings.Repeat("0", 64), "meuapp", true},
		{"docker.io/brpanel/meuapp:r1", "meuapp", true},
		{"brpanel/outro:r3", "meuapp", false},
		{"brpanel/meuapp:r3", "", false},
		{"brpanel/meuapp:r3", "outro", false},
		{"docker.io/brpanel/outro:r1", "meuapp", false},
		{"index.docker.io/brpanel/outro", "meuapp", false},
		{"registry-1.docker.io/brpanel/outro", "meuapp", false},
		{"DOCKER.IO/brpanel/outro", "meuapp", false},
		{"brpanel/meuapp/extra", "meuapp", false},
		{"brpanel/meuapp-2", "meuapp", false},
		{"brpanel/Meuapp", "meuapp", false},
		{"ghcr.io/brpanel/x:1", "", true}, // another registry: not the panel's local namespace
		{"brpanelx/app", "", true},
		{"meu/brpanel/app", "", true},
	} {
		err := ImageRef(tc.ref, tc.own)
		if (err == nil) != tc.ok {
			t.Errorf("ImageRef(%q, %q) = %v, ok=%v", tc.ref, tc.own, err, tc.ok)
		}
	}
}

func TestRegistryHost(t *testing.T) {
	for _, h := range []string{"ghcr.io", "docker.io", "registro.exemplo.com:5000", "localhost", "localhost:5000", "192.0.2.10:443", "a"} {
		if err := RegistryHost(h); err != nil {
			t.Errorf("%q deveria valer: %v", h, err)
		}
	}
	for _, h := range []string{"", "https://ghcr.io", "ghcr.io/dono", "user@ghcr.io", "user:pass@ghcr.io", "ghcr.io:", "ghcr.io:0", "ghcr.io:00", "ghcr.io:000", "ghcr.io:00000", "ghcr.io:05000", "ghcr.io:70000",
		"GHCR.io", "-ghcr.io", "ghcr..io", "ghcr.io.", "gh cr.io", "ghcr.io\n", "[::1]:5000", "ghcr.io:abc", strings.Repeat("a", 254)} {
		if RegistryHost(h) == nil {
			t.Errorf("%q deveria falhar", h)
		}
	}
}

func TestContainerAndNetworkNames(t *testing.T) {
	for _, n := range []string{"brp-meuapp-r3-0", "brpaneldb-pg", "brp-app-job-12-1767312000", "brpanel-hostdb-pg", "brp-app_data", "a1"} {
		if err := ContainerName(n); err != nil {
			t.Errorf("contêiner %q: %v", n, err)
		}
		if err := NetworkName(n); err != nil {
			t.Errorf("rede %q: %v", n, err)
		}
	}
	for _, n := range []string{"", "a", "-x", ".x", "_x", "A-b", "a b", "a/b", "a:b", "a;b", "a\nb", "container:abc", "a$b", strings.Repeat("a", 64)} {
		if ContainerName(n) == nil {
			t.Errorf("contêiner %q deveria falhar", n)
		}
		if NetworkName(n) == nil {
			t.Errorf("rede %q deveria falhar", n)
		}
	}
	for _, n := range []string{"host", "none", "bridge", "default"} {
		if NetworkName(n) == nil {
			t.Errorf("a rede interna %q é reservada", n)
		}
	}
	if ContainerName("host") != nil {
		t.Error("um contêiner pode se chamar host")
	}
}

func TestCap(t *testing.T) {
	for in, want := range map[string]string{"CHOWN": "CHOWN", "net_bind_service": "NET_BIND_SERVICE", "CAP_KILL": "KILL", " cap_setuid ": "SETUID"} {
		if got, err := Cap(in); err != nil || got != want {
			t.Errorf("Cap(%q) = %q, %v", in, got, err)
		}
	}
	for _, c := range []string{"", "ALL", "all", "SYS_ADMIN", "CAP_SYS_ADMIN", "NET_ADMIN", "SYS_PTRACE", "SYS_MODULE", "SYS_RAWIO", "SYS_TIME", "SYS_BOOT",
		"SYS_RESOURCE", "DAC_READ_SEARCH", "BPF", "PERFMON", "MAC_ADMIN", "MAC_OVERRIDE", "LINUX_IMMUTABLE", "CAP_CAP_KILL", "KILL;x", "FOO"} {
		if _, err := Cap(c); err == nil {
			t.Errorf("%q deveria falhar", c)
		}
	}
	for _, c := range AllowedCaps {
		if got, err := Cap(c); err != nil || got != c {
			t.Errorf("a lista permitida deve valer: %q %v", c, err)
		}
	}
	got, err := Caps([]string{"setuid", "CAP_CHOWN", "SETUID"})
	if err != nil || !reflect.DeepEqual(got, []string{"CHOWN", "SETUID"}) {
		t.Errorf("Caps = %v, %v", got, err)
	}
	if _, err := Caps([]string{"CHOWN", "SYS_ADMIN"}); err == nil {
		t.Error("uma proibida invalida a lista")
	}
	if got, err := Caps(nil); err != nil || len(got) != 0 {
		t.Errorf("Caps(nil) = %v, %v", got, err)
	}
}

func TestContainerPort(t *testing.T) {
	for _, p := range []int{0, 1, 80, 443, 3000, 65535} {
		if err := ContainerPort(p); err != nil {
			t.Errorf("%d: %v", p, err)
		}
	}
	for _, p := range []int{-1, 65536, 100000} {
		if ContainerPort(p) == nil {
			t.Errorf("%d deveria falhar", p)
		}
	}
}

func TestHealthPath(t *testing.T) {
	for _, p := range []string{"", "/", "/up", "/health/live", "/api/v1/status?full=1", "/a-b_c.d~e", "/%2Fx"} {
		if err := HealthPath(p); err != nil {
			t.Errorf("%q: %v", p, err)
		}
	}
	for _, p := range []string{"up", "//evil.example.com/x", "/a b", "/a\nb", "/a\r\nHost: x", "/../etc", "/a/../b", "http://x/y", "/a#frag", `/a\b`, "/a\x00", "/é", "/a\"b",
		"/" + strings.Repeat("a", 200)} {
		if HealthPath(p) == nil {
			t.Errorf("%q deveria falhar", p)
		}
	}
}

func TestBuildArgs(t *testing.T) {
	got, err := BuildArgs("# comentário\nNODE_ENV=production\n\r\n VERSAO = 1.2 \nURL=https://exemplo.com/a=b\nVAZIO=\n")
	want := [][2]string{{"NODE_ENV", "production"}, {"VERSAO", " 1.2"}, {"URL", "https://exemplo.com/a=b"}, {"VAZIO", ""}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("BuildArgs = %v, %v", got, err)
	}
	if got, err := BuildArgs(""); err != nil || len(got) != 0 {
		t.Errorf("vazio: %v %v", got, err)
	}
	for name, in := range map[string]string{
		"sem igual": "SEMIGUAL", "chave inválida": "1ABC=x", "chave com hífen": "A-B=x", "chave vazia": "=x", "espaço na chave": "A B=x",
		"senha": "DB_PASSWORD=x", "senha minúscula": "db_password=x", "segredo": "MY_SECRET=x", "token": "GH_TOKEN=x", "key": "API_KEY=x", "key no meio": "MONKEYS=x",
		"passwd": "ROOT_PASSWD=x", "credencial": "AWS_CREDENTIALS=x", "nul": "A=b\x00c", "valor enorme": "A=" + strings.Repeat("x", 3000),
		"chave enorme": strings.Repeat("A", 129) + "=x", "muitos": strings.Repeat("A=1\n", 51) + "B=2",
	} {
		if _, err := BuildArgs(in); err == nil {
			t.Errorf("%s: %q deveria falhar", name, in)
		}
	}
	var many strings.Builder
	for i := range MaxBuildArgs {
		many.WriteString("ARG" + strings.Repeat("A", i%5) + string(rune('A'+i%26)) + string(rune('A'+i/26)) + "=1\n")
	}
	if _, err := BuildArgs(many.String()); err != nil {
		t.Errorf("o limite exato vale: %v", err)
	}
}

func TestCommandWords(t *testing.T) {
	ok := map[string][]string{
		"":                              nil,
		"   \t ":                        nil,
		"redis-server /conf/redis.conf": {"redis-server", "/conf/redis.conf"},
		"  a   b\tc ":                   {"a", "b", "c"},
		`sh -c 'echo $HOME | cat'`:      {"sh", "-c", "echo $HOME | cat"},
		`sh -c "echo \"oi\" \$X"`:       {"sh", "-c", `echo "oi" $X`},
		`a "b c" d`:                     {"a", "b c", "d"},
		`a b\ c`:                        {"a", "b c"},
		`a "" b`:                        {"a", "", "b"},
		`a '' b`:                        {"a", "", "b"},
		`x'y z'w"v u"t`:                 {"xy zwv ut"},
		`--opt="a b"`:                   {"--opt=a b"},
		`"a\nb"`:                        {`a\nb`}, // inside double quotes \n stays two characters
		`'a\b'`:                         {`a\b`},
		`echo "$HOME"`:                  {"echo", "$HOME"},
		`echo '*' ? ~`:                  {"echo", "*", "?", "~"},
		`--url=http://x:80/a?b=c#d`:     {"--url=http://x:80/a?b=c#d"},
		`a\;b`:                          {"a;b"},
		`"a;b" 'c|d' "e&f" "(g)"`:       {"a;b", "c|d", "e&f", "(g)"},
		"café ção":                      {"café", "ção"},
	}
	for in, want := range ok {
		got, err := CommandWords(in)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("CommandWords(%q) = %q, %v; queria %q", in, got, err, want)
		}
	}
	for name, in := range map[string]string{
		"aspas simples": "echo 'abc", "aspas duplas": `echo "abc`, "barra final": `echo abc\`, "ponto e vírgula": "a; rm -rf /", "e comercial": "a && b",
		"pipe": "a | b", "redirecionar": "a > /etc/passwd", "entrada": "a < x", "subshell": "a (b)", "crase": "a `id`", "cifrão": "echo $HOME", "cifrão chaves": "echo ${HOME}",
		"substituição": "echo $(id)", "nova linha": "a\nb", "retorno": "a\rb", "nul": "a\x00b", "enorme": strings.Repeat("a ", 3000),
		"muitas palavras": strings.Repeat("a ", 65), "e em segundo plano": "sleep 1 &",
	} {
		if got, err := CommandWords(in); err == nil {
			t.Errorf("%s: %q deveria falhar, deu %q", name, in, got)
		}
	}
	if got, err := CommandWords(strings.Repeat("a ", 64)); err != nil || len(got) != 64 {
		t.Errorf("64 palavras valem: %d %v", len(got), err)
	}
}

func TestContainerMount(t *testing.T) {
	for _, p := range []string{"/data", "/var/lib/postgresql/data", "/etc/nginx/conf.d", "/usr/share/app", "/app/uploads", "/home/node/.cache", "/srv/a-b_c.d@1+2", "/run/app"} {
		if err := ContainerMount(p); err != nil {
			t.Errorf("%q deveria valer: %v", p, err)
		}
	}
	for name, p := range map[string]string{
		"vazio": "", "relativo": "data", "dot": "./data", "raiz": "/", "dotdot": "/a/../b", "dotdot final": "/a/..", "barra dupla": "//data",
		"barra final": "/data/", "ponto": "/./data", "espaço": "/my data", "dois pontos": "/data:/etc", "vírgula": "/a,b", "aspas": `/a"b`, "cifrão": "/a$b",
		"nova linha": "/a\nb", "nul": "/a\x00", "hífen": "-/a", "docker.sock": "/var/run/docker.sock", "docker.sock curto": "/docker.sock",
		"docker.sock run": "/run/docker.sock", "containerd": "/run/containerd/containerd.sock", "podman": "/run/podman/podman.sock",
		"dir docker.sock": "/x/docker.sock/y", "docker.sock maiúsculo": "/var/run/Docker.sock", "proc": "/proc", "proc sub": "/proc/1/root", "sys": "/sys/fs", "dev": "/dev/shm",
		"enorme": "/" + strings.Repeat("a", 200),
	} {
		if ContainerMount(p) == nil {
			t.Errorf("%s: %q deveria falhar", name, p)
		}
	}
}

func TestRelPath(t *testing.T) {
	for _, p := range []string{".", "Dockerfile", "docker/Dockerfile.prod", "apps/web", "compose.yaml", "a/b-c_d.e/f@1+2"} {
		if err := RelPath("dockerfile", p); err != nil {
			t.Errorf("%q: %v", p, err)
		}
	}
	for name, p := range map[string]string{
		"vazio": "", "absoluto": "/etc/passwd", "dotdot": "../x", "dotdot meio": "a/../../x", "dotdot só": "..", "hífen": "-f", "hífen sub": "-x/y", "barra dupla": "a//b",
		"barra final": "a/", "ponto inicial": "./a", "espaço": "a b", "nova linha": "a\nb", "aspas": `a"b`, "cifrão": "$HOME/x", "crase": "`id`", "ponto e vírgula": "a;b",
		"dois pontos": "a:b", "nul": "a\x00", "tilde": "~/x", "asterisco": "a*", "barra invertida": `a\b`, "enorme": strings.Repeat("a", 201), "unicode": "ação/Dockerfile",
	} {
		if RelPath("contexto", p) == nil {
			t.Errorf("%s: %q deveria falhar", name, p)
		}
	}
	if err := RelPath("contexto", ".."); err == nil || !strings.Contains(err.Error(), "contexto") {
		t.Errorf("o erro cita o campo: %v", err)
	}
}

func TestDockerBindSourceDenylist(t *testing.T) {
	data := t.TempDir()
	for name, p := range map[string]string{
		"raiz": "/", "etc": "/etc", "etc sub": "/etc/ssl", "proc": "/proc", "sys": "/sys", "dev": "/dev", "boot": "/boot", "root": "/root", "root sub": "/root/.ssh",
		"run": "/run", "run sub": "/run/systemd", "var/run": "/var/run", "socket": "/var/run/docker.sock", "socket run": "/run/docker.sock",
		"containerd": "/run/containerd/containerd.sock", "docker lib": "/var/lib/docker", "docker lib sub": "/var/lib/docker/volumes", "containerd lib": "/var/lib/containerd",
		"home": "/home", "home sub": "/home/ubuntu/.ssh", "usr": "/usr", "usr sub": "/usr/local/bin", "bin": "/bin", "sbin": "/sbin", "lib": "/lib", "lib64": "/lib64", "lib32": "/lib32",
		"pai de /var/run": "/var", "dados": data, "dentro dos dados": filepath.Join(data, "volumes", "app", "v"), "banco": filepath.Join(data, "brpanel.db"),
		"pai dos dados": filepath.Dir(data), "avô dos dados": filepath.Dir(filepath.Dir(data)),
		"dotdot": "/var/run/../run/docker.sock", "dotdot simples": "/srv/../etc", "relativo": "srv/x", "vazio": "", "barra dupla": "/srv//x", "barra final": "/srv/x/", "espaço": "/srv/a b",
		"socket qualquer": "/srv/meu/docker.sock", "socket minúsculo": "/srv/x/podman.sock",
	} {
		if err := DockerBindSource(p, data); err == nil {
			t.Errorf("%s: %q deveria falhar", name, p)
		}
	}
}

func TestDockerBindSourceAllowed(t *testing.T) {
	data, other := t.TempDir(), t.TempDir()
	if err := os.MkdirAll(filepath.Join(other, "dados"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, p := range map[string]string{
		"existente": filepath.Join(other, "dados"), "ainda não existe": filepath.Join(other, "novo", "sub"), "srv": "/srv/dados", "mnt": "/mnt/disco/app", "opt": "/opt/app-dados",
	} {
		if err := DockerBindSource(p, data); err != nil {
			t.Errorf("%s: %q deveria valer: %v", name, p, err)
		}
	}
	// The data directory may be empty or "/" in tests of other packages: nothing extra is denied.
	if err := DockerBindSource("/srv/dados", ""); err != nil {
		t.Errorf("sem dataDir: %v", err)
	}
}

func TestDockerBindSourceSymlinks(t *testing.T) {
	data, allowed := t.TempDir(), t.TempDir()
	mk := func(name, target string) string {
		t.Helper()
		l := filepath.Join(allowed, name)
		if err := os.Symlink(target, l); err != nil {
			t.Skip("sem symlink aqui:", err)
		}
		return l
	}
	toRoot := mk("para-raiz", "/")
	toEtc := mk("para-etc", "/etc")
	toData := mk("para-dados", data)
	toSock := mk("para-socket", "/var/run/docker.sock")
	toVarRun := mk("para-var-run", "/var/run")
	dangling := mk("quebrado", filepath.Join(allowed, "nao-existe"))
	loop := mk("laco", filepath.Join(allowed, "laco"))
	fine := mk("para-ok", allowed)
	for name, p := range map[string]string{
		"link para /": toRoot, "link para / + filho": toRoot + "/etc/passwd", "link para / + filho inexistente": toRoot + "/inexistente",
		"link para /etc": toEtc, "link para /etc + filho": toEtc + "/ssl", "link para os dados": toData, "link para os dados + filho": toData + "/volumes",
		"link para o socket": toSock, "link para /var/run": toVarRun, "link para /var/run + socket": toVarRun + "/docker.sock",
		"link quebrado": dangling, "link quebrado + filho": dangling + "/x", "laço": loop,
		"link no meio de duas": filepath.Join(fine, "para-raiz", "etc"),
	} {
		if err := DockerBindSource(p, data); err == nil {
			t.Errorf("%s: %q deveria falhar", name, p)
		}
	}
	if err := DockerBindSource(fine, data); err != nil {
		t.Errorf("link para uma pasta permitida vale: %v", err)
	}
	// A regular file and a folder with a normal name inside an allowed dir.
	if err := os.WriteFile(filepath.Join(allowed, "arquivo"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := DockerBindSource(filepath.Join(allowed, "arquivo"), data); err != nil {
		t.Errorf("arquivo comum: %v", err)
	}
	if err := DockerBindSource(filepath.Join(allowed, "arquivo", "dentro"), data); err == nil {
		t.Error("um arquivo não tem filhos")
	}
}

func TestDockerBindSourceDataDirBehindSymlink(t *testing.T) {
	real := t.TempDir()
	linkDir := filepath.Join(t.TempDir(), "dados-link")
	if err := os.Symlink(real, linkDir); err != nil {
		t.Skip("sem symlink aqui:", err)
	}
	// The panel was started with -data pointing at a link: both spellings are protected.
	for _, p := range []string{real, filepath.Join(real, "volumes"), linkDir, filepath.Join(linkDir, "volumes")} {
		if DockerBindSource(p, linkDir) == nil {
			t.Errorf("%q deveria falhar", p)
		}
	}
}

func TestSubnet(t *testing.T) {
	for _, s := range []string{"10.250.0.0/20", "10.0.0.0/8", "172.16.0.0/12", "172.31.255.248/29", "192.168.0.0/16", "192.168.10.0/24", "10.1.2.8/29", "172.20.0.0/16"} {
		if err := Subnet(s); err != nil {
			t.Errorf("%q: %v", s, err)
		}
	}
	for name, s := range map[string]string{
		"vazio": "", "sem prefixo": "10.0.0.0", "pública": "8.8.8.0/24", "172.15": "172.15.0.0/16", "172.32": "172.32.0.0/16", "172.80 (público)": "172.80.0.0/12",
		"192.169": "192.169.0.0/16", "11.0.0.0": "11.0.0.0/8", "bits de host": "10.250.0.1/20", "rede errada": "10.250.1.0/20", "muito grande": "10.0.0.0/7", "pequena": "10.0.0.0/30",
		"ipv6": "fd00::/64", "ipv4 em ipv6": "::ffff:10.0.0.0/104", "rede interna do docker": "169.254.0.0/16", "loopback": "127.0.0.0/8", "texto": "10.250.0.0/20; id",
		"espaço": " 10.250.0.0/20", "zero": "0.0.0.0/0", "zona": "fe80::1%eth0/64",
	} {
		if Subnet(s) == nil {
			t.Errorf("%s: %q deveria falhar", name, s)
		}
	}
	if SubnetRange("10.250.0.0/20", 16, 24) != nil || SubnetRange("10.0.0.0/8", 16, 24) == nil || SubnetRange("10.250.0.0/28", 16, 24) == nil {
		t.Error("SubnetRange não respeita os limites")
	}
}

func TestDockerEnums(t *testing.T) {
	for _, s := range []string{"dockerfile", "auto", "image", "compose"} {
		if DockerSource(s) != nil {
			t.Errorf("source %q", s)
		}
	}
	for _, s := range []string{"", "Dockerfile", "git", "image;x", "compose "} {
		if DockerSource(s) == nil {
			t.Errorf("source %q deveria falhar", s)
		}
	}
	for _, s := range []string{"", "bluegreen", "recreate"} {
		if DockerStrategy(s) != nil {
			t.Errorf("strategy %q", s)
		}
	}
	for _, s := range []string{"rolling", "BlueGreen", "recreate\n"} {
		if DockerStrategy(s) == nil {
			t.Errorf("strategy %q deveria falhar", s)
		}
	}
	for _, s := range []string{"", "standard", "strict", "permissive"} {
		if DockerHardening(s) != nil {
			t.Errorf("hardening %q", s)
		}
	}
	for _, s := range []string{"privileged", "Standard", "none"} {
		if DockerHardening(s) == nil {
			t.Errorf("hardening %q deveria falhar", s)
		}
	}
}

func TestRegistryName(t *testing.T) {
	for _, ok := range []string{"ghcr", "meu-hub", "a1"} {
		if err := RegistryName(ok); err != nil {
			t.Errorf("%q: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "a", "1abc", "Ghcr", "a_b", "a b", "../x", strings.Repeat("a", 33), "a;b"} {
		if err := RegistryName(bad); err == nil {
			t.Errorf("%q deveria falhar", bad)
		}
	}
}

func TestDockerUser(t *testing.T) {
	for _, ok := range []string{"", "1000", "1000:1000", "node", "node:node", "www-data", "_apt", "70:root"} {
		if err := DockerUser(ok); err != nil {
			t.Errorf("%q: %v", ok, err)
		}
	}
	for _, bad := range []string{"-x", "a b", "a;b", "$(id)", "root:", ":1", "a:b:c", "x\ny", strings.Repeat("a", 70), "99999999999"} {
		if DockerUser(bad) == nil {
			t.Errorf("%q deveria ser recusado", bad)
		}
	}
}

func TestBuildFieldValidators(t *testing.T) {
	for in, ok := range map[string]bool{"": true, "runtime": true, "build-1.2": true, "a b": false, "-x": false, "a;b": false, "$(id)": false} {
		if (BuildTarget(in) == nil) != ok {
			t.Errorf("BuildTarget(%q) ok=%v", in, !ok)
		}
	}
	for in, ok := range map[string]bool{"": true, "linux/amd64": true, "linux/arm64/v8": true, "windows/amd64": false, "linux/amd64 --privileged": false, "linux": false} {
		if (BuildPlatform(in) == nil) != ok {
			t.Errorf("BuildPlatform(%q) ok=%v", in, !ok)
		}
	}
	if InlineDockerfile("FROM alpine\n") != nil || InlineDockerfile("a\x00b") == nil || InlineDockerfile(strings.Repeat("a", MaxDockerfileBytes+1)) == nil {
		t.Error("InlineDockerfile")
	}
	env := "NPM_TOKEN=x\nOUTRA=1"
	if got, err := BuildSecretNames("NPM_TOKEN, OUTRA\nNPM_TOKEN", env); err != nil || len(got) != 2 {
		t.Errorf("nomes = %v %v", got, err)
	}
	for _, bad := range []string{"NAO_EXISTE", "A$(id)", "1ABC", "a-b", "x;y"} {
		if _, err := BuildSecretNames(bad, env); err == nil {
			t.Errorf("BuildSecretNames(%q) deveria falhar", bad)
		}
	}
}
