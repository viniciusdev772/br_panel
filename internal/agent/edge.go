package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/viniciusdev772/br_panel/internal/nginx"
	"github.com/viniciusdev772/br_panel/internal/node"
	"github.com/viniciusdev772/br_panel/internal/validate"
)

var (
	loopback4    = netip.MustParseAddr("127.0.0.1")
	bcryptHashRe = regexp.MustCompile(`^\$2[aby]\$[0-9]{2}\$[./A-Za-z0-9]{53}$`)
)

// registerEdge serves the typed Nginx and certbot routes (docs/adr/0011). The agent does not
// trust the panel: every domain, upstream, limit, user line and e-mail is validated again before
// any configuration file is written or certbot is run.
func registerEdge(mux *http.ServeMux, n node.Node) {
	post := func(path string, h func(r *http.Request) (any, error)) {
		mux.HandleFunc("POST "+path, func(w http.ResponseWriter, r *http.Request) {
			r.Body = http.MaxBytesReader(w, r.Body, maxBody)
			out, err := h(r)
			if err != nil {
				http.Error(w, err.Error(), http.StatusForbidden)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(out)
		})
	}
	decodeStrict := func(r *http.Request, v any) error {
		dec := json.NewDecoder(r.Body)
		dec.DisallowUnknownFields()
		if err := dec.Decode(v); err != nil && !errors.Is(err, io.EOF) {
			return errors.New("pedido inválido")
		}
		return nil
	}
	fail := func(err error, out string) node.Reply {
		rep := node.Reply{Out: out}
		if err != nil {
			rep.Err = err.Error()
			rep.NotExist = errors.Is(err, fs.ErrNotExist)
		}
		return rep
	}

	post(node.PathNginxApply, func(r *http.Request) (any, error) {
		var in node.NginxApplyReq
		if err := decodeStrict(r, &in); err != nil {
			return nil, err
		}
		if err := nginxSiteOK(in.Site); err != nil {
			return nil, err
		}
		edge, ok := n.(node.Edge)
		if !ok {
			return nil, errors.New("este servidor não gerencia Nginx")
		}
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
		defer cancel()
		var out strings.Builder
		err := edge.NginxApply(ctx, &out, in.Site)
		return fail(err, out.String()), nil
	})

	post(node.PathNginxRemove, func(r *http.Request) (any, error) {
		var in node.NginxRemoveReq
		if err := decodeStrict(r, &in); err != nil {
			return nil, err
		}
		if err := nginxKeyOK(in.Key); err != nil {
			return nil, err
		}
		edge, ok := n.(node.Edge)
		if !ok {
			return nil, errors.New("este servidor não gerencia Nginx")
		}
		ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
		defer cancel()
		var out strings.Builder
		err := edge.NginxRemove(ctx, &out, in.Key)
		return fail(err, out.String()), nil
	})

	post(node.PathNginxCert, func(r *http.Request) (any, error) {
		var in node.NginxCertReq
		if err := decodeStrict(r, &in); err != nil {
			return nil, err
		}
		if in.Domain == "" || validate.Domain(in.Domain) != nil {
			return nil, fmt.Errorf("domínio inválido: %q", in.Domain)
		}
		if err := validate.Email(in.Email); err != nil {
			return nil, err
		}
		edge, ok := n.(node.Edge)
		if !ok {
			return nil, errors.New("este servidor não gerencia Nginx")
		}
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
		defer cancel()
		var out strings.Builder
		issued, err := edge.NginxCert(ctx, &out, in.Domain, in.Email)
		rep := fail(err, out.String())
		rep.OK = issued
		return rep, nil
	})

	post(node.PathNginxStatus, func(r *http.Request) (any, error) {
		var in node.NginxStatusReq
		if err := decodeStrict(r, &in); err != nil {
			return nil, err
		}
		if in.Domain != "" {
			if err := validate.Domain(in.Domain); err != nil {
				return nil, fmt.Errorf("domínio inválido: %q", in.Domain)
			}
		}
		edge, ok := n.(node.Edge)
		if !ok {
			return nil, errors.New("este servidor não gerencia Nginx")
		}
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		return edge.NginxStatus(ctx, in.Domain)
	})
}

// nginxKeyOK accepts only valid app names (no "..", slashes or "_panel" on remote agents).
func nginxKeyOK(key string) error {
	if err := validate.Name(key); err != nil {
		return fmt.Errorf("chave do site inválida: %w", err)
	}
	return nil
}

// nginxUpstreamOK accepts only 127.0.0.1 or the private WireGuard subnet (10.77.0.0/24) on a
// valid non-privileged port (1024-65535), in canonical host:port form.
func nginxUpstreamOK(u string) error {
	host, portStr, err := net.SplitHostPort(u)
	if err != nil {
		return fmt.Errorf("upstream inválido: %q", u)
	}
	addr, err := netip.ParseAddr(host)
	if err != nil || !addr.Is4() || addr.String() != host {
		return fmt.Errorf("endereço do upstream inválido: %q", u)
	}
	if addr != loopback4 && !node.WGNetwork.Contains(addr) {
		return fmt.Errorf("endereço do upstream fora da faixa permitida: %q", u)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || strconv.Itoa(port) != portStr || port == 0 || validate.Port(port) != nil {
		return fmt.Errorf("porta do upstream inválida: %q", u)
	}
	return nil
}

// nginxMaxBodyOK accepts only empty or "<N>m" within validate.UploadMB bounds.
func nginxMaxBodyOK(v string) error {
	if v == "" {
		return nil
	}
	num, ok := strings.CutSuffix(v, "m")
	if !ok || num == "" {
		return fmt.Errorf("tamanho máximo do corpo inválido: %q", v)
	}
	n, err := strconv.Atoi(num)
	if err != nil || strconv.Itoa(n) != num || n <= 0 || validate.UploadMB(n) != nil {
		return fmt.Errorf("tamanho máximo do corpo inválido: %q", v)
	}
	return nil
}

// nginxSiteOK re-validates every field of a Site before it can reach nginx.Manager.
func nginxSiteOK(s nginx.Site) error {
	if err := nginxKeyOK(s.Key); err != nil {
		return err
	}
	if s.Domain == "" || validate.Domain(s.Domain) != nil {
		return fmt.Errorf("domínio inválido: %q", s.Domain)
	}
	if err := nginxUpstreamOK(s.Upstream); err != nil {
		return err
	}
	if len(s.Upstreams) > validate.MaxReplicas {
		return fmt.Errorf("instâncias demais no site (máximo %d)", validate.MaxReplicas)
	}
	for _, u := range s.Upstreams {
		if err := nginxUpstreamOK(u); err != nil {
			return err
		}
	}
	if err := validate.Scale(1, 0, 0, s.RateLimit); err != nil {
		return err
	}
	if err := validate.ReadTimeout(s.ReadTimeout); err != nil {
		return err
	}
	if err := nginxMaxBodyOK(s.MaxBody); err != nil {
		return err
	}
	if len(s.Extras) > validate.MaxExtraDomains {
		return fmt.Errorf("domínios extras demais (máximo %d)", validate.MaxExtraDomains)
	}
	seen := map[string]bool{s.Domain: true}
	for _, e := range s.Extras {
		if err := validate.ExtraDomain(e.Domain, e.To, s.Domain); err != nil {
			return err
		}
		if seen[e.Domain] {
			return fmt.Errorf("domínio repetido: %q", e.Domain)
		}
		seen[e.Domain] = true
		if e.Upstream != "" {
			if e.To != "" {
				return errors.New("domínio extra não pode ter redirecionamento e upstream juntos")
			}
			if err := nginxUpstreamOK(e.Upstream); err != nil {
				return err
			}
		}
	}
	if len(s.Users) > validate.MaxWebUsers {
		return fmt.Errorf("usuários demais (máximo %d)", validate.MaxWebUsers)
	}
	for _, line := range s.Users {
		name, hash, ok := strings.Cut(line, ":")
		if !ok {
			return errors.New("usuário da senha básica inválido")
		}
		if err := validate.WebUser(name); err != nil {
			return err
		}
		if !bcryptHashRe.MatchString(hash) {
			return errors.New("hash de senha básica inválido")
		}
	}
	if s.Maintenance != nil {
		if err := validate.MaintenanceText(s.Maintenance.Title, s.Maintenance.Text); err != nil {
			return err
		}
	}
	return nil
}
