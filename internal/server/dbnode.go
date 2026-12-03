package server

import (
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/viniciusdev772/br_panel/internal/dbengine"
	"github.com/viniciusdev772/br_panel/internal/node"
	"github.com/viniciusdev772/br_panel/internal/store"
	"github.com/viniciusdev772/br_panel/internal/validate"
)

// Bancos em outro servidor (docs/adr/0010): o servidor é o campo "node" do formulário de criação,
// com a mesma regra das apps ("" ou "local" é este servidor). Depois de criado o banco não muda de
// servidor.

// formDatabaseNode reads and validates the server of a new database: it must exist and be in the
// private network, and a Docker database never goes to another server.
func (s *Server) formDatabaseNode(r *http.Request, runtime string) (string, error) {
	v := strings.TrimSpace(r.PostFormValue("node"))
	if v == "" || v == node.LocalName {
		return "", nil
	}
	if validate.Name(v) != nil {
		return "", errors.New("servidor inválido")
	}
	if runtime == store.RuntimeDocker {
		return "", dbengine.ErrRemoteDocker
	}
	n, ok := s.store.GetNode(v)
	if !ok {
		return "", fmt.Errorf("o servidor %q não existe; veja a lista em Servidores", v)
	}
	if n.WGIP == "" || n.WGPubKey == "" {
		return "", fmt.Errorf("o servidor %q ainda não entrou na rede privada (WireGuard); o banco só escuta nela", v)
	}
	if s.settings().DBUser == "" {
		return "", errors.New("publicar um banco em outro servidor exige o usuário dos bancos (Configurações)")
	}
	return v, nil
}

// checkDatabaseNodeUnchanged refuses a posted "node" that differs from where the database is.
func checkDatabaseNodeUnchanged(r *http.Request, d store.Database) error {
	_ = r.ParseForm() // idempotent; the CSRF check already did it
	if !r.PostForm.Has("node") {
		return nil
	}
	v := strings.TrimSpace(r.PostFormValue("node"))
	if v == node.LocalName {
		v = ""
	}
	if v != d.Node {
		return errors.New("o servidor de um banco não muda depois de criado; crie outro no servidor novo, copie os dados por backup e exclua este")
	}
	return nil
}
