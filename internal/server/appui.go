package server

import (
	"crypto/sha256"
	"encoding/base64"
	"io/fs"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"sort"
	"strings"
)

// The new interface (docs/adr/0009) is a Next.js static export embedded in web/app and served from
// the root of the panel. Next's App Router puts its bootstrap data in inline <script> tags; instead of loosening
// script-src, every HTML file gets its own CSP listing the SHA-256 of exactly the inline scripts it
// carries, computed once at start.

// appDynamic are the resource pages built once as a template ("_") and served for any name.
var appDynamic = []string{"apps", "databases", "servers", "templates", "projects"}

type appUI struct {
	files assets            // path inside the export → file, gzip included
	csp   map[string]string // HTML path → its Content-Security-Policy
}

var inlineScript = regexp.MustCompile(`(?s)<script([^>]*)>(.*?)</script>`)

// ariaPressStyle is the one <style> element the interface creates at run time: React Aria's usePress
// (under every HeroUI button) adds it to <head> once. Its text is fixed, so its hash is allowed
// instead of 'unsafe-inline'. If an upgrade changes it, a browser check shows a
// CSP violation naming the new hash.
const ariaPressStyle = "@layer {\n  [data-react-aria-pressable] {\n    touch-action: pan-x pan-y pinch-zoom;\n  }\n}"

var ariaPressHash = func() string {
	sum := sha256.Sum256([]byte(ariaPressStyle))
	return "'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"
}()

// htmlCSP is the panel's policy plus the hashes of the inline scripts of one page.
func htmlCSP(html []byte) string {
	seen := map[string]bool{}
	var hashes []string
	for _, m := range inlineScript.FindAllSubmatch(html, -1) {
		if strings.Contains(string(m[1]), "src=") || len(m[2]) == 0 {
			continue
		}
		sum := sha256.Sum256(m[2])
		h := "'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"
		if !seen[h] {
			seen[h] = true
			hashes = append(hashes, h)
		}
	}
	sort.Strings(hashes)
	script := "'self'"
	if len(hashes) > 0 {
		script += " " + strings.Join(hashes, " ")
	}
	return "default-src 'self'; script-src " + script + "; style-src 'self' " + ariaPressHash + "; font-src 'self'; img-src 'self' data:; " +
		"connect-src 'self'; frame-ancestors 'none'; form-action 'self'; base-uri 'none'; object-src 'none'"
}

func loadAppUI(fsys fs.FS) (*appUI, error) {
	files, err := loadAssets(fsys)
	if err != nil {
		return nil, err
	}
	ui := &appUI{files: files, csp: map[string]string{}}
	for p, f := range files {
		switch path.Ext(p) {
		case ".html":
			ui.csp[p] = htmlCSP(f.body)
		case ".txt": // React Server Components payloads, fetched on client-side navigation
			f.ctype = "text/x-component"
			files[p] = f
		}
	}
	return ui, nil
}

// resolve maps a URL path under /app/ to a file of the export, or "" when there is none.
func (ui *appUI) resolve(rel string) string {
	rel = strings.TrimPrefix(path.Clean("/"+rel), "/")
	candidates := []string{rel}
	if rel == "" || rel == "." {
		candidates = []string{"index.html"}
	} else if path.Ext(rel) == "" {
		candidates = append(candidates, rel+"/index.html", rel+".html")
	}
	for _, c := range candidates {
		if _, ok := ui.files[c]; ok {
			return c
		}
	}
	// /app/apps/<name>/… is the page built for the placeholder name "_".
	if seg, rest, _ := strings.Cut(rel, "/"); rest != "" && path.Ext(rel) == "" {
		for _, d := range appDynamic {
			if seg != d {
				continue
			}
			name, sub, _ := strings.Cut(rest, "/")
			if name == "_" {
				break
			}
			p := d + "/_/index.html"
			if sub != "" {
				p = d + "/_/" + sub + "/index.html"
			}
			if _, ok := ui.files[p]; ok {
				return p
			}
		}
	}
	return ""
}

func (ui *appUI) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rel := strings.TrimPrefix(r.URL.Path, "/")
		name := ui.resolve(rel)
		status := http.StatusOK
		// Next's export uses trailing slashes (/settings/): without one its client router would
		// look for payloads in the wrong place.
		if strings.HasSuffix(name, "index.html") && name != "index.html" && !strings.HasSuffix(r.URL.Path, "/") {
			target := r.URL.Path + "/"
			if r.URL.RawQuery != "" {
				target += "?" + r.URL.RawQuery
			}
			http.Redirect(w, r, target, http.StatusPermanentRedirect)
			return
		}
		if name == "" {
			// A missing chunk or file is a real 404; a missing page shows the interface's own 404.
			if strings.HasPrefix(rel, "_next/") || path.Ext(rel) != "" {
				http.NotFound(w, r)
				return
			}
			name, status = "404.html", http.StatusNotFound
			if _, ok := ui.files[name]; !ok {
				http.NotFound(w, r)
				return
			}
		}
		f := ui.files[name]
		h := w.Header()
		h.Set("Content-Type", f.ctype)
		h.Set("Vary", "Accept-Encoding")
		if name == "setup/index.html" && r.URL.Query().Get("code") != "" {
			h.Set("Referrer-Policy", "no-referrer") // the install link carries the one-time code
		}
		if csp, ok := ui.csp[name]; ok {
			h.Set("Content-Security-Policy", csp)
		}
		if strings.HasPrefix(name, "_next/static/") { // file names carry their content hash
			h.Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			h.Set("Cache-Control", "no-cache")
			h.Set("ETag", `"`+f.ver+`"`)
			if status == http.StatusOK && r.Header.Get("If-None-Match") == h.Get("ETag") {
				w.WriteHeader(http.StatusNotModified)
				return
			}
		}
		body := f.encode(w, r)
		h.Set("Content-Length", itoa(len(body)))
		w.WriteHeader(status)
		if r.Method != http.MethodHead {
			_, _ = w.Write(body)
		}
	})
}

// redirectTo answers with a permanent redirect to a fixed page, keeping the query (?msg=…).
func redirectTo(to string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		target := to
		if r.URL.RawQuery != "" {
			target += "?" + r.URL.RawQuery
		}
		http.Redirect(w, r, target, http.StatusMovedPermanently)
	})
}

// handleEditRedirect: the app's edit form is now the settings tab of its page.
func handleEditRedirect(w http.ResponseWriter, r *http.Request) {
	http.Redirect(w, r, "/apps/"+url.PathEscape(r.PathValue("name"))+"/#configuracoes", http.StatusMovedPermanently)
}

// legacyRedirect sends the old /app/... addresses to the same page at the root.
func legacyRedirect(w http.ResponseWriter, r *http.Request) {
	target := strings.TrimPrefix(r.URL.Path, "/app")
	// Browsers read "/\host" (and "//host") as another site: a decoded %5C must not turn this
	// redirect into an open one.
	if target == "" || strings.ContainsRune(target, '\\') || strings.HasPrefix(target, "//") {
		target = "/"
	}
	if r.URL.RawQuery != "" {
		target += "?" + r.URL.RawQuery
	}
	http.Redirect(w, r, target, http.StatusMovedPermanently)
}
