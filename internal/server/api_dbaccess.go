package server

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/viniciusdev772/br_panel/internal/dbengine"
	"github.com/viniciusdev772/br_panel/internal/validate"
)

// Clone, extra accounts, external access and statistics of a database. The actions are the same
// POST forms the CLI uses (CSRF through protected()); the reads never carry a password — an
// account's password leaves only in the answer that creates or resets it and in its /secrets.

// dbFail answers a failed action the way handleDBAction does (a "Falha:" message the JSON layer
// turns into a 422).
func dbFail(w http.ResponseWriter, r *http.Request, db, tab string, err error) {
	http.Redirect(w, r, "/databases/"+db+"?msg="+url.QueryEscape("Falha: "+err.Error())+"#"+tab, http.StatusSeeOther)
}

// handleDBClone answers POST /databases/{name}/clone: new_name and, optionally, backup (a file of
// the database's own backups, local or at its S3 destination).
func (s *Server) handleDBClone(w http.ResponseWriter, r *http.Request) {
	d, ok := s.dbFor(w, r)
	if !ok {
		return
	}
	newName := strings.TrimSpace(r.PostFormValue("new_name"))
	nd, err := s.dbm.Clone(d.Name, newName, strings.TrimSpace(r.PostFormValue("backup")))
	if err != nil {
		dbFail(w, r, d.Name, "backups", err)
		return
	}
	msg := "Clone iniciado: o banco " + nd.Name + " está sendo criado e recebe os dados de " + d.Name + " em seguida."
	http.Redirect(w, r, "/databases/"+nd.Name+"?msg="+url.QueryEscape(msg)+"#conectar", http.StatusSeeOther)
}

// handleDBUserAdd answers POST /databases/{name}/users: user, access (leitura|escrita) and,
// optionally, database. The generated password comes back once in "token".
func (s *Server) handleDBUserAdd(w http.ResponseWriter, r *http.Request) {
	d, ok := s.dbFor(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Minute)
	defer cancel()
	u, err := s.dbm.CreateUser(ctx, d.Name, strings.TrimSpace(r.PostFormValue("user")), r.PostFormValue("access"), strings.TrimSpace(r.PostFormValue("database")))
	if err != nil {
		w.WriteHeader(http.StatusUnprocessableEntity)
		s.render(w, r, page{Error: err.Error()})
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	s.render(w, r, page{Flash: "Usuário " + u.Name + " criado (" + dbengine.AccessLabel(u.Access) + " em " + u.DBName +
		"). Copie a senha agora; para ver de novo use \"mostrar\". Nas apps: " + dbengine.UserRef(d.Name, u.Name, "URL"), NewToken: u.Password})
}

// handleDBUserDelete answers POST /databases/{name}/users/{user}/delete.
func (s *Server) handleDBUserDelete(w http.ResponseWriter, r *http.Request) {
	d, ok := s.dbFor(w, r)
	if !ok {
		return
	}
	user := r.PathValue("user")
	if dbengine.ValidUserName(user) != nil {
		http.NotFound(w, r)
		return
	}
	if err := s.dbm.DeleteUser(r.Context(), d.Name, user); err != nil {
		dbFail(w, r, d.Name, "conectar", err)
		return
	}
	msg := "Usuário " + user + " removido."
	if used := s.appsUsingUser(d.Name, user); len(used) > 0 {
		msg += " Atenção: ainda o usam: " + strings.Join(used, ", ") + "."
	}
	http.Redirect(w, r, "/databases/"+d.Name+"?msg="+url.QueryEscape(msg)+"#conectar", http.StatusSeeOther)
}

// handleDBUserPassword answers POST /databases/{name}/users/{user}/password with a new password.
func (s *Server) handleDBUserPassword(w http.ResponseWriter, r *http.Request) {
	d, ok := s.dbFor(w, r)
	if !ok {
		return
	}
	user := r.PathValue("user")
	if dbengine.ValidUserName(user) != nil {
		http.NotFound(w, r)
		return
	}
	u, err := s.dbm.ResetUserPassword(r.Context(), d.Name, user)
	if err != nil {
		w.WriteHeader(http.StatusUnprocessableEntity)
		s.render(w, r, page{Error: err.Error()})
		return
	}
	msg := "Nova senha do usuário " + u.Name + "."
	if used := s.appsUsingUser(d.Name, u.Name); len(used) > 0 {
		msg += " Faça um novo deploy de: " + strings.Join(used, ", ") + "."
	}
	w.Header().Set("Cache-Control", "no-store")
	s.render(w, r, page{Flash: msg + " Copie agora.", NewToken: u.Password})
}

// appsUsingUser lists the apps whose variables reference an extra account.
func (s *Server) appsUsingUser(db, user string) []string {
	needle := db + ".users." + user + "."
	var out []string
	for _, a := range s.store.List() {
		if strings.Contains(a.Env, needle) {
			out = append(out, a.Name)
		}
	}
	return out
}

// handleDBPublic answers POST /databases/{name}/public: public=on turns external access on with
// allowed_ips (and/or any_ip=on to confirm "qualquer IP"), tls (on|off, default on when the
// engine has it) and tls_required=on (MySQL/MariaDB: also for local TCP clients).
func (s *Server) handleDBPublic(w http.ResponseWriter, r *http.Request) {
	d, ok := s.dbFor(w, r)
	if !ok {
		return
	}
	if err := checkDatabaseNodeUnchanged(r, d); err != nil {
		dbFail(w, r, d.Name, "configuracoes", err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
	defer cancel()
	err := s.dbm.SetAccess(ctx, d.Name, dbengine.AccessOpts{
		Public: r.PostFormValue("public") == "on", AllowedIPs: strings.Join(r.PostForm["allowed_ips"], "\n"),
		AnyIP: r.PostFormValue("any_ip") == "on", TLS: strings.TrimSpace(r.PostFormValue("tls")),
		TLSRequired: r.PostFormValue("tls_required") == "on",
	})
	if err != nil {
		dbFail(w, r, d.Name, "configuracoes", err)
		return
	}
	http.Redirect(w, r, "/databases/"+d.Name+"?msg="+url.QueryEscape("Acesso externo atualizado.")+"#configuracoes", http.StatusSeeOther)
}

// ---- reads ----

type dbUserView struct {
	Name        string   `json:"name"`
	Access      string   `json:"access"` // read | write
	AccessLabel string   `json:"access_label"`
	Database    string   `json:"database"`
	Created     string   `json:"created"`
	Refs        []string `json:"refs"`
}

func userRefs(db, user string) []string {
	return []string{dbengine.UserRef(db, user, "URL"), dbengine.UserRef(db, user, "PASSWORD")}
}

// handleAPIDBUsers answers GET /api/v1/databases/{name}/users.
func (s *Server) handleAPIDBUsers(w http.ResponseWriter, r *http.Request) {
	d, ok := s.dbFor(w, r)
	if !ok {
		return
	}
	out := struct {
		Supported bool         `json:"supported"`
		Users     []dbUserView `json:"users"`
	}{Supported: dbengine.SupportsUsers(dbengine.Kind(d.Kind)), Users: []dbUserView{}}
	for _, u := range d.Users {
		out.Users = append(out.Users, dbUserView{Name: u.Name, Access: u.Access, AccessLabel: dbengine.AccessLabel(u.Access),
			Database: u.DBName, Created: u.Created.Format(time.RFC3339), Refs: userRefs(d.Name, u.Name)})
	}
	writeJSON(w, out)
}

// handleAPIDBUserSecrets answers GET /api/v1/databases/{name}/users/{user}/secrets: the password and
// the private connection string of one account. Never cached.
func (s *Server) handleAPIDBUserSecrets(w http.ResponseWriter, r *http.Request) {
	d, ok := s.dbFor(w, r)
	if !ok {
		return
	}
	u, ok := s.store.GetDBUser(d.Name, r.PathValue("user"))
	if !ok || validate.Name(d.Name) != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, map[string]string{"user": u.Name, "password": u.Password, "url": s.dbm.UserURL(d, u)})
}

// handleAPIDBAccess answers GET /api/v1/databases/{name}/access.
func (s *Server) handleAPIDBAccess(w http.ResponseWriter, r *http.Request) {
	d, ok := s.dbFor(w, r)
	if !ok {
		return
	}
	writeJSON(w, s.dbm.AccessOf(d))
}

// handleAPIDBStats answers GET /api/v1/databases/{name}/stats (cached for a few seconds).
func (s *Server) handleAPIDBStats(w http.ResponseWriter, r *http.Request) {
	d, ok := s.dbFor(w, r)
	if !ok {
		return
	}
	st, err := s.dbm.Stats(r.Context(), d.Name)
	if err != nil {
		writeJSONStatus(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	w.Header().Set("Cache-Control", "private, max-age=5")
	writeJSON(w, st)
}
