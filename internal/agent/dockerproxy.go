package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/viniciusdev772/br_panel/internal/node"
	"github.com/viniciusdev772/br_panel/internal/validate"
)

// The Docker Engine API of this server, for the panel (docs/adr/0010, 0008). The daemon's socket
// is root on the machine, so the agent never forwards it as is: only the calls the panel makes are
// accepted (docker.Client), and what can escape the container model is refused in the body of
// "create": privileged mode, host namespaces, bind mounts, devices, unconfined profiles, sysctls.
// Containers the panel did not label are never touched, and images and volumes are only tagged or
// deleted inside the panel's brpanel names. /build, /commit, /plugins, /swarm,
// /images/load and the like do not exist here.

const defaultDockerSocket = "/var/run/docker.sock"

const (
	labelManaged  = "brpanel.managed" // set on every container the panel creates
	maxDockerBody = 1 << 20
)

type dkKind int

const (
	dkPlain   dkKind = iota // forwarded as is
	dkCreate                // containers/create: the body is judged
	dkCtr                   // a container: it must be the panel's
	dkExec                  // an exec instance: its container must be the panel's
	dkPull                  // images/create: pull only
	dkNetNew                // networks/create
	dkNetMut                // connect, disconnect, delete a network: a panel one
	dkNetConn               // connect/disconnect: the network and the container
	dkExecNew               // containers/{id}/exec: a container of the panel, not privileged
	dkNoBody                // POST that carries no body worth reading
	dkImgTag                // images/{name}/tag: only into the panel's brpanel/ namespace
	dkImgDel                // delete an image: only a brpanel/ release image
	dkVolDel                // delete a volume: only one the panel names (brpanel…)
)

type dkRoute struct {
	method string
	re     *regexp.Regexp
	kind   dkKind
}

const (
	segID  = `([A-Za-z0-9][A-Za-z0-9_.-]{0,127})`
	segImg = `([A-Za-z0-9][A-Za-z0-9_.:/@+-]{0,254})`
)

func rt(method, pattern string, kind dkKind) dkRoute {
	return dkRoute{method, regexp.MustCompile("^" + pattern + "$"), kind}
}

var dockerRoutes = []dkRoute{
	rt("GET", `/_ping`, dkPlain), rt("HEAD", `/_ping`, dkPlain),
	rt("GET", `/version`, dkPlain), rt("GET", `/info`, dkPlain),
	rt("GET", `/system/df`, dkPlain), rt("GET", `/events`, dkPlain),
	rt("GET", `/containers/json`, dkPlain),
	rt("POST", `/containers/create`, dkCreate),
	rt("GET", `/containers/`+segID+`/(json|logs|stats|top)`, dkCtr),
	rt("POST", `/containers/`+segID+`/(start|stop|restart|kill|wait|update|rename)`, dkCtr),
	rt("POST", `/containers/`+segID+`/exec`, dkExecNew),
	rt("DELETE", `/containers/`+segID, dkCtr),
	rt("GET", `/exec/`+segID+`/json`, dkExec),
	rt("POST", `/exec/`+segID+`/(start|resize)`, dkExec),
	rt("GET", `/images/json`, dkPlain),
	rt("GET", `/images/`+segImg+`/json`, dkPlain),
	rt("POST", `/images/create`, dkPull),
	rt("POST", `/images/`+segImg+`/tag`, dkImgTag),
	rt("DELETE", `/images/`+segImg, dkImgDel),
	rt("GET", `/networks`, dkPlain),
	rt("GET", `/networks/`+segID, dkPlain),
	rt("POST", `/networks/create`, dkNetNew),
	rt("POST", `/networks/`+segID+`/(connect|disconnect)`, dkNetConn),
	rt("DELETE", `/networks/`+segID, dkNetMut),
	rt("GET", `/volumes`, dkPlain), rt("GET", `/volumes/`+segID, dkPlain),
	rt("DELETE", `/volumes/`+segID, dkVolDel),
	rt("POST", `/build/prune`, dkNoBody), // the build cache only; there is no /build
}

var versionRe = regexp.MustCompile(`^/v[0-9]+\.[0-9]+`)

// dockerProxy forwards approved requests to the local daemon.
type dockerProxy struct {
	sock string
	hc   *http.Client
	rp   *httputil.ReverseProxy
	pol  Policy // who may be bound into a container
}

func newDockerProxy(sock string, pol Policy) *dockerProxy {
	if sock == "" {
		sock = defaultDockerSocket
	}
	tr := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{Timeout: 10 * time.Second}).DialContext(ctx, "unix", sock)
		},
		DisableCompression: true,
		MaxIdleConns:       8,
		IdleConnTimeout:    30 * time.Second,
	}
	p := &dockerProxy{sock: sock, pol: pol, hc: &http.Client{Transport: tr}}
	p.rp = &httputil.ReverseProxy{
		Transport:     tr,
		FlushInterval: -1, // logs, events and pulls are streams
		Director:      func(r *http.Request) { r.URL.Scheme, r.URL.Host = "http", "docker" },
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			if r.Context().Err() == nil {
				http.Error(w, "o agente não alcançou o Docker: "+err.Error(), http.StatusBadGateway)
			}
		},
	}
	return p
}

// registerDocker adds the Docker proxy and the container probe to the agent's routes.
func registerDocker(mux *http.ServeMux, p Policy) {
	registerDockerCLI(mux, p)
	registerDockerTransfer(mux, p)
	dp := newDockerProxy(p.DockerSocket, p)
	mux.Handle(node.ProxyPrefixSlash, http.StripPrefix(node.ProxyPrefix, dp))
	mux.HandleFunc("POST "+node.PathDockerProbe, func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, 1<<16)
		var in node.ProbeReq
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			http.Error(w, "pedido inválido", http.StatusForbidden)
			return
		}
		if err := in.Validate(); err != nil {
			http.Error(w, err.Error(), http.StatusForbidden)
			return
		}
		dial := p.ProbeDial
		if dial == nil {
			var nd net.Dialer
			dial = nd.DialContext
		}
		ok, why := node.Probe(r.Context(), dial, in)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(node.ProbeReply{OK: ok, Why: why})
	})
}

func deny(w http.ResponseWriter, format string, a ...any) {
	http.Error(w, "o agente recusou: "+fmt.Sprintf(format, a...), http.StatusForbidden)
}

func (p *dockerProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	raw := r.URL.Path
	if raw != path.Clean(raw) || strings.Contains(raw, "%") || r.URL.RawPath != "" && r.URL.RawPath != raw {
		deny(w, "caminho inválido")
		return
	}
	api := versionRe.FindString(raw)
	rest := strings.TrimPrefix(raw, api)
	var route *dkRoute
	var m []string
	for i := range dockerRoutes {
		if dockerRoutes[i].method != r.Method {
			continue
		}
		if mm := dockerRoutes[i].re.FindStringSubmatch(rest); mm != nil {
			route, m = &dockerRoutes[i], mm
			break
		}
	}
	if route == nil {
		deny(w, "%s %s não é uma chamada do painel", r.Method, rest)
		return
	}
	if err := p.judge(w, r, route, m); err != nil {
		deny(w, "%v", err)
		return
	}
	r.URL.Path, r.URL.RawPath = raw, ""
	r.RequestURI = ""
	r.Header.Del("X-Forwarded-For")
	r.Header.Del("X-Forwarded-Host")
	p.rp.ServeHTTP(w, r)
}

// readJSON reads the (bounded) body into v and puts it back so the proxy can forward it.
func readJSON(r *http.Request, v any) error {
	b, err := io.ReadAll(io.LimitReader(r.Body, maxDockerBody+1))
	if err != nil || len(b) > maxDockerBody {
		return errors.New("corpo grande demais")
	}
	r.Body = io.NopCloser(bytes.NewReader(b))
	r.ContentLength = int64(len(b))
	if err := uniqueKeys(b); err != nil {
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	if err := dec.Decode(v); err != nil {
		return errors.New("corpo inválido")
	}
	return nil
}

// uniqueKeys refuses a body where one object repeats a key, also in another letter case. The
// daemon decodes into structs (field names match in any case, and a repeated object is merged
// into the first), while the checks here read a map (the last key wins, case matters): without
// this, {"HostConfig":{"Privileged":true},"HostConfig":{}} or {"privileged":true} would pass the
// checks and still reach the daemon as privileged.
func uniqueKeys(b []byte) error {
	dec := json.NewDecoder(bytes.NewReader(b))
	var walk func() error
	walk = func() error {
		tok, err := dec.Token()
		if err != nil {
			return err
		}
		d, ok := tok.(json.Delim)
		if !ok {
			return nil
		}
		switch d {
		case '{':
			seen := map[string]bool{}
			for dec.More() {
				kt, err := dec.Token()
				if err != nil {
					return err
				}
				k, _ := kt.(string)
				lk := strings.ToLower(k)
				if seen[lk] {
					return fmt.Errorf("o campo %q aparece mais de uma vez", k)
				}
				seen[lk] = true
				if err := walk(); err != nil {
					return err
				}
			}
		case '[':
			for dec.More() {
				if err := walk(); err != nil {
					return err
				}
			}
		}
		_, err = dec.Token() // the closing delimiter
		return err
	}
	if err := walk(); err != nil {
		return fmt.Errorf("corpo inválido: %w", err)
	}
	return nil
}

// fieldTrue reports whether body has key (in any letter case, as the daemon reads it) set to true.
func fieldTrue(body map[string]any, key string) bool {
	for k, v := range body {
		if strings.EqualFold(k, key) {
			if b, _ := v.(bool); b {
				return true
			}
		}
	}
	return false
}

func (p *dockerProxy) judge(w http.ResponseWriter, r *http.Request, rt *dkRoute, m []string) error {
	if r.Body == nil {
		r.Body = http.NoBody
	}
	switch rt.kind {
	case dkPlain:
		if r.Method == http.MethodPost || r.Method == http.MethodDelete {
			r.Body = http.MaxBytesReader(w, r.Body, 1<<16)
		}
		return nil
	case dkNoBody:
		r.Body = http.NoBody
		r.ContentLength = 0
		return nil
	case dkImgTag:
		// Retagging is how a release image is made (brpanel/<app>:rN); a tag elsewhere could
		// replace an image the machine's own containers run.
		r.Body = http.NoBody
		r.ContentLength = 0
		if repo := r.URL.Query().Get("repo"); !strings.HasPrefix(repo, "brpanel/") {
			return fmt.Errorf("a etiqueta %q não é do BR Panel", repo)
		}
		return nil
	case dkImgDel:
		if strings.HasPrefix(m[1], "brpanel/") {
			return nil
		}
		// The janitor also removes dangling images (a layer set no tag points at any more), by ID.
		// Never with force, so an image a container still uses stays.
		// The daemon reads booleans loosely ("yes", "TRUE" and "t" are all true), so only what it
		// reads as false passes.
		if f := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("force"))); f != "" && f != "0" && f != "false" {
			return errors.New("remover imagens à força não é permitido")
		}
		return p.danglingImage(r.Context(), m[1])
	case dkVolDel:
		if !strings.HasPrefix(m[1], "brpanel") {
			return fmt.Errorf("o volume %q não é do BR Panel", m[1])
		}
		return nil
	case dkCtr:
		return p.managed(r.Context(), m[1])
	case dkExec:
		return p.execManaged(r.Context(), m[1])
	case dkExecNew:
		if err := p.managed(r.Context(), m[1]); err != nil {
			return err
		}
		var body map[string]any
		if err := readJSON(r, &body); err != nil {
			return err
		}
		if fieldTrue(body, "Privileged") {
			return errors.New("exec privilegiado não é permitido")
		}
		return nil
	case dkPull:
		r.Body = http.NoBody
		q := r.URL.Query()
		for k := range q {
			if !slices.Contains([]string{"fromImage", "tag", "platform"}, k) {
				return fmt.Errorf("parâmetro %q não é permitido ao baixar imagens", k)
			}
		}
		from := q.Get("fromImage")
		if from == "" {
			return errors.New("informe a imagem")
		}
		if err := validate.ImageRef(from, ""); err != nil {
			return err
		}
		return nil
	case dkNetNew:
		var body map[string]any
		if err := readJSON(r, &body); err != nil {
			return err
		}
		if err := netCreateOK(body); err != nil {
			return err
		}
		return forceNetworkMTU(r, body)
	case dkNetMut:
		return netNameOK(m[1])
	case dkNetConn:
		if err := netNameOK(m[1]); err != nil {
			return err
		}
		var body struct {
			Container      string         `json:"Container"`
			EndpointConfig map[string]any `json:"EndpointConfig"`
			Force          bool           `json:"Force"`
		}
		if err := readJSON(r, &body); err != nil {
			return err
		}
		for k := range body.EndpointConfig {
			if k != "Aliases" {
				return fmt.Errorf("EndpointConfig.%s não é permitido", k)
			}
		}
		return p.managed(r.Context(), body.Container)
	case dkCreate:
		var body map[string]any
		if err := readJSON(r, &body); err != nil {
			return err
		}
		return createOK(body, p.pol)
	}
	return errors.New("chamada não permitida")
}

// managed accepts a container only when it carries the panel's label.
func (p *dockerProxy) managed(ctx context.Context, id string) error {
	if id == "" || !regexp.MustCompile("^"+segID+"$").MatchString(id) {
		return fmt.Errorf("contêiner inválido: %q", id)
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://docker/containers/"+url.PathEscape(id)+"/json", nil)
	resp, err := p.hc.Do(req)
	if err != nil {
		return fmt.Errorf("o agente não alcançou o Docker: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil // the daemon answers 404 itself; nothing to protect
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("não consegui consultar o contêiner (HTTP %d)", resp.StatusCode)
	}
	var v struct {
		Config struct {
			Labels map[string]string `json:"Labels"`
		} `json:"Config"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&v); err != nil {
		return errors.New("resposta inesperada do Docker")
	}
	if v.Config.Labels[labelManaged] != "1" {
		return fmt.Errorf("o contêiner %q não é do BR Panel", id)
	}
	return nil
}

// execManaged accepts an exec instance whose container is the panel's.
func (p *dockerProxy) execManaged(ctx context.Context, id string) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://docker/exec/"+url.PathEscape(id)+"/json", nil)
	resp, err := p.hc.Do(req)
	if err != nil {
		return fmt.Errorf("o agente não alcançou o Docker: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil
	}
	var v struct {
		ContainerID string `json:"ContainerID"`
	}
	if resp.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&v) != nil {
		return errors.New("não consegui consultar o exec")
	}
	return p.managed(ctx, v.ContainerID)
}

func netNameOK(name string) error {
	if !strings.HasPrefix(name, "brpanel-") {
		return fmt.Errorf("a rede %q não é do BR Panel", name)
	}
	return nil
}

func netCreateOK(b map[string]any) error {
	allowed := []string{"Name", "Driver", "CheckDuplicate", "Internal", "Labels", "IPAM"}
	for k := range b {
		if !slices.Contains(allowed, k) {
			return fmt.Errorf("rede: o campo %s não é permitido", k)
		}
	}
	name, _ := b["Name"].(string)
	if err := netNameOK(name); err != nil {
		return err
	}
	if d, _ := b["Driver"].(string); d != "" && d != "bridge" {
		return fmt.Errorf("rede: o driver %q não é permitido", d)
	}
	return nil
}

// devicesOK judges the devices and the /dev/shm size of a create body: only the devices of
// validate.AllowedDevices (/dev/kvm), at the same path inside, with the cgroup permissions the panel
// writes; and a /dev/shm no bigger than validate.MaxShmMB.
func devicesOK(hc map[string]any) error {
	if raw, ok := hc["Devices"]; ok {
		list, ok := raw.([]any)
		if !ok {
			return errors.New("create: HostConfig.Devices inválido")
		}
		for _, item := range list {
			d, _ := item.(map[string]any)
			host, _ := d["PathOnHost"].(string)
			in, _ := d["PathInContainer"].(string)
			perm, _ := d["CgroupPermissions"].(string)
			for k := range d {
				if k != "PathOnHost" && k != "PathInContainer" && k != "CgroupPermissions" {
					return fmt.Errorf("create: Devices.%s não é permitido", k)
				}
			}
			if _, err := validate.Devices([]string{host}); err != nil || in != host || (perm != "rwm" && perm != "rw") {
				return fmt.Errorf("create: o dispositivo %q não é permitido em outro servidor", host)
			}
		}
	}
	if raw, ok := hc["ShmSize"]; ok {
		n, ok := raw.(float64)
		if !ok || n < 0 || n > float64(validate.MaxShmMB)*(1<<20) {
			return errors.New("create: HostConfig.ShmSize fora do limite")
		}
	}
	if raw, ok := hc["GroupAdd"]; ok {
		list, ok := raw.([]any)
		if !ok {
			return errors.New("create: HostConfig.GroupAdd inválido")
		}
		var groups []string
		for _, g := range list {
			s, _ := g.(string)
			groups = append(groups, s)
		}
		if err := validate.GroupAdd(groups); err != nil {
			return fmt.Errorf("create: %w", err)
		}
	}
	return nil
}

// shapesOK refuses a judged field whose JSON type is not the one the checks of createOK read. The
// daemon is more lenient than they are: its string lists (CapAdd among them) also decode from one
// bare string, so "CapAdd":"SYS_ADMIN" would skip a check written for a list and still be applied.
func shapesOK(b, hc map[string]any) error {
	isList := func(v any) bool { _, ok := v.([]any); return ok }
	isMap := func(v any) bool { _, ok := v.(map[string]any); return ok }
	isText := func(v any) bool { _, ok := v.(string); return ok }
	for _, f := range []struct {
		in   map[string]any
		name string
		ok   func(any) bool
	}{
		{b, "HostConfig", isMap}, {b, "NetworkingConfig", isMap}, {b, "Labels", isMap},
		{hc, "CapAdd", isList}, {hc, "CapDrop", isList}, {hc, "SecurityOpt", isList}, {hc, "Mounts", isList},
		{hc, "Devices", isList}, {hc, "GroupAdd", isList}, {hc, "ExtraHosts", isList},
		{hc, "PortBindings", isMap}, {hc, "LogConfig", isMap}, {hc, "NetworkMode", isText},
	} {
		if v, present := f.in[f.name]; present && v != nil && !f.ok(v) {
			return fmt.Errorf("create: o campo %s tem um tipo inesperado", f.name)
		}
	}
	for _, name := range []string{"CapAdd", "CapDrop", "SecurityOpt", "GroupAdd", "ExtraHosts"} {
		list, _ := hc[name].([]any)
		for _, e := range list {
			if !isText(e) {
				return fmt.Errorf("create: o campo %s tem um item que não é texto", name)
			}
		}
	}
	return nil
}

// createOK judges the body of containers/create. It is an allow-list: the fields docker.ContainerSpec
// writes, with the dangerous values refused. Anything else (a new field, a host namespace) fails.
func createOK(b map[string]any, pol Policy) error {
	top := []string{"Image", "Cmd", "Entrypoint", "Env", "User", "WorkingDir", "Labels", "StopSignal", "StopTimeout",
		"Healthcheck", "ExposedPorts", "HostConfig", "NetworkingConfig"}
	for k := range b {
		if !slices.Contains(top, k) {
			return fmt.Errorf("create: o campo %s não é permitido", k)
		}
	}
	img, _ := b["Image"].(string)
	if err := releaseImageOK(img); err != nil {
		return err
	}
	labels, _ := b["Labels"].(map[string]any)
	if labels[labelManaged] != "1" {
		return errors.New("create: o contêiner precisa ter o rótulo " + labelManaged + "=1")
	}
	hc, _ := b["HostConfig"].(map[string]any)
	hostKeys := []string{"PortBindings", "RestartPolicy", "Memory", "MemorySwap", "NanoCpus", "PidsLimit", "CapAdd", "CapDrop",
		"SecurityOpt", "Init", "ReadonlyRootfs", "Tmpfs", "Mounts", "Ulimits", "ExtraHosts", "AutoRemove", "LogConfig", "NetworkMode",
		"Devices", "ShmSize", "GroupAdd"}
	for k := range hc {
		if !slices.Contains(hostKeys, k) {
			return fmt.Errorf("create: HostConfig.%s não é permitido em outro servidor", k)
		}
	}
	if err := shapesOK(b, hc); err != nil {
		return err
	}
	if lc, ok := hc["LogConfig"].(map[string]any); ok {
		// The keys are exact: the daemon also reads "type", which the check below would not see.
		for k := range lc {
			if k != "Type" && k != "Config" {
				return fmt.Errorf("create: LogConfig.%s não é permitido", k)
			}
		}
		// A log driver such as syslog or fluentd would send the container's output to an address
		// the request chooses; the panel only uses the local file drivers.
		if t, _ := lc["Type"].(string); !slices.Contains([]string{"", "local", "json-file", "none"}, t) {
			return fmt.Errorf("create: o driver de log %q não é permitido em outro servidor", t)
		}
	}
	if err := devicesOK(hc); err != nil {
		return err
	}
	if add, ok := hc["CapAdd"].([]any); ok {
		var names []string
		for _, a := range add {
			s, _ := a.(string)
			names = append(names, s)
		}
		if _, err := validate.Caps(names); err != nil {
			return err
		}
	}
	if so, ok := hc["SecurityOpt"].([]any); ok {
		for _, s := range so {
			if s != "no-new-privileges:true" {
				return fmt.Errorf("create: SecurityOpt %v não é permitido", s)
			}
		}
	}
	if nm, _ := hc["NetworkMode"].(string); nm != "" && nm != "none" && !strings.HasPrefix(nm, "brpanel-") {
		return fmt.Errorf("create: a rede %q não é do BR Panel", nm)
	}
	// The panel only sets the aliases of the container on its own network (docker.ContainerSpec):
	// an endpoint on another network would join a container that is not the panel's.
	if nc, ok := b["NetworkingConfig"].(map[string]any); ok {
		for k, v := range nc {
			if k != "EndpointsConfig" {
				return fmt.Errorf("create: NetworkingConfig.%s não é permitido", k)
			}
			eps, _ := v.(map[string]any)
			for net, ep := range eps {
				if !strings.HasPrefix(net, "brpanel-") {
					return fmt.Errorf("create: a rede %q não é do BR Panel", net)
				}
				epm, _ := ep.(map[string]any)
				for f := range epm {
					if f != "Aliases" {
						return fmt.Errorf("create: EndpointsConfig.%s não é permitido", f)
					}
				}
			}
		}
	}
	if ms, ok := hc["Mounts"].([]any); ok {
		for _, x := range ms {
			mo, _ := x.(map[string]any)
			typ, _ := mo["Type"].(string)
			if typ != "tmpfs" && typ != "volume" && typ != "bind" {
				return fmt.Errorf("create: montagem do tipo %q não é permitida", typ)
			}
			// A named volume must be one of the panel's (brpaneldb-<db>-data…): another service's
			// volume on the machine is not the panel's to mount. An empty name would be anonymous.
			if src, _ := mo["Source"].(string); typ == "volume" && !strings.HasPrefix(src, "brpanel") {
				return fmt.Errorf("create: o volume %q não é do BR Panel", src)
			}
			for k := range mo {
				if !slices.Contains([]string{"Type", "Source", "Target", "ReadOnly", "BindOptions"}, k) {
					return fmt.Errorf("create: Mounts.%s não é permitido", k)
				}
			}
			if typ == "bind" {
				if err := pol.bindMountOK(mo); err != nil {
					return fmt.Errorf("create: %w", err)
				}
			}
		}
	}
	if pb, ok := hc["PortBindings"].(map[string]any); ok {
		if err := portBindingsOK(pb); err != nil {
			return err
		}
	}
	return nil
}
