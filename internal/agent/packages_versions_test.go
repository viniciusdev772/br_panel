package agent

import (
	"context"
	"io"
	"strings"
	"testing"
)

// The versioned PostgreSQL packages, their extensions and Valkey are on the closed list; nothing
// that merely looks like them is.
func TestPolicyVersionedPackages(t *testing.T) {
	n := &pkgNode{}
	r := pipeRemote(t, Handler(n, Policy{Roots: []string{t.TempDir()}}))
	for _, names := range [][]string{
		{"postgresql-18"}, {"postgresql-17", "postgresql-17-pgvector"}, {"postgresql-16-postgis-3"}, {"postgresql-14"}, {"valkey-server"},
	} {
		if err := r.InstallPackages(context.Background(), io.Discard, names); err != nil {
			t.Errorf("%v: %v", names, err)
		}
	}
	allowed := len(n.pkgs)
	for name, names := range map[string][]string{
		"major fora de suporte":    {"postgresql-12"},
		"major inexistente":        {"postgresql-99"},
		"major com injeção":        {"postgresql-17; rm -rf /"},
		"major com opção do apt":   {"postgresql-17 --allow-unauthenticated"},
		"travessia":                {"postgresql-../17"},
		"extensão fora da lista":   {"postgresql-17-plpython3u"},
		"extensão sem sufixo":      {"postgresql-17-postgis"},
		"pacote com versão":        {"postgresql-17=17.0-1"},
		"valkey com versão":        {"valkey-server=8.0"},
		"valkey-tools solto":       {"valkey-tools"},
		"nova linha":               {"postgresql-17\n"},
		"maiúsculas":               {"PostgreSQL-17"},
		"permitido junto de outro": {"postgresql-17", "postgresql-17-evil"},
	} {
		if err := r.InstallPackages(context.Background(), io.Discard, names); err == nil || !strings.Contains(err.Error(), "recusou") {
			t.Errorf("%s: deveria ser recusado: %v", name, err)
		}
	}
	if len(n.pkgs) != allowed {
		t.Errorf("nada recusado pode chegar ao servidor: %v", n.pkgs[allowed:])
	}
}
