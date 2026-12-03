package deploy

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/viniciusdev772/br_panel/internal/settings"
	"github.com/viniciusdev772/br_panel/internal/store"
)

// tlsRig is a docker rig whose certificates live in a temporary "letsencrypt/live".
func tlsRig(t *testing.T) (*dockerRig, string) {
	t.Helper()
	r := newDockerRig(t)
	live := filepath.Join(t.TempDir(), "live")
	base := r.d.Settings
	r.d.Settings = func() settings.Settings {
		s := base()
		s.CertDir = live
		return s
	}
	return r, live
}

func writeCert(t *testing.T, live, domain, chain, key string) {
	t.Helper()
	dir := filepath.Join(live, domain)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for n, c := range map[string]string{"fullchain.pem": chain, "privkey.pem": key} {
		if err := os.WriteFile(filepath.Join(dir, n), []byte(c), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func hups(r *dockerRig) int {
	n := 0
	for _, c := range r.srv.CallsTo("POST /containers/") {
		if strings.HasSuffix(c.Path, "/kill") && c.Query.Get("signal") == "HUP" {
			n++
		}
	}
	return n
}

func readTLS(t *testing.T, r *dockerRig, name string) string {
	t.Helper()
	b, err := os.ReadFile(r.d.Paths.TLSFile("mail", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestTLSFilesDeliveredAndRenewed(t *testing.T) {
	r, live := tlsRig(t)
	writeCert(t, live, "mail.example.com", "CHAIN-1", "KEY-1")
	r.create(t, store.App{Name: "mail", Port: 3200, Domain: "mail.example.com",
		Docker: store.DockerSpec{TLSDir: "/etc/stalwart/tls", TLSReload: "hup", Strategy: store.DockerStrategyRecreate}})
	log, err := r.deploy(t, "mail")
	if err != nil {
		t.Fatalf("deploy: %v\n%s", err, log)
	}
	if got := readTLS(t, r, "fullchain.pem"); got != "CHAIN-1" {
		t.Errorf("fullchain.pem = %q", got)
	}
	if got := readTLS(t, r, "privkey.pem"); got != "KEY-1" {
		t.Errorf("privkey.pem = %q", got)
	}
	fi, err := os.Stat(r.d.Paths.TLSFile("mail", "privkey.pem"))
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("a chave precisa ser 0600: %v %v", fi, err)
	}
	// Both files are bound read-only into the folder the template asked for.
	body := string(r.srv.CallsTo("POST /containers/create")[0].Body)
	for _, want := range []string{`"Target":"/etc/stalwart/tls/fullchain.pem"`, `"Target":"/etc/stalwart/tls/privkey.pem"`, `"ReadOnly":true`} {
		if !strings.Contains(body, want) {
			t.Errorf("falta %s em %s", want, body)
		}
	}
	if hups(r) != 1 {
		t.Errorf("SIGHUP depois do deploy: %d", hups(r))
	}
	if got := r.names(t); len(got) != 1 {
		t.Errorf("o SIGHUP não pode parar o contêiner: %v", got)
	}

	// Nothing changed: the periodic check does nothing.
	r.d.syncAllTLS(context.Background())
	if hups(r) != 1 {
		t.Errorf("sem renovação não há SIGHUP: %d", hups(r))
	}
	// Renewed by certbot: delivered once, the container is told once.
	writeCert(t, live, "mail.example.com", "CHAIN-2", "KEY-2")
	r.d.syncAllTLS(context.Background())
	if readTLS(t, r, "fullchain.pem") != "CHAIN-2" || readTLS(t, r, "privkey.pem") != "KEY-2" || hups(r) != 2 {
		t.Errorf("renovação: %q %q hups=%d", readTLS(t, r, "fullchain.pem"), readTLS(t, r, "privkey.pem"), hups(r))
	}
	r.d.syncAllTLS(context.Background())
	if hups(r) != 2 {
		t.Errorf("a mesma renovação não repete o SIGHUP: %d", hups(r))
	}
}

func TestTLSFilesWithoutCertificateYet(t *testing.T) {
	r, live := tlsRig(t)
	r.create(t, store.App{Name: "mail", Port: 3200, Domain: "mail.example.com",
		Docker: store.DockerSpec{TLSDir: "/etc/stalwart/tls", TLSReload: "hup", Strategy: store.DockerStrategyRecreate}})
	log, err := r.deploy(t, "mail")
	if err != nil {
		t.Fatalf("deploy sem certificado precisa passar: %v\n%s", err, log)
	}
	if !strings.Contains(log, "ainda não foi emitido") {
		t.Errorf("o log precisa avisar:\n%s", log)
	}
	if readTLS(t, r, "fullchain.pem") != "" || hups(r) != 0 {
		t.Error("sem certificado os arquivos ficam vazios e ninguém recebe SIGHUP")
	}
	// The certificate shows up later: the periodic check delivers it.
	writeCert(t, live, "mail.example.com", "CHAIN-1", "KEY-1")
	r.d.syncAllTLS(context.Background())
	if readTLS(t, r, "fullchain.pem") != "CHAIN-1" || hups(r) != 1 {
		t.Errorf("entrega tardia: %q hups=%d", readTLS(t, r, "fullchain.pem"), hups(r))
	}
}

func TestTLSFilesIgnoreAppsWithoutThem(t *testing.T) {
	r, _ := tlsRig(t)
	r.create(t, store.App{Name: "web", Port: 3300, Domain: "web.example.com"})
	if _, err := r.deploy(t, "web"); err != nil {
		t.Fatal(err)
	}
	r.d.syncAllTLS(context.Background())
	if hups(r) != 0 {
		t.Error("app sem certificado no contêiner não recebe sinal")
	}
	if _, err := os.Stat(r.d.Paths.TLSFile("web", "fullchain.pem")); err == nil {
		t.Error("não grava arquivos de certificado para app que não pediu")
	}
}

// A hostile domain or folder never reaches a path.
func TestTLSFilesRefuseBadInput(t *testing.T) {
	r, _ := tlsRig(t)
	if _, _, err := r.d.nginx().CertFiles("../../etc"); err == nil {
		t.Error("domínio com ..")
	}
	a := store.App{Name: "mail", Domain: "mail.example.com", Runtime: store.RuntimeDocker, Docker: store.DockerSpec{TLSDir: "/etc/../x"}}
	if _, err := r.d.prepareTLSMounts(a, "0:0"); err == nil {
		t.Error("pasta com ..")
	}
	a.Docker.TLSDir = "relativa"
	if _, err := r.d.prepareTLSMounts(a, "0:0"); err == nil {
		t.Error("pasta relativa")
	}
}
