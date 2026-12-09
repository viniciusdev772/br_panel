// Package agent is the small process that runs on every other server (docs/adr/0010). It dials the
// panel, keeps a multiplexed tunnel open and serves this machine as a node.Node over it.
//
// The panel already has root on every server it manages, so the policy here is defense in depth,
// not the security boundary: it only touches BR Panel units and the folders the panel uses, so a
// bug or a confused request on the panel side cannot reach the rest of the machine.
package agent

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/viniciusdev772/br_panel/internal/node"
	"github.com/viniciusdev772/br_panel/internal/validate"
)

// Policy limits what the panel may ask of this server.
type Policy struct {
	// Roots are the folders files may be written to and removed from (the panel's data folder and
	// the systemd unit folder, as the panel sent them when the server joined).
	Roots []string
	// Hello is what the agent says about itself.
	Hello node.Hello
	// PanelHost is the host this agent dials the panel at: a WireGuard endpoint sent as ":port"
	// means that host, which is known to reach the panel.
	PanelHost string
	// Update replaces this program by the panel's, when its SHA-256 is sha (see UpdateFunc); nil
	// refuses PathUpdate. The request never says where from or to: only the checksum.
	Update func(ctx context.Context, sha string) error
	// DockerSocket is the Docker daemon the panel may use through the agent ("" = /var/run/docker.sock).
	DockerSocket string
	// ProbeDial opens the connections of the container probe (nil = net.Dialer); a hook for tests.
	ProbeDial func(ctx context.Context, network, addr string) (net.Conn, error)
	// DockerBin is the docker CLI of builds and compose ("" = "docker" in PATH); a hook for tests.
	DockerBin string
	// DockerInstall replaces the real installation of Docker Engine; a hook for tests.
	DockerInstall func(ctx context.Context, log io.Writer) error
	// MaxImageBytes caps a single image export/import stream (0 = node.MaxImageBytes); a hook for tests.
	MaxImageBytes int64
}

var shaRe = regexp.MustCompile(`^[0-9a-f]{64}$`)

// unitRe matches the units the panel creates: brpanel-<app>, brpanelr<k>-<app>, brpaneldb-<db>,
// brpaneldbfw-<db> (the firewall of a database's external access) and, for the standard-port
// forward of a database (a socket and the service behind it), brpanelfwd-<db>.socket / .service.
var unitRe = regexp.MustCompile(`^(brpanel(r[0-9]{1,3}|db|dbfw)?-[a-z0-9][a-z0-9-]{0,62}(\.service)?|brpanelfwd-[a-z0-9][a-z0-9-]{0,62}\.(service|socket))$`)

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
		root := filepath.Clean(r)
		if r == "" || root == "/" || !strings.HasPrefix(path, root+string(filepath.Separator)) {
			continue
		}
		if unitRoot(root) {
			// The systemd folder is shared with the whole machine: only the panel's own unit files,
			// directly in it (no drop-in folder of another service, no other unit).
			base := filepath.Base(path)
			isSocket := strings.HasSuffix(base, ".socket") && strings.HasPrefix(base, "brpanelfwd-")
			return filepath.Dir(path) == root && (strings.HasSuffix(base, ".service") || isSocket) && unitRe.MatchString(base)
		}
		return true
	}
	return false
}

// unitRoot reports whether a root is a systemd unit folder (the panel sends its data folder and its
// unit folder, /etc/systemd/system by default).
func unitRoot(root string) bool {
	for _, part := range strings.Split(root, string(filepath.Separator)) {
		if part == "systemd" {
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
	route(node.PathUpdate, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		var in node.UpdateReq
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		if !shaRe.MatchString(in.SHA256) {
			return nil, errors.New("checksum inválido")
		}
		if p.Update == nil {
			return nil, errors.New("este agente não se atualiza sozinho")
		}
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
		defer cancel()
		return fail(p.Update(ctx, in.SHA256)), nil
	})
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
	route(node.PathCgroups, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		var in node.Units
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		if err := unitsOK(in.Units); err != nil {
			return nil, err
		}
		sm, ok := n.(node.Sampler)
		if !ok {
			return nil, errors.New("leitura de cgroups indisponível")
		}
		samples, err := sm.Cgroups(r.Context(), in.Units)
		if err != nil {
			return nil, err
		}
		return node.CgroupReply{Samples: samples}, nil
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
		if err := listenHostOK(in.Host); err != nil {
			return nil, err
		}
		timeout := min(max(time.Duration(in.TimeoutMS)*time.Millisecond, 0), 2*time.Minute)
		return node.Reply{OK: n.Listening(r.Context(), in.Host, in.Port, timeout)}, nil
	})
	route(node.PathMkdir, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		var in node.Mkdir
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		if !p.pathOK(in.Path) {
			return nil, fmt.Errorf("caminho fora das pastas do BR Panel: %q", in.Path)
		}
		if in.Owner != "" {
			if err := userOK(in.Owner); err != nil {
				return nil, err
			}
		}
		return fail(n.MkdirAll(in.Path, in.Owner)), nil
	})
	route(node.PathRemoveAll, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		in, err := file(r)
		if err != nil {
			return nil, err
		}
		return fail(n.RemoveAll(in.Path)), nil
	})
	route(node.PathUser, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		var in node.UserReq
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		if err := userOK(in.Name); err != nil {
			return nil, err
		}
		return fail(n.EnsureUser(in.Name)), nil
	})
	route(node.PathProject, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		var in node.ProjectReq
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		if !p.pathOK(in.Src) {
			return nil, fmt.Errorf("caminho fora das pastas do BR Panel: %q", in.Src)
		}
		if root, err := validate.RootDir(in.Root); err != nil || root != in.Root {
			return nil, fmt.Errorf("diretório raiz inválido: %q", in.Root)
		}
		info, err := n.Project(in.Src, in.Root)
		if err != nil {
			return struct {
				Err string `json:"err"`
			}{err.Error()}, nil
		}
		return info, nil
	})
	route(node.PathWireGuard, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		var in node.WGConfig
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		if err := p.fillEndpoints(&in); err != nil {
			return nil, err
		}
		if err := in.Validate(); err != nil {
			return nil, err
		}
		// Installing wireguard-tools may outlive the request: the panel retries on its next sync.
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
		defer cancel()
		pub, err := n.WireGuard(ctx, in)
		if err != nil {
			return struct {
				Err string `json:"err"`
			}{err.Error()}, nil
		}
		return node.WGReply{PublicKey: pub}, nil
	})
	route(node.PathPackages, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		var in node.PackagesReq
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		if err := node.PackagesOK(in.Names); err != nil {
			return nil, err
		}
		pk, ok := n.(node.Packager)
		if !ok {
			return nil, errors.New("este servidor não instala pacotes")
		}
		ctx, cancel := context.WithTimeout(r.Context(), 25*time.Minute)
		defer cancel()
		var out strings.Builder
		err := pk.InstallPackages(ctx, &out, in.Names)
		rep := fail(err)
		rep.Out = out.String()
		return rep, nil
	})
	mux.HandleFunc("POST "+node.PathExec, func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, maxBody)
		var in node.Cmd
		if err := decode(r, &in); err != nil {
			http.Error(w, err.Error(), http.StatusForbidden)
			return
		}
		if err := p.execOK(in); err != nil {
			http.Error(w, err.Error(), http.StatusForbidden)
			return
		}
		w.Header().Set("Trailer", node.ExecErrTrailer)
		w.Header().Set("Content-Type", "application/octet-stream")
		w.WriteHeader(http.StatusOK)
		fw := &flushWriter{w: w, rc: http.NewResponseController(w)}
		res := node.ExecOK
		if err := n.Exec(r.Context(), in, fw); err != nil {
			res = cmp.Or(strings.Join(strings.Fields(err.Error()), " "), "falhou") // a trailer is one line
		}
		w.Header().Set(node.ExecErrTrailer, res)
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
	registerNetwork(mux, n)
	registerMailProbe(mux, n)
	registerVolumes(mux, n, p)
	registerDocker(mux, p)
	registerHostMetrics(mux, n)
	registerRuntimes(mux, n, p)
	registerEdge(mux, n)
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
