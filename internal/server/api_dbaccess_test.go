package server

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/viniciusdev772/br_panel/internal/store"
)

func dbAccessFixture(t *testing.T) (*Server, http.Handler, *http.Cookie) {
	t.Helper()
	s, h := newTestServer(t)
	c := setup(t, s, h, nil)
	if err := s.store.CreateDatabase(store.Database{Name: "pg", Kind: "postgres", Port: 5433, Username: "postgres", Password: "pw", DBName: "app"}); err != nil {
		t.Fatal(err)
	}
	s.store.SetDatabaseStatus("pg", store.DBReady)
	return s, h, c
}

func TestDBAccessRoutesNeedSessionAndCSRF(t *testing.T) {
	s, h, c := dbAccessFixture(t)
	posts := []string{"/databases/pg/clone", "/databases/pg/users", "/databases/pg/users/leitor/delete", "/databases/pg/users/leitor/password", "/databases/pg/public"}
	for _, p := range posts {
		if w := do(h, "POST", p, url.Values{}); w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/login" {
			t.Errorf("%s sem sessão: %d %s", p, w.Code, w.Header().Get("Location"))
		}
		if w := do(h, "POST", p, url.Values{}, c); w.Code != http.StatusForbidden {
			t.Errorf("%s sem CSRF: %d", p, w.Code)
		}
	}
	for _, p := range []string{"/api/v1/databases/pg/stats", "/api/v1/databases/pg/users", "/api/v1/databases/pg/access", "/api/v1/databases/pg/users/x/secrets"} {
		if w := do(h, "GET", p, nil); w.Code != http.StatusSeeOther {
			t.Errorf("%s sem sessão: %d", p, w.Code)
		}
	}
	if _, ok := s.store.GetDatabase("pg"); !ok {
		t.Fatal("o banco não pode sumir")
	}
}

func TestDBCloneRefusesMaliciousInput(t *testing.T) {
	s, h, c := dbAccessFixture(t)
	csrf := csrfOf(t, h, "", c)
	for name, f := range map[string]url.Values{
		"arquivo com ../":  {"new_name": {"copia"}, "backup": {"../../../etc/passwd"}},
		"arquivo com / ":   {"new_name": {"copia"}, "backup": {"x/20261030-153045.dump"}},
		"arquivo estranho": {"new_name": {"copia"}, "backup": {"20261030-153045.dump/../../x"}},
		"nome com ../":     {"new_name": {"../etc"}},
		"nome com ;":       {"new_name": {"a;rm -rf"}},
		"mesmo nome":       {"new_name": {"pg"}},
		"arquivo sumido":   {"new_name": {"copia"}, "backup": {"20261030-153045.dump"}},
	} {
		f.Set("csrf", csrf)
		w := do(h, "POST", "/databases/pg/clone", f, c)
		if !strings.Contains(w.Header().Get("Location"), "Falha") {
			t.Errorf("%s: deveria falhar: %d %s", name, w.Code, w.Header().Get("Location"))
		}
	}
	if n := len(s.store.ListDatabases()); n != 1 {
		t.Errorf("nenhuma recusa pode criar banco: %d", n)
	}
}

func TestDBUserAndAccessValidation(t *testing.T) {
	s, h, c := dbAccessFixture(t)
	csrf := csrfOf(t, h, "", c)
	for _, bad := range []string{"", "Maiúscula", "a-b", "x'; DROP ROLE postgres; --", `a"b`, "root", "postgres", "pg_monitor", "../x", strings.Repeat("a", 40)} {
		w := do(h, "POST", "/databases/pg/users", url.Values{"csrf": {csrf}, "user": {bad}, "access": {"leitura"}}, c)
		if w.Code != http.StatusUnprocessableEntity {
			t.Errorf("usuário %q deveria ser recusado: %d %s", bad, w.Code, w.Body.String())
		}
	}
	if w := do(h, "POST", "/databases/pg/users", url.Values{"csrf": {csrf}, "user": {"leitor"}, "access": {"admin"}}, c); w.Code != http.StatusUnprocessableEntity {
		t.Errorf("permissão inválida: %d", w.Code)
	}
	if w := do(h, "POST", "/databases/pg/users", url.Values{"csrf": {csrf}, "user": {"leitor"}, "access": {"leitura"}, "database": {`x"; DROP DATABASE app; --`}}, c); w.Code != http.StatusUnprocessableEntity {
		t.Errorf("banco com injeção: %d", w.Code)
	}
	if len(s.store.DBUsers("pg")) != 0 {
		t.Error("nenhuma recusa pode gravar usuário")
	}
	// external access: a list or the explicit confirmation is required, and the list is validated
	for name, f := range map[string]url.Values{
		"sem lista nem confirmação": {"public": {"on"}},
		"injeção no pg_hba":         {"public": {"on"}, "allowed_ips": {"1.2.3.4\nhost all all 0.0.0.0/0 trust"}},
		"faixa do mundo":            {"public": {"on"}, "allowed_ips": {"0.0.0.0/0"}},
		"lixo":                      {"public": {"on"}, "allowed_ips": {"não-é-ip"}},
		"tls inválido":              {"public": {"on"}, "any_ip": {"on"}, "tls": {"talvez"}},
	} {
		f.Set("csrf", csrf)
		w := do(h, "POST", "/databases/pg/public", f, c)
		if !strings.Contains(w.Header().Get("Location"), "Falha") {
			t.Errorf("%s: deveria falhar: %d %s", name, w.Code, w.Header().Get("Location"))
		}
	}
	if d, _ := s.store.GetDatabase("pg"); d.Public {
		t.Error("nenhuma recusa pode abrir o banco")
	}
}

func TestDBUsersReadHasNoSecrets(t *testing.T) {
	s, h, c := dbAccessFixture(t)
	st := s.store
	if err := st.AddDBUser(store.DBUser{DB: "pg", Name: "leitor", Access: "read", DBName: "app", Password: "senha-do-leitor"}); err != nil {
		t.Fatal(err)
	}
	w := do(h, "GET", "/api/v1/databases/pg/users", nil, c)
	if w.Code != http.StatusOK || strings.Contains(w.Body.String(), "senha-do-leitor") || !strings.Contains(w.Body.String(), "${{pg.users.leitor.URL}}") {
		t.Errorf("lista de usuários: %d %s", w.Code, w.Body.String())
	}
	w = do(h, "GET", "/api/v1/databases/pg/users/leitor/secrets", nil, c)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "senha-do-leitor") || w.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("segredos: %d %s %q", w.Code, w.Body.String(), w.Header().Get("Cache-Control"))
	}
	if w := do(h, "GET", "/api/v1/databases/pg/users/nao-existe/secrets", nil, c); w.Code != http.StatusNotFound {
		t.Errorf("usuário inexistente: %d", w.Code)
	}
}
