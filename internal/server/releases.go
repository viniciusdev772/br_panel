package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/viniciusdev772/br_panel/internal/cli"
	"github.com/viniciusdev772/br_panel/internal/store"
)

// Console limits (design 3.17): the server's WriteTimeout is 30 s and the CLI's HTTP client
// gives up at 2 minutes, so a command gets 100 s and 256 KiB of output.
const (
	maxConsoleCmd   = 2000
	maxConsoleBytes = 256 << 10
)

// execTimeout is how long one console command may run; a variable so tests do not wait.
var execTimeout = 100 * time.Second

// releaseInfo describes a release for the API. A compose release has no image of its own (its
// model is the artifact), so it can be reverted to without one, like the page offers.
func releaseInfo(r store.Release, compose bool) cli.ReleaseInfo {
	info := cli.ReleaseInfo{Seq: r.Seq, Created: r.Created.Format(time.RFC3339), Reason: r.Reason, CommitMsg: r.CommitMsg,
		Status: r.Status, Image: r.Image, Active: r.Status == store.ReleaseActive, Error: r.Error,
		CanRollback: r.Status == store.ReleaseRetired && (r.Image != "" || compose)}
	if len(r.Commit) >= 7 {
		info.Commit = r.Commit[:7]
	}
	return info
}

// handleAPIReleases lists the versions of a Docker app, newest first.
func (s *Server) handleAPIReleases(w http.ResponseWriter, r *http.Request) {
	a, ok := s.appFor(w, r)
	if !ok {
		return
	}
	out := []cli.ReleaseInfo{}
	if a.IsDocker() {
		for _, rel := range s.store.ListReleases(a.Name, 0) {
			out = append(out, releaseInfo(rel, a.Docker.Source == "compose"))
		}
	}
	writeJSON(w, out)
}

func versionsFlash(w http.ResponseWriter, r *http.Request, app, msg string) {
	http.Redirect(w, r, "/apps/"+app+"?msg="+url.QueryEscape(msg)+"#versoes", http.StatusSeeOther)
}

// handleRollback activates an earlier version again (POST /apps/{name}/rollback, field seq).
func (s *Server) handleRollback(w http.ResponseWriter, r *http.Request) {
	a, ok := s.appFor(w, r)
	if !ok {
		return
	}
	seq, err := strconv.Atoi(strings.TrimSpace(r.PostFormValue("seq")))
	if err != nil || seq < 1 {
		versionsFlash(w, r, a.Name, "Falha: informe o número da versão")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	if _, err := s.dep.CheckRollback(ctx, a, seq); err != nil {
		versionsFlash(w, r, a.Name, "Falha: "+err.Error())
		return
	}
	if !s.dep.Rollback(a.Name, seq) {
		versionsFlash(w, r, a.Name, "Já existe um deploy em andamento.")
		return
	}
	s.store.AddEvent("app", a.Name, fmt.Sprintf("Rollback para a versão v%d pedido", seq))
	http.Redirect(w, r, "/apps/"+a.Name+"?msg="+url.QueryEscape(fmt.Sprintf("Voltando para a versão v%d: a imagem antiga sobe ao lado da atual e só assume depois de ficar saudável.", seq)), http.StatusSeeOther)
}

// handleReleaseDelete drops a finished version and its image (POST /apps/{name}/release-delete).
func (s *Server) handleReleaseDelete(w http.ResponseWriter, r *http.Request) {
	a, ok := s.appFor(w, r)
	if !ok {
		return
	}
	seq, err := strconv.Atoi(strings.TrimSpace(r.PostFormValue("seq")))
	if err != nil || seq < 1 {
		versionsFlash(w, r, a.Name, "Falha: informe o número da versão")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	if err := s.dep.DeleteRelease(ctx, a, seq); err != nil {
		versionsFlash(w, r, a.Name, "Falha: "+err.Error())
		return
	}
	versionsFlash(w, r, a.Name, fmt.Sprintf("Versão v%d removida.", seq))
}

// capWriter streams to the client, flushing every chunk, and stops after limit bytes (it keeps
// accepting writes so the process is not blocked by a full pipe).
type capWriter struct {
	mu        sync.Mutex
	w         http.ResponseWriter
	rc        *http.ResponseController
	n, limit  int
	truncated bool
}

func (c *capWriter) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	total := len(p)
	if room := c.limit - c.n; total > room {
		c.truncated = true
		p = p[:max(room, 0)]
	}
	if len(p) > 0 {
		if _, err := c.w.Write(p); err != nil {
			return total, nil // the client went away; the context cancel stops the process
		}
		c.n += len(p)
		_ = c.rc.Flush()
	}
	if c.truncated {
		c.n = c.limit
	}
	return total, nil
}

var (
	reKeyValue = regexp.MustCompile(`([A-Za-z_][A-Za-z0-9_]*)=\S+`)
	reURLCreds = regexp.MustCompile(`://[^/\s:@]+:[^/\s@]*@`)
)

// maskCommand is the command as the audit trail may show it: anything that looks like KEY=value
// or user:password@ is hidden, and only the first 40 characters are kept.
func maskCommand(cmd string) string {
	cmd = reURLCreds.ReplaceAllString(cmd, "://***@")
	cmd = reKeyValue.ReplaceAllString(cmd, "$1=***")
	cmd = strings.Join(strings.Fields(cmd), " ")
	if r := []rune(cmd); len(r) > 40 {
		cmd = string(r[:40]) + "…"
	}
	return cmd
}

// handleExec runs one command in a container of the app and streams its output as plain text; the
// last line is "[exit N]" (POST /apps/{name}/exec: cmd, instance, argv).
func (s *Server) handleExec(w http.ResponseWriter, r *http.Request) {
	a, ok := s.appFor(w, r)
	if !ok {
		return
	}
	bad := func(code int, msg string) {
		if viaCLI(r) { // the CLI client reads {"error"} on 422
			writeJSONStatus(w, code, map[string]string{"error": msg})
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(code)
		_, _ = fmt.Fprintln(w, msg)
	}
	if !a.IsDocker() {
		bad(http.StatusUnprocessableEntity, "o console está disponível só para apps Docker")
		return
	}
	cmd := strings.TrimSpace(strings.ReplaceAll(r.PostFormValue("cmd"), "\r\n", "\n"))
	switch {
	case cmd == "":
		bad(http.StatusUnprocessableEntity, "informe o comando")
		return
	case len([]rune(cmd)) > maxConsoleCmd:
		bad(http.StatusUnprocessableEntity, fmt.Sprintf("o comando passa de %d caracteres", maxConsoleCmd))
		return
	case strings.ContainsRune(cmd, 0):
		bad(http.StatusUnprocessableEntity, "o comando tem caracteres inválidos")
		return
	}
	instance := 0
	if v := strings.TrimSpace(r.PostFormValue("instance")); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 || n > 63 {
			bad(http.StatusUnprocessableEntity, "a instância precisa ser um número de 0 a 63")
			return
		}
		instance = n
	}
	argv := []string{"sh", "-c", cmd}
	if v := r.PostFormValue("argv"); v == "on" || v == "1" || v == "true" {
		argv = strings.Fields(cmd)
	}

	ctx, cancel := context.WithTimeout(r.Context(), execTimeout)
	defer cancel()
	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Now().Add(execTimeout + 10*time.Second))
	h := w.Header()
	h.Set("Content-Type", "text/plain; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	out := &capWriter{w: w, rc: rc, limit: maxConsoleBytes}
	code, err := s.dep.Exec(ctx, a, instance, strings.TrimSpace(r.PostFormValue("service")), argv, out)
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		fmt.Fprintf(w, "\n[tempo esgotado depois de %d s: o processo foi encerrado]\n", int(execTimeout/time.Second))
		code = 124
	case err != nil && ctx.Err() == nil:
		fmt.Fprintf(w, "\nErro: %s\n", err.Error())
		code = 126
	case err != nil:
		code = 130 // the client left: nothing to write to
	}
	if out.truncated {
		fmt.Fprintf(w, "\n[saída cortada em %d KiB]\n", maxConsoleBytes>>10)
	}
	fmt.Fprintf(w, "\n[exit %d]\n", code)
	_ = rc.Flush()
	s.store.AddEvent("console", a.Name, fmt.Sprintf("Console: instância %d, saída %d: %s", instance, code, maskCommand(cmd)))
}
