package server

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/viniciusdev772/br_panel/internal/store"
	"github.com/viniciusdev772/br_panel/internal/templates"
	"github.com/viniciusdev772/br_panel/internal/validate"
)

// The screen of an emulator or remote desktop (templates.Screen: a VNC viewer the container serves
// on its main port) is shown inside the app page, through this proxy, at
// /tela/<app>/<token>/... The page and its WebSocket reach the container without a domain and
// without opening a port.
//
// The viewer is code from the image, so it must never act as the panel. Two things keep it apart:
//   - the response carries "Content-Security-Policy: sandbox" without allow-same-origin: the page
//     runs in an opaque origin, so it cannot read the panel's pages, its CSRF token or its storage,
//     and the session cookie (SameSite) does not follow its requests;
//   - the access is a signed, expiring token in the path (the viewer's relative URLs keep it), not
//     the session: GET /api/v1/apps/{name}/screen hands it to a logged-in person only.
//
// Cookies and Authorization never reach the container, and what it sets is dropped.

// screenTTL is how long a screen link works; the app page asks for a new one each time it opens.
const screenTTL = 12 * time.Hour

// screenCSP isolates the viewer (see above) and lets only the panel frame it.
const screenCSP = "sandbox allow-scripts allow-forms allow-pointer-lock allow-popups allow-downloads allow-modals; frame-ancestors 'self'"

type screenView struct {
	URL  string `json:"url"`
	Hint string `json:"hint,omitempty"`
}

// screenOf is the screen of a container app made from a template that has one.
func screenOf(a store.App) (*templates.Screen, bool) {
	if !a.IsDocker() {
		return nil, false
	}
	t, ok := appTemplate(a)
	if !ok || t.Screen == nil {
		return nil, false
	}
	return t.Screen, true
}

// screenToken signs app and the expiry: "<expiry base36>.<mac>".
func (s *Server) screenToken(app string, exp time.Time) string {
	e := strconv.FormatInt(exp.Unix(), 36)
	mac := hmac.New(sha256.New, s.screenKey)
	mac.Write([]byte("tela\x00" + app + "\x00" + e))
	return e + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil)[:18])
}

// screenTokenOK checks a token for app at now.
func (s *Server) screenTokenOK(app, tok string, now time.Time) bool {
	e, _, ok := strings.Cut(tok, ".")
	if !ok || len(tok) > 64 {
		return false
	}
	sec, err := strconv.ParseInt(e, 36, 64)
	if err != nil || now.Unix() > sec {
		return false
	}
	return hmac.Equal([]byte(tok), []byte(s.screenToken(app, time.Unix(sec, 0))))
}

// handleAPIAppScreen answers GET /api/v1/apps/{name}/screen: a fresh link to the app's screen.
func (s *Server) handleAPIAppScreen(w http.ResponseWriter, r *http.Request) {
	a, ok := s.appFor(w, r)
	if !ok {
		return
	}
	scr, ok := screenOf(a)
	if !ok {
		http.NotFound(w, r)
		return
	}
	tok := s.screenToken(a.Name, time.Now().Add(screenTTL))
	base := "tela/" + url.PathEscape(a.Name) + "/" + tok + "/"
	link := "/" + base + strings.ReplaceAll(scr.Path, templates.ScreenBase, base)
	if scr.PasswordKey != "" {
		// The viewer's own password, so the person does not type it (noVNC reads ?password=).
		if pairs, err := validate.ParseEnv(a.Env); err == nil {
			for _, kv := range pairs {
				if kv[0] == scr.PasswordKey && kv[1] != "" {
					link += "&password=" + url.QueryEscape(kv[1])
				}
			}
		}
	}
	writeJSON(w, screenView{URL: link, Hint: scr.Hint})
}

// handleScreenRoot sends /tela/<app>/<token> to the folder form: the viewer's relative addresses
// only resolve under a path that ends in "/".
func (s *Server) handleScreenRoot(w http.ResponseWriter, r *http.Request) {
	name, tok := r.PathValue("name"), r.PathValue("token")
	if validate.Name(name) != nil || !s.screenTokenOK(name, tok, time.Now()) {
		http.NotFound(w, r)
		return
	}
	http.Redirect(w, r, "/tela/"+name+"/"+tok+"/", http.StatusFound)
}

// handleScreen proxies GET /tela/<app>/<token>/... (and its WebSocket upgrade) to the container.
func (s *Server) handleScreen(w http.ResponseWriter, r *http.Request) {
	name, tok := r.PathValue("name"), r.PathValue("token")
	if validate.Name(name) != nil || !s.screenTokenOK(name, tok, time.Now()) {
		http.NotFound(w, r)
		return
	}
	a, ok := s.store.Get(name)
	if !ok {
		http.NotFound(w, r)
		return
	}
	if _, ok := screenOf(a); !ok {
		http.NotFound(w, r)
		return
	}
	addr := s.dep.InstanceAddr(a)
	prefix := "/tela/" + name + "/" + tok
	h := w.Header()
	h.Del("X-Frame-Options")
	h.Set("Content-Security-Policy", screenCSP)
	h.Set("Referrer-Policy", "no-referrer")
	// The sandboxed page has an opaque origin ("null"): its module scripts and fetches to this same
	// path are cross-origin. The token in the path is the access, so no credentials are involved.
	h.Set("Access-Control-Allow-Origin", "*")
	// The viewer keeps a WebSocket (and long polls) open: the 15 s / 30 s limits of the listener
	// would cut it. The token in the path is the access, and the proxy ends with the client.
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Time{})
	_ = rc.SetWriteDeadline(time.Time{})
	proxy := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.Out.URL.Scheme, pr.Out.URL.Host = "http", addr
			pr.Out.URL.Path = "/" + strings.TrimPrefix(strings.TrimPrefix(pr.In.URL.Path, prefix), "/")
			pr.Out.URL.RawPath = ""
			pr.Out.Host = addr
			for _, k := range []string{"Cookie", "Authorization", "Origin", "Referer", "X-Csrf-Token"} {
				pr.Out.Header.Del(k)
			}
		},
		ModifyResponse: func(res *http.Response) error {
			for _, k := range []string{"Set-Cookie", "X-Frame-Options", "Content-Security-Policy", "Access-Control-Allow-Origin",
				"Access-Control-Allow-Credentials", "Strict-Transport-Security",
				// These act on the panel's origin whatever the sandbox says: the first would log the
				// admin out (cookies, storage), the others would let the image set reporting and
				// isolation rules for the panel's address.
				"Clear-Site-Data", "Content-Security-Policy-Report-Only", "Report-To", "Reporting-Endpoints", "NEL",
				"Cross-Origin-Opener-Policy", "Cross-Origin-Embedder-Policy", "Service-Worker-Allowed"} {
				res.Header.Del(k)
			}
			// A redirect to "/x" inside the container means "/tela/<app>/<token>/x" here.
			if loc := res.Header.Get("Location"); strings.HasPrefix(loc, "/") && !strings.HasPrefix(loc, "//") {
				res.Header.Set("Location", prefix+loc)
			}
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte("A tela ainda não respondeu: o serviço pode estar ligando ou parado. Espere um pouco e recarregue."))
		},
		FlushInterval: -1, // the viewer streams (status updates, long polls)
	}
	proxy.ServeHTTP(w, r)
}
