package server

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/viniciusdev772/br_panel/internal/dbengine"
	"github.com/viniciusdev772/br_panel/internal/validate"
)

// PgBouncer and point-in-time recovery of a PostgreSQL database (internal/dbengine/pool.go and
// pitr.go). The POST routes follow the other database actions: protected(), a redirect that
// carries the message. The GET routes are read only and carry no secret except the pooler URL,
// which only leaves through .../pool/secrets.

func (s *Server) dbBack(w http.ResponseWriter, r *http.Request, name, msg, tab string) {
	http.Redirect(w, r, "/databases/"+name+"?msg="+url.QueryEscape(msg)+"#"+tab, http.StatusSeeOther)
}

// handleDBPool turns the pooler on or off: POST /databases/{name}/pool, enabled=on|off.
func (s *Server) handleDBPool(w http.ResponseWriter, r *http.Request) {
	d, ok := s.dbFor(w, r)
	if !ok {
		return
	}
	if err := checkDatabaseNodeUnchanged(r, d); err != nil {
		s.dbBack(w, r, d.Name, "Falha: "+err.Error(), "configuracoes")
		return
	}
	if r.PostFormValue("enabled") == "on" {
		if err := s.dbm.EnablePool(d.Name); err != nil {
			s.dbBack(w, r, d.Name, "Falha: "+err.Error(), "configuracoes")
			return
		}
		s.dbBack(w, r, d.Name, "Ligando o pooler: leva alguns instantes. Depois use ${{"+d.Name+".POOL_URL}} nas apps.", "configuracoes")
		return
	}
	if err := s.dbm.DisablePool(d.Name); err != nil {
		s.dbBack(w, r, d.Name, "Falha: "+err.Error(), "configuracoes")
		return
	}
	msg := "Pooler desligado."
	if used := s.appsUsingVar(d.Name, "POOL_URL", "POOL_HOST", "POOL_PORT", "DATABASE_POOL_URL"); len(used) > 0 {
		msg += " Estas apps ainda usam o pooler e precisam trocar para ${{" + d.Name + ".URL}}: " + strings.Join(used, ", ") + "."
	}
	s.dbBack(w, r, d.Name, msg, "configuracoes")
}

// appsUsingVar lists the apps whose variables mention ${{db.<one of vars>}}.
func (s *Server) appsUsingVar(db string, vars ...string) []string {
	var out []string
	for _, a := range s.store.List() {
		for _, v := range vars {
			if strings.Contains(a.Env, "."+v+"}}") && strings.Contains(a.Env, "${{"+db+".") {
				out = append(out, a.Name)
				break
			}
		}
	}
	return out
}

// handleDBPITR turns recovery on or off: POST /databases/{name}/pitr, enabled=on|off,
// destination (the S3 destination, empty = the database's own) and retention (full backups kept).
func (s *Server) handleDBPITR(w http.ResponseWriter, r *http.Request) {
	d, ok := s.dbFor(w, r)
	if !ok {
		return
	}
	if err := checkDatabaseNodeUnchanged(r, d); err != nil {
		s.dbBack(w, r, d.Name, "Falha: "+err.Error(), "backups")
		return
	}
	if r.PostFormValue("enabled") != "on" {
		if err := s.dbm.DisablePITR(d.Name); err != nil {
			s.dbBack(w, r, d.Name, "Falha: "+err.Error(), "backups")
			return
		}
		s.dbBack(w, r, d.Name, "Recuperação desligada. O histórico no S3 foi mantido.", "backups")
		return
	}
	dest := strings.TrimSpace(r.PostFormValue("destination"))
	if dest != "" && validate.Name(dest) != nil {
		s.dbBack(w, r, d.Name, "Falha: nome de destino inválido", "backups")
		return
	}
	retention := 0
	if v := strings.TrimSpace(r.PostFormValue("retention")); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			s.dbBack(w, r, d.Name, "Falha: a quantidade de backups completos deve ser um número", "backups")
			return
		}
		retention = n
	}
	if err := s.dbm.EnablePITR(d.Name, dest, retention); err != nil {
		s.dbBack(w, r, d.Name, "Falha: "+err.Error(), "backups")
		return
	}
	s.dbBack(w, r, d.Name, "Ligando a recuperação até uma data e hora: o banco reinicia uma vez e o primeiro backup completo roda em segundo plano.", "backups")
}

// handleDBPITRRestore recovers to a moment: POST /databases/{name}/pitr/restore with target (date
// and time with zone), mode=new|replace (default new), new_name and, for replace, confirm=on.
func (s *Server) handleDBPITRRestore(w http.ResponseWriter, r *http.Request) {
	d, ok := s.dbFor(w, r)
	if !ok {
		return
	}
	replace := false
	switch r.PostFormValue("mode") {
	case "", "new":
	case "replace":
		replace = true
		if r.PostFormValue("confirm") != "on" {
			s.dbBack(w, r, d.Name, "Falha: recuperar no próprio banco substitui os dados atuais; confirme para continuar", "backups")
			return
		}
	default:
		s.dbBack(w, r, d.Name, "Falha: modo inválido (use new ou replace)", "backups")
		return
	}
	newName := strings.TrimSpace(r.PostFormValue("new_name"))
	if newName != "" && validate.Name(newName) != nil {
		s.dbBack(w, r, d.Name, "Falha: nome do banco novo inválido", "backups")
		return
	}
	got, err := s.dbm.RestorePITR(d.Name, r.PostFormValue("target"), dbengine.RestoreOpts{Replace: replace, NewName: newName})
	if err != nil {
		s.dbBack(w, r, d.Name, "Falha: "+err.Error(), "backups")
		return
	}
	if replace {
		s.dbBack(w, r, d.Name, "Recuperação iniciada no próprio banco. Se algo der errado, os dados de antes voltam sozinhos.", "backups")
		return
	}
	s.dbBack(w, r, got, "Recuperação iniciada no banco novo "+got+"; o original não foi tocado.", "conectar")
}

// handleAPIDBPool answers GET /api/v1/databases/{name}/pool.
func (s *Server) handleAPIDBPool(w http.ResponseWriter, r *http.Request) {
	d, ok := s.dbFor(w, r)
	if !ok {
		return
	}
	writeJSON(w, s.dbm.PoolInfo(d))
}

// handleAPIDBPoolSecrets answers GET /api/v1/databases/{name}/pool/secrets: the pooler URL, which
// carries the password.
func (s *Server) handleAPIDBPoolSecrets(w http.ResponseWriter, r *http.Request) {
	d, ok := s.dbFor(w, r)
	if !ok {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, map[string]string{"url": s.dbm.PoolURL(d)})
}

// handleAPIDBPITR answers GET /api/v1/databases/{name}/pitr with the window that can be recovered.
func (s *Server) handleAPIDBPITR(w http.ResponseWriter, r *http.Request) {
	d, ok := s.dbFor(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 100*time.Second)
	defer cancel()
	writeJSON(w, s.dbm.PITRInfo(ctx, d))
}
