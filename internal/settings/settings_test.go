package settings

import (
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPasswordHash(t *testing.T) {
	h, err := HashPassword("uma senha bem longa")
	if err != nil || !strings.HasPrefix(h, "$argon2id$v=19$m=32768,t=3,p=1$") {
		t.Fatalf("%q %v", h, err)
	}
	if !VerifyPassword("uma senha bem longa", h) || VerifyPassword("outra", h) {
		t.Error("verify")
	}
	h2, _ := HashPassword("uma senha bem longa")
	if h == h2 {
		t.Error("salt deve ser aleatório")
	}
	for _, bad := range []string{"", "x", "$argon2id$v=19$m=999999999,t=3,p=1$AA$AA", "$bcrypt$a$b$c$d"} {
		if VerifyPassword("x", bad) {
			t.Errorf("hash inválido aceito: %q", bad)
		}
	}
	if ValidatePassword("curta") == nil || ValidatePassword(strings.Repeat("a", 129)) == nil || ValidatePassword(strings.Repeat("a", 12)) != nil {
		t.Error("ValidatePassword")
	}
}

func TestValidateSettings(t *testing.T) {
	ok := Default()
	if err := Validate(ok); err != nil {
		t.Fatal(err)
	}
	mut := func(f func(*Settings)) Settings { s := Default(); f(&s); return s }
	bad := map[string]Settings{
		"domínio":              mut(func(s *Settings) { s.PanelDomain = "localhost" }),
		"email":                mut(func(s *Settings) { s.AcmeEmail = "x" }),
		"email com nome":       mut(func(s *Settings) { s.AcmeEmail = "A <a@b.com>" }),
		"usuário":              mut(func(s *Settings) { s.AppUser = "Root;" }),
		"dir relativo":         mut(func(s *Settings) { s.NginxDir = "etc/nginx" }),
		"dir injeção":          mut(func(s *Settings) { s.AcmeRoot = "/var/www;x" }),
		"app sem chave":        mut(func(s *Settings) { s.GitHubAppID = "123" }),
		"chave inválida":       mut(func(s *Settings) { s.GitHubAppID, s.GitHubKey = "123", "não é pem" }),
		"segredo curto":        mut(func(s *Settings) { s.GitHubWebhookSecret = "curto" }),
		"node injeção":         mut(func(s *Settings) { s.NodeVersion = "24; id" }),
		"node vazio":           mut(func(s *Settings) { s.NodeVersion = "" }),
		"global key sem email": mut(func(s *Settings) { s.CloudflareToken = strings.Repeat("a", 37) }),
		"token cf curto":       mut(func(s *Settings) { s.CloudflareToken = "abc" }),
		"token cf injeção":     mut(func(s *Settings) { s.CloudflareToken = strings.Repeat("a", 30) + "\nX: y" }),
	}
	for name, s := range bad {
		if Validate(s) == nil {
			t.Errorf("%s deveria falhar", name)
		}
	}
	good := mut(func(s *Settings) {
		s.PanelDomain, s.AcmeEmail, s.AppUser = "painel.exemplo.com", "admin@exemplo.com", "brapps"
		s.GitHubWebhookSecret = strings.Repeat("s", 20)
		s.CloudflareToken = strings.Repeat("T", 40)
		s.CloudflareEmail = "dono@exemplo.com"
	})
	if err := Validate(good); err != nil {
		t.Error(err)
	}
}

func TestValidateAI(t *testing.T) {
	if err := validateAI(Default()); err != nil {
		t.Fatalf("o padrão (IA desligada) precisa valer: %v", err)
	}
	mut := func(f func(*Settings)) Settings { s := Default(); f(&s); return s }
	for name, s := range map[string]Settings{
		"formato":        mut(func(s *Settings) { s.AIFormat = "xml" }),
		"formato vazio":  mut(func(s *Settings) { s.AIFormat = "" }),
		"http remoto":    mut(func(s *Settings) { s.AIBaseURL = "http://openrouter.ai/api/v1" }),
		"credencial/url": mut(func(s *Settings) { s.AIBaseURL = "https://u:p@openrouter.ai/api/v1" }),
		"modelo injeção": mut(func(s *Settings) { s.AIModel = "m; id" }),
		"chave com nl":   mut(func(s *Settings) { s.AIKey = "sk-x\nX: y" }),
		"chave gigante":  mut(func(s *Settings) { s.AIKey = strings.Repeat("k", 300) }),
	} {
		if validateAI(s) == nil {
			t.Errorf("%s deveria falhar", name)
		}
	}
	ok := mut(func(s *Settings) {
		s.AIFormat, s.AIBaseURL, s.AIModel, s.AIKey = "messages", "http://localhost:11434/v1", "anthropic/claude-sonnet-4.5", "sk-or-v1-abc"
	})
	if err := validateAI(ok); err != nil {
		t.Error(err)
	}
}

func TestDockerDefaultsAndAccessors(t *testing.T) {
	d := Default()
	if err := Validate(d); err != nil {
		t.Fatal(err)
	}
	if d.DockerSocketPath() != "/var/run/docker.sock" || d.DockerKeepReleasesN() != 5 || d.DockerHealthTimeoutN() != 120 || d.DockerDrainSecondsN() != 30 ||
		d.DockerPidsLimitN() != 512 || d.DockerMaxBuildsN() != 1 || d.DockerPruneMode() != "weekly" || d.DockerPruneHoursN() != 168 || !d.DockerBlocksMetadata() || d.DockerHostSubnet != "" || d.DockerImagePrefix != "" {
		t.Errorf("padrões: %+v", d)
	}
	// An empty stored value (a blank row) behaves as the default; "" metadata means off.
	var z Settings
	if z.DockerSocketPath() != DefaultDockerSocket || z.DockerKeepReleasesN() != 5 || z.DockerDrainSecondsN() != 30 || z.DockerPruneMode() != "weekly" || z.DockerBlocksMetadata() {
		t.Errorf("zero value: %+v", z)
	}
	s := Default()
	s.DockerKeepReleases, s.DockerDrainSeconds, s.DockerMaxBuilds, s.DockerPrune, s.DockerBlockMetadata = "20", "0", "4", "off", ""
	if s.DockerKeepReleasesN() != 20 || s.DockerDrainSecondsN() != 0 || s.DockerMaxBuildsN() != 4 || s.DockerPruneMode() != "off" || s.DockerBlocksMetadata() {
		t.Errorf("valores: %+v", s)
	}
	if err := Validate(s); err != nil {
		t.Error(err)
	}
}

func TestDockerFieldsAreStoredByKey(t *testing.T) {
	s := Default()
	f := s.Fields()
	for _, k := range []string{"docker_socket", "docker_keep_releases", "docker_image_prefix", "docker_health_timeout", "docker_drain_seconds", "docker_pids_limit",
		"docker_max_builds", "docker_prune", "docker_prune_hours", "docker_host_subnet", "docker_block_metadata"} {
		if f[k] == nil {
			t.Errorf("falta a chave %s", k)
		}
	}
	*f["docker_keep_releases"] = "9"
	if s.DockerKeepReleases != "9" {
		t.Error("a chave deve apontar para o campo")
	}
}

func TestValidateDocker(t *testing.T) {
	mut := func(f func(*Settings)) Settings { s := Default(); f(&s); return s }
	for name, s := range map[string]Settings{
		"socket relativo":     mut(func(s *Settings) { s.DockerSocket = "docker.sock" }),
		"socket com espaço":   mut(func(s *Settings) { s.DockerSocket = "/var/run/dock er.sock" }),
		"socket injeção":      mut(func(s *Settings) { s.DockerSocket = "/var/run/d.sock;id" }),
		"socket com ..":       mut(func(s *Settings) { s.DockerSocket = "/var/run/../run/docker.sock" }),
		"socket é diretório":  mut(func(s *Settings) { s.DockerSocket = t.TempDir() }),
		"manter 0":            mut(func(s *Settings) { s.DockerKeepReleases = "0" }),
		"manter 21":           mut(func(s *Settings) { s.DockerKeepReleases = "21" }),
		"manter texto":        mut(func(s *Settings) { s.DockerKeepReleases = "cinco" }),
		"manter com espaço":   mut(func(s *Settings) { s.DockerKeepReleases = "5 " }),
		"saúde 9":             mut(func(s *Settings) { s.DockerHealthTimeout = "9" }),
		"saúde 901":           mut(func(s *Settings) { s.DockerHealthTimeout = "901" }),
		"drenagem negativa":   mut(func(s *Settings) { s.DockerDrainSeconds = "-1" }),
		"drenagem 601":        mut(func(s *Settings) { s.DockerDrainSeconds = "601" }),
		"pids 0":              mut(func(s *Settings) { s.DockerPidsLimit = "0" }),
		"pids -1":             mut(func(s *Settings) { s.DockerPidsLimit = "-1" }),
		"pids enorme":         mut(func(s *Settings) { s.DockerPidsLimit = "99999999" }),
		"builds 0":            mut(func(s *Settings) { s.DockerMaxBuilds = "0" }),
		"builds 9":            mut(func(s *Settings) { s.DockerMaxBuilds = "9" }),
		"limpeza inválida":    mut(func(s *Settings) { s.DockerPrune = "monthly" }),
		"horas 0":             mut(func(s *Settings) { s.DockerPruneHours = "0" }),
		"horas 8761":          mut(func(s *Settings) { s.DockerPruneHours = "8761" }),
		"metadados 0":         mut(func(s *Settings) { s.DockerBlockMetadata = "0" }),
		"metadados true":      mut(func(s *Settings) { s.DockerBlockMetadata = "true" }),
		"sub-rede pública":    mut(func(s *Settings) { s.DockerHostSubnet = "8.8.8.0/24" }),
		"sub-rede /28":        mut(func(s *Settings) { s.DockerHostSubnet = "10.250.0.0/28" }),
		"sub-rede /8":         mut(func(s *Settings) { s.DockerHostSubnet = "10.0.0.0/8" }),
		"sub-rede com host":   mut(func(s *Settings) { s.DockerHostSubnet = "10.250.0.5/20" }),
		"sub-rede texto":      mut(func(s *Settings) { s.DockerHostSubnet = "10.250.0.0/20; id" }),
		"prefixo sem barra":   mut(func(s *Settings) { s.DockerImagePrefix = "mirror.gcr.io/library" }),
		"prefixo reservado":   mut(func(s *Settings) { s.DockerImagePrefix = "brpanel/" }),
		"prefixo com espaço":  mut(func(s *Settings) { s.DockerImagePrefix = "mirror.gcr.io/lib rary/" }),
		"prefixo com esquema": mut(func(s *Settings) { s.DockerImagePrefix = "https://mirror.gcr.io/" }),
		"prefixo com tag":     mut(func(s *Settings) { s.DockerImagePrefix = "mirror.gcr.io/library:x/" }),
		"prefixo injeção":     mut(func(s *Settings) { s.DockerImagePrefix = "x/$(id)/" }),
	} {
		if Validate(s) == nil {
			t.Errorf("%s deveria falhar", name)
		}
	}
	sock := filepath.Join(t.TempDir(), "d.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Skip("sem socket unix aqui:", err)
	}
	defer ln.Close()
	good := mut(func(s *Settings) {
		s.DockerSocket, s.DockerKeepReleases, s.DockerHealthTimeout, s.DockerDrainSeconds = sock, "1", "900", "600"
		s.DockerPidsLimit, s.DockerMaxBuilds, s.DockerPrune, s.DockerPruneHours = "32768", "8", "daily", "8760"
		s.DockerHostSubnet, s.DockerImagePrefix, s.DockerBlockMetadata = "10.250.0.0/20", "mirror.gcr.io/library/", ""
	})
	if err := Validate(good); err != nil {
		t.Error(err)
	}
	// Non-existent socket paths are fine (the daemon may not be installed yet); empty means default.
	if err := Validate(mut(func(s *Settings) { s.DockerSocket = "/run/nao-existe/docker.sock" })); err != nil {
		t.Error(err)
	}
	empty := mut(func(s *Settings) {
		s.DockerSocket, s.DockerKeepReleases, s.DockerHealthTimeout, s.DockerDrainSeconds, s.DockerPidsLimit = "", "", "", "", ""
		s.DockerMaxBuilds, s.DockerPrune, s.DockerPruneHours = "", "", ""
	})
	if err := Validate(empty); err != nil {
		t.Errorf("vazio é o padrão: %v", err)
	}
	// The default path is never type-checked, so a bad /var/run/docker.sock cannot block other settings.
	if err := Validate(Default()); err != nil {
		t.Error(err)
	}
}

func TestCheckSystemHasOptionalDocker(t *testing.T) {
	for _, c := range CheckSystem() {
		if c.Name == "docker" {
			if !c.Optional || c.Hint == "" {
				t.Errorf("docker deve ser opcional e ter dica: %+v", c)
			}
			return
		}
	}
	t.Error("falta a linha do docker em CheckSystem")
}

func TestCheckDockerSocket(t *testing.T) {
	if err := CheckDockerSocket(filepath.Join(t.TempDir(), "x")); err != nil {
		t.Errorf("inexistente vale: %v", err)
	}
	if CheckDockerSocket(t.TempDir()) == nil {
		t.Error("diretório não é socket")
	}
	// A link to a real socket is fine (short path: unix socket paths are limited to ~100 bytes).
	dir, err := os.MkdirTemp("", "brs")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	sock := filepath.Join(dir, "d.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Skipf("sem sockets unix: %v", err)
	}
	defer ln.Close()
	link := filepath.Join(dir, "link.sock")
	if err := os.Symlink(sock, link); err != nil {
		t.Skipf("sem symlinks: %v", err)
	}
	if err := CheckDockerSocket(link); err != nil {
		t.Errorf("link para socket vale: %v", err)
	}
	dirLink := filepath.Join(dir, "dirlink")
	if err := os.Symlink(t.TempDir(), dirLink); err == nil && CheckDockerSocket(dirLink) == nil {
		t.Error("link para diretório não é socket")
	}
}
