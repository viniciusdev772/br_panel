package node

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type nginxInstall struct {
	calls      []string
	heldAtApt  bool // policy-rc.d was in place when apt-get install ran
	failOn     string
	dpkgStatus string
}

// hookNginx fakes apt, dpkg, nginx and systemctl for InstallPackages: no root, no network.
func hookNginx(t *testing.T) (*nginxInstall, string) {
	t.Helper()
	_, dir := hookApt(t, "ubuntu", "noble", true)
	oldL, oldP, oldD, oldS := lookPath, policyRCPath, nginxDefaultSite, dpkgStatus
	t.Cleanup(func() { lookPath, policyRCPath, nginxDefaultSite, dpkgStatus = oldL, oldP, oldD, oldS })
	policyRCPath = filepath.Join(dir, "policy-rc.d")
	if err := os.MkdirAll(filepath.Join(dir, "sites-enabled"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "sites-available"), 0o755); err != nil {
		t.Fatal(err)
	}
	nginxDefaultSite = filepath.Join(dir, "sites-enabled", "default")
	lookPath = func(name string) (string, error) { return "/usr/bin/" + name, nil }
	rec := &nginxInstall{}
	dpkgStatus = func(context.Context, string) string { return rec.dpkgStatus }
	runCmd = func(_ context.Context, _ io.Writer, name string, args ...string) error {
		line := name + " " + strings.Join(args, " ")
		rec.calls = append(rec.calls, line)
		if strings.Contains(line, "install -y") {
			_, err := os.Stat(policyRCPath)
			rec.heldAtApt = err == nil
			// The package ships its default site.
			_ = os.WriteFile(filepath.Join(dir, "sites-available", "default"), []byte("listen [::]:80 default_server;\n"), 0o644)
			_ = os.WriteFile(nginxDefaultSite, []byte("listen [::]:80 default_server;\n"), 0o644)
		}
		if rec.failOn != "" && strings.Contains(line, rec.failOn) {
			return errors.New("exit status 1")
		}
		return nil
	}
	return rec, dir
}

func indexOf(calls []string, sub string) int {
	for i, c := range calls {
		if strings.Contains(c, sub) {
			return i
		}
	}
	return -1
}

func TestInstallNginxHoldsServiceStartsAndChecksConfig(t *testing.T) {
	rec, dir := hookNginx(t)
	if err := (Local{}).InstallPackages(context.Background(), io.Discard, []string{"nginx", "certbot"}); err != nil {
		t.Fatal(err)
	}
	if !rec.heldAtApt {
		t.Error("o apt rodou sem policy-rc.d: o postinst do nginx tentaria iniciar o site padrão")
	}
	if _, err := os.Stat(policyRCPath); !os.IsNotExist(err) {
		t.Error("o policy-rc.d temporário deveria ter sido removido")
	}
	if _, err := os.Stat(nginxDefaultSite); !os.IsNotExist(err) {
		t.Error("o site padrão do pacote continua em sites-enabled")
	}
	if _, err := os.Stat(filepath.Join(dir, "sites-available", "default")); err != nil {
		t.Error("sites-available não deve ser tocado")
	}
	test, enable, start := indexOf(rec.calls, "nginx -t"), indexOf(rec.calls, "systemctl enable nginx"), indexOf(rec.calls, "reload-or-restart nginx")
	if test < 0 || enable < test || start < enable {
		t.Errorf("ordem: nginx -t, enable, reload-or-restart:\n%s", strings.Join(rec.calls, "\n"))
	}
	if indexOf(rec.calls, "certbot.timer") < 0 {
		t.Error("o timer de renovação do certbot deveria ser ligado")
	}
	if indexOf(rec.calls, "dpkg --configure") >= 0 {
		t.Error("dpkg --configure -a só quando o pacote ficou meio configurado")
	}
}

func TestInstallNginxInvalidConfigIsAClearError(t *testing.T) {
	rec, _ := hookNginx(t)
	rec.failOn = "nginx -t"
	err := (Local{}).InstallPackages(context.Background(), io.Discard, []string{"nginx"})
	if err == nil || !strings.Contains(err.Error(), "configuração dele é inválida") {
		t.Fatalf("erro = %v", err)
	}
	if indexOf(rec.calls, "systemctl enable nginx") >= 0 {
		t.Error("com nginx -t falhando o serviço não pode ser ligado")
	}
	if _, err := os.Stat(policyRCPath); !os.IsNotExist(err) {
		t.Error("o policy-rc.d temporário deveria sair também no erro")
	}
}

func TestInstallNginxAptFailureReleasesTheHold(t *testing.T) {
	rec, _ := hookNginx(t)
	rec.failOn = "install -y"
	if err := (Local{}).InstallPackages(context.Background(), io.Discard, []string{"nginx"}); err == nil {
		t.Fatal("deveria falhar")
	}
	if _, err := os.Stat(policyRCPath); !os.IsNotExist(err) {
		t.Error("o policy-rc.d temporário deveria sair também no erro")
	}
}

func TestInstallNginxKeepsSomeoneElsesPolicy(t *testing.T) {
	hookNginx(t)
	theirs := "#!/bin/sh\nexit 0\n"
	if err := os.WriteFile(policyRCPath, []byte(theirs), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := (Local{}).InstallPackages(context.Background(), io.Discard, []string{"nginx"}); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(policyRCPath); err != nil || string(b) != theirs {
		t.Errorf("o policy-rc.d de outra pessoa mudou: %q %v", b, err)
	}
}

// The real failure: an earlier install left nginx half-configured ("iF"); dpkg is finished
// first, under the hold and without the default site, then the install goes on.
func TestInstallNginxFinishesAHalfConfiguredPackage(t *testing.T) {
	rec, _ := hookNginx(t)
	rec.dpkgStatus = "install ok half-configured"
	if err := os.WriteFile(nginxDefaultSite, []byte("listen [::]:80 default_server;\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if st, _ := (Local{}).NginxStatus(context.Background(), ""); st.Nginx {
		t.Error("nginx meio configurado deve contar como ausente")
	}
	if err := (Local{}).InstallPackages(context.Background(), io.Discard, []string{"nginx"}); err != nil {
		t.Fatal(err)
	}
	fix, update := indexOf(rec.calls, "env DEBIAN_FRONTEND=noninteractive dpkg --configure -a"), indexOf(rec.calls, " update")
	if fix < 0 || update < fix {
		t.Errorf("dpkg --configure -a antes do apt:\n%s", strings.Join(rec.calls, "\n"))
	}
	rec.dpkgStatus = "install ok installed"
	if st, _ := (Local{}).NginxStatus(context.Background(), ""); !st.Nginx {
		t.Error("nginx instalado deve contar como presente")
	}
}
