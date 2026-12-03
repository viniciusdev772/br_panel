package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"

	"github.com/viniciusdev772/br_panel/internal/cli"
)

// The new interface (ADR 0009) talks to the same handlers as the classic pages and the CLI. It marks
// every request with "Accept: application/json"; jsonAPI then turns what the handlers already do
// (303 with ?msg=, re-rendered page with an error, http.Error) into JSON with a real status code, so
// no business rule exists only for one of the three doors.

// result is the answer to an action asked for in JSON.
type result struct {
	OK       bool   `json:"ok"`
	Message  string `json:"message,omitempty"`  // what happened, in Portuguese
	Error    string `json:"error,omitempty"`    // why it did not happen
	Location string `json:"location,omitempty"` // where the classic page would go next (path and #tab)
	Token    string `json:"token,omitempty"`    // a secret shown once (API token)
}

// wantsJSON reports whether the request comes from the new interface. CLI requests keep their own
// contract (redirects read by the client), so they are left alone.
func wantsJSON(r *http.Request) bool {
	return !viaCLI(r) && strings.Contains(r.Header.Get("Accept"), "application/json")
}

// jsonAPI wraps the response of JSON requests; everything else passes through untouched.
func jsonAPI(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.Header.Get("Accept"), "application/json") {
			next.ServeHTTP(w, r)
			return
		}
		jw := &jsonWriter{ResponseWriter: w}
		next.ServeHTTP(jw, r)
		jw.finish()
	})
}

// jsonWriter converts redirects and plain-text errors into results. Successful bodies (JSON reads,
// logs, streams) are written as they come.
type jsonWriter struct {
	http.ResponseWriter
	wrote   bool
	swallow bool          // a result was already written; drop the handler's own body
	errBuf  *bytes.Buffer // collecting a plain-text error to send as a result at the end
	errCode int
}

func (j *jsonWriter) WriteHeader(code int) {
	if j.wrote {
		return
	}
	j.wrote = true
	h := j.Header()
	if code >= 300 && code < 400 && h.Get("Location") != "" {
		status, res := redirectResult(h.Get("Location"))
		h.Del("Location")
		j.writeResult(status, res)
		j.swallow = true
		return
	}
	if code >= 400 && strings.HasPrefix(h.Get("Content-Type"), "text/plain") {
		j.errBuf, j.errCode = &bytes.Buffer{}, code
		return
	}
	j.ResponseWriter.WriteHeader(code)
}

func (j *jsonWriter) Write(b []byte) (int, error) {
	if !j.wrote {
		j.WriteHeader(http.StatusOK)
	}
	switch {
	case j.swallow:
		return len(b), nil
	case j.errBuf != nil:
		if j.errBuf.Len() < 4<<10 {
			j.errBuf.Write(b)
		}
		return len(b), nil
	}
	return j.ResponseWriter.Write(b)
}

// Flush keeps streaming handlers (deploy events, console) working through the wrapper.
func (j *jsonWriter) Flush() {
	if j.swallow || j.errBuf != nil {
		return
	}
	if f, ok := j.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// Unwrap lets http.ResponseController reach the connection (write deadlines of streams).
func (j *jsonWriter) Unwrap() http.ResponseWriter { return j.ResponseWriter }

func (j *jsonWriter) finish() {
	if j.errBuf == nil {
		return
	}
	msg := strings.TrimSpace(j.errBuf.String())
	if msg == "" {
		msg = http.StatusText(j.errCode)
	}
	j.errBuf = nil
	j.writeResult(j.errCode, result{Error: msg})
	j.swallow = true
}

func (j *jsonWriter) writeResult(status int, res result) {
	h := j.Header()
	h.Del("Content-Length")
	h.Set("Content-Type", "application/json")
	j.ResponseWriter.WriteHeader(status)
	_ = json.NewEncoder(j.ResponseWriter).Encode(res)
}

// redirectResult reads the outcome a handler put in its redirect.
func redirectResult(loc string) (int, result) {
	u, err := url.Parse(loc)
	if err != nil {
		return http.StatusOK, result{OK: true, Location: loc}
	}
	switch u.Path {
	case "/login", "/login/":
		return http.StatusUnauthorized, result{Error: "Sua sessão terminou. Entre de novo.", Location: "/login"}
	case "/setup", "/setup/":
		return http.StatusConflict, result{Error: "Conclua a configuração inicial do painel.", Location: "/setup"}
	}
	msg := u.Query().Get("msg")
	next := u.Path
	if u.IsAbs() { // GitHub and other external steps keep their full address
		next = loc
	} else if u.Fragment != "" {
		next += "#" + u.Fragment
	}
	if cli.FailedMessage(msg) {
		return http.StatusUnprocessableEntity, result{Error: msg, Location: next}
	}
	return http.StatusOK, result{OK: true, Message: msg, Location: next}
}

// renderJSON answers a JSON request that reached render: a validation error on a form, or a page
// that only shows a message.
func renderJSON(w http.ResponseWriter, p page) {
	res := result{OK: p.Error == "", Error: p.Error, Message: p.Flash, Token: p.NewToken}
	if jw, ok := w.(*jsonWriter); ok && !jw.wrote && p.Error != "" {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnprocessableEntity)
	}
	writeJSON(w, res)
}

// csrfFrom reads the CSRF token from the header the new interface sends, or from the form field the
// classic pages and the CLI use.
func csrfFrom(r *http.Request) string {
	if t := r.Header.Get("X-CSRF-Token"); t != "" {
		return t
	}
	return r.PostFormValue("csrf")
}

// sessionInfo tells the new interface where it stands before it shows anything.
type sessionInfo struct {
	Configured    bool   `json:"configured"`
	Authenticated bool   `json:"authenticated"`
	User          string `json:"user,omitempty"`
	CSRF          string `json:"csrf,omitempty"`
	AIReady       bool   `json:"aiReady"`
}

// handleSession is public: before login it only says whether the panel is configured.
func (s *Server) handleSession(w http.ResponseWriter, r *http.Request) {
	info := sessionInfo{Configured: s.configured.Load()}
	if csrf, ok := s.auth.Session(r); ok {
		set := s.settings()
		info.Authenticated, info.CSRF, info.User = true, csrf, set.AdminUser
		info.AIReady = set.AIModel != ""
	}
	writeJSON(w, info)
}
