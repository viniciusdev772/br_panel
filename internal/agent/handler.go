// Package agent is the small process that runs on every other server (docs/adr/0010). It dials the
// panel, keeps a multiplexed tunnel open and serves this machine as a node.Node over it.
//
// The panel already has root on every server it manages, so the policy here is defense in depth,
// not the security boundary: it only touches BR Panel units and the folders the panel uses, so a
// bug or a confused request on the panel side cannot reach the rest of the machine.
package agent

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/viniciusdev772/br_panel/internal/node"
)

// Policy limits what the panel may ask of this server.
type Policy struct {
	// Roots are the folders files may be written to and removed from (the panel's data folder and
	// the systemd unit folder, as the panel sent them when the server joined).
	Roots []string
	// Hello is what the agent says about itself.
	Hello node.Hello
}

// unitRe matches the units the panel creates: brpanel-<app>, brpanelr<k>-<app>, brpaneldb-<db>.
var unitRe = regexp.MustCompile(`^brpanel(r[0-9]{1,3}|db)?-[a-z0-9][a-z0-9-]{0,62}(\.service)?$`)

func unitsOK(units []string) error {
	if len(units) == 0 || len(units) > 128 {
		return errors.New("lista de units inválida")
	}
	for _, u := range units {
		if !unitRe.MatchString(u) {
			return fmt.Errorf("unit fora do BR Panel: %q", u)
		}
	}
	return nil
}

// systemctlOK accepts the few verbs the runtime uses, on BR Panel units only.
func systemctlOK(args []string) error {
	if len(args) == 0 {
		return errors.New("comando vazio")
	}
	switch args[0] {
	case "daemon-reload":
		if len(args) != 1 {
			return errors.New("daemon-reload não leva argumentos")
		}
		return nil
	case "enable", "disable", "start", "stop", "restart", "reset-failed":
	default:
		return fmt.Errorf("systemctl %s não é permitido", args[0])
	}
	var units []string
	for _, a := range args[1:] {
		if a == "--now" {
			continue
		}
		units = append(units, a)
	}
	return unitsOK(units)
}

// pathOK reports whether p is absolute, clean and inside one of the roots.
func (p Policy) pathOK(path string) bool {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return false
	}
	for _, r := range p.Roots {
		if r != "" && r != "/" && strings.HasPrefix(path, filepath.Clean(r)+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

const maxBody = 32 << 20 // unit, env and config files are small; this bounds a bad request

// Handler serves n under the routes of node/wire.go.
func Handler(n node.Node, p Policy) http.Handler {
	mux := http.NewServeMux()
	route := func(path string, h func(w http.ResponseWriter, r *http.Request) (any, error)) {
		mux.HandleFunc("POST "+path, func(w http.ResponseWriter, r *http.Request) {
			r.Body = http.MaxBytesReader(w, r.Body, maxBody)
			out, err := h(w, r)
			if err != nil {
				http.Error(w, err.Error(), http.StatusForbidden)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(out)
		})
	}
	decode := func(r *http.Request, v any) error {
		if err := json.NewDecoder(r.Body).Decode(v); err != nil && !errors.Is(err, io.EOF) {
			return errors.New("pedido inválido")
		}
		return nil
	}
	fail := func(err error) node.Reply {
		if err == nil {
			return node.Reply{}
		}
		return node.Reply{Err: err.Error(), NotExist: errors.Is(err, fs.ErrNotExist)}
	}

	route(node.PathHello, func(http.ResponseWriter, *http.Request) (any, error) { return p.Hello, nil })
	route(node.PathSystemctl, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		var in node.Args
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		if err := systemctlOK(in.Args); err != nil {
			return nil, err
		}
		var out strings.Builder
		err := n.Systemctl(r.Context(), &out, in.Args...)
		rep := fail(err)
		rep.Out = out.String()
		return rep, nil
	})
	route(node.PathCtl, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		var in node.Args
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		if err := systemctlOK(in.Args); err != nil {
			return nil, err
		}
		out, err := n.Ctl(in.Args...)
		rep := fail(err)
		rep.Out = out
		return rep, nil
	})
	route(node.PathState, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		var in node.Units
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		if err := unitsOK(in.Units); err != nil {
			return nil, err
		}
		return node.Reply{Out: n.UnitsState(in.Units)}, nil
	})
	route(node.PathInfo, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		var in node.Units
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		if err := unitsOK(in.Units); err != nil {
			return nil, err
		}
		return node.InfoReply{Info: n.UnitsInfo(in.Units)}, nil
	})
	route(node.PathJournal, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		var in node.Units
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		if err := unitsOK(in.Units); err != nil {
			return nil, err
		}
		lines := min(max(in.Lines, 1), 5000)
		return node.Reply{Out: n.Journal(in.Units, lines)}, nil
	})
	file := func(r *http.Request) (node.File, error) {
		var in node.File
		if err := decode(r, &in); err != nil {
			return in, err
		}
		if !p.pathOK(in.Path) {
			return in, fmt.Errorf("caminho fora das pastas do BR Panel: %q", in.Path)
		}
		return in, nil
	}
	route(node.PathWrite, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		in, err := file(r)
		if err != nil {
			return nil, err
		}
		perm := fs.FileMode(in.Perm).Perm()
		if perm == 0 {
			perm = 0o600
		}
		return fail(n.WriteFile(in.Path, in.Data, perm)), nil
	})
	route(node.PathRemove, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		in, err := file(r)
		if err != nil {
			return nil, err
		}
		return fail(n.Remove(in.Path)), nil
	})
	route(node.PathExists, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		in, err := file(r)
		if err != nil {
			return nil, err
		}
		return node.Reply{OK: n.Exists(in.Path)}, nil
	})
	route(node.PathListening, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		var in node.Port
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		if in.Port < 1 || in.Port > 65535 {
			return nil, errors.New("porta inválida")
		}
		timeout := min(max(time.Duration(in.TimeoutMS)*time.Millisecond, 0), 2*time.Minute)
		return node.Reply{OK: n.Listening(r.Context(), in.Port, timeout)}, nil
	})
	route(node.PathHost, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		var in node.HostReq
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		dir := "/"
		if p.pathOK(in.DataDir) || p.isRoot(in.DataDir) {
			dir = in.DataDir
		}
		return n.Host(dir), nil
	})
	return mux
}

func (p Policy) isRoot(path string) bool {
	for _, r := range p.Roots {
		if r != "" && filepath.Clean(r) == path {
			return true
		}
	}
	return false
}
