package mailserver

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"strconv"
	"strings"

	"github.com/viniciusdev772/br_panel/internal/validate"
)

// Step states.
const (
	StateOK      = "ok"      // already as wanted
	StateCreated = "created" // made now
	StateUpdated = "updated" // changed now
	StatePending = "pending" // cannot be done yet (the certificate is not issued); try again later
	StateWarning = "warning" // done, with something the person should know
	StateError   = "error"
)

// Step is the outcome of one thing Provision looks after, in words for the screen.
type Step struct {
	Name   string `json:"name"`
	State  string `json:"state"`
	Detail string `json:"detail,omitempty"`
}

// Relay is the optional smart host for outgoing mail (a provider that blocks port 25). The
// password never travels in the plan: the route reads it from the container's environment
// variable PasswordEnv, which the template set.
type Relay struct {
	Host        string
	Port        int // 0 = 587
	User        string
	PasswordEnv string // name of the environment variable inside the container
}

// Config is what Provision makes true on the server.
type Config struct {
	Hostname string // mail.example.com: greeting, MX target, certificate name
	Domain   string // example.com: the part after the @
	// CertFile and KeyFile are paths inside the container (the files the panel keeps).
	CertFile, KeyFile string
	// CertReady says the certificate files hold a real certificate. Without it the certificate
	// step stays pending instead of making the server refuse the object.
	CertReady bool
	// BackupDir is the folder inside the container for the built-in daily backup.
	BackupDir string
	Relay     *Relay
	// PublicIP is the address of the server, only to write the PTR the person must request.
	PublicIP string
}

// Result is what Provision learned and did.
type Result struct {
	Steps   []Step    `json:"steps"`
	Records []Record  `json:"records"`
	PTR     *PTR      `json:"ptr,omitempty"`
	DKIM    []DKIMKey `json:"dkim,omitempty"`
	// RestartNeeded: a listener was created and the server may need a restart to open it.
	RestartNeeded bool `json:"restart_needed"`
	// Postmaster is the generated password of postmaster@ when it was created now; shown once.
	Postmaster string `json:"-"`
}

// Failed reports whether any step ended in error.
func (r *Result) Failed() bool {
	for _, s := range r.Steps {
		if s.State == StateError {
			return true
		}
	}
	return false
}

func (r *Result) add(name, state, detail string) {
	r.Steps = append(r.Steps, Step{Name: name, State: state, Detail: detail})
}

var (
	hostRe  = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)+$`)
	envRe   = regexp.MustCompile(`^[A-Z_][A-Z0-9_]{0,63}$`)
	localRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9._-]{0,62}[a-z0-9])?$`)
)

// Validate checks every value before it reaches the server's configuration.
func (c Config) Validate() error {
	var errs []error
	for what, h := range map[string]string{"servidor": c.Hostname, "domínio dos endereços": c.Domain} {
		if !hostRe.MatchString(h) || len(h) > 253 || validate.Domain(h) != nil {
			errs = append(errs, fmt.Errorf("%s inválido: %q", what, h))
		}
	}
	if c.CertFile != "" || c.KeyFile != "" {
		errs = append(errs, validate.ContainerMount(c.CertFile), validate.ContainerMount(c.KeyFile))
	}
	if c.BackupDir != "" {
		errs = append(errs, validate.ContainerMount(c.BackupDir))
	}
	if r := c.Relay; r != nil {
		switch {
		case !hostRe.MatchString(r.Host) && !isIP(r.Host):
			errs = append(errs, fmt.Errorf("servidor do relay inválido: %q", r.Host))
		case r.Port < 0 || r.Port > 65535:
			errs = append(errs, fmt.Errorf("porta do relay inválida: %d", r.Port))
		case strings.ContainsAny(r.User, "\r\n\x00") || len(r.User) > 200:
			errs = append(errs, errors.New("usuário do relay inválido"))
		case r.User != "" && !envRe.MatchString(r.PasswordEnv):
			errs = append(errs, fmt.Errorf("variável da senha do relay inválida: %q", r.PasswordEnv))
		}
	}
	return errors.Join(errs...)
}

func isIP(s string) bool {
	return regexp.MustCompile(`^[0-9.]{7,15}$`).MatchString(s) || (strings.Contains(s, ":") && regexp.MustCompile(`^[0-9a-fA-F:]{2,39}$`).MatchString(s))
}

// Route names Provision owns.
const (
	relayRoute   = "smarthost"
	listenerName = "submission"
)

// Provision makes the server match cfg and reads back the DNS records. It can be run any number
// of times. A failure of one step is recorded and the next steps still run; only an
// unreachable server or a refused credential stops everything (the error is returned).
func (c *Client) Provision(ctx context.Context, cfg Config) (*Result, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	res := &Result{}
	// Reachability and credentials first: one cheap call tells the person what is wrong.
	if _, err := c.query(ctx, "Domain", map[string]any{"name": cfg.Domain}); err != nil {
		return nil, err
	}
	domID, err := c.ensureDomain(ctx, cfg, res)
	if err != nil {
		return nil, err
	}
	certID := c.step(res, "Certificado TLS", func() (string, string, string, error) { return c.ensureCert(ctx, cfg) })
	c.stepErr(res, "Nome do servidor", func() (string, string, error) { return c.ensureSystem(ctx, cfg, domID, certID) })
	c.stepErr(res, "Porta 587 (envio dos programas de e-mail)", func() (string, string, error) { return c.ensureListener(ctx, res) })
	c.stepErr(res, "IP real dos visitantes (atrás do Nginx)", func() (string, string, error) {
		return c.ensureSingleton(ctx, "Http", map[string]any{"clientIpSource": "xForwardedFor"})
	})
	// A webmail on another address (the Bulwark template) calls JMAP from the browser: without a
	// permissive CORS policy it stops at "blocking cross-origin requests". This is the setting
	// Bulwark documents for Stalwart 1.x (Settings > Network > HTTP > Security). JMAP is
	// authenticated by header, and Stalwart answers with a wildcard origin and no
	// Allow-Credentials, so a browser never sends cookies cross-origin under it.
	c.stepErr(res, "Webmail em outro endereço (CORS)", func() (string, string, error) {
		return c.ensureSingleton(ctx, "Http", map[string]any{"usePermissiveCors": true})
	})
	if cfg.BackupDir != "" {
		c.stepErr(res, "Backup diário", func() (string, string, error) {
			return c.ensureSingleton(ctx, "DataRetention", map[string]any{"backupTarget": map[string]any{"@type": "FileSystem", "path": cfg.BackupDir}})
		})
	}
	c.stepErr(res, "MTA-STS (modo de teste)", func() (string, string, error) { return c.ensureMTASTS(ctx) })
	c.stepErr(res, "Caixas postmaster@ e abuse@", func() (string, string, error) { return c.ensureRoleAccounts(ctx, cfg, domID, res) })
	c.stepErr(res, "Relay de saída", func() (string, string, error) { return c.ensureRelay(ctx, cfg) })

	// Make the server load what changed.
	c.stepErr(res, "Recarregar a configuração", func() (string, string, error) {
		if err := c.action(ctx, "ReloadSettings"); err != nil {
			return "", "", err
		}
		if cfg.CertReady {
			if err := c.action(ctx, "ReloadTlsCertificates"); err != nil {
				return "", "", err
			}
		}
		return StateOK, "", nil
	})

	recs, err := c.ReadRecords(ctx, cfg.Domain)
	if err != nil {
		res.add("Registros de DNS", StateError, err.Error())
	} else {
		res.Records = recs
		res.DKIM = DKIMKeys(recs)
		switch {
		case len(recs) == 0:
			res.add("Registros de DNS", StateWarning, "o servidor ainda não gerou a zona deste domínio")
		case !HasRSA2048(res.DKIM):
			res.add("Chave DKIM RSA de 2048 bits", StateWarning, "não encontrei uma chave RSA de 2048 bits na zona: o Gmail, o Microsoft 365 e o Yahoo não verificam só Ed25519")
		default:
			res.add("Chave DKIM RSA de 2048 bits", StateOK, "")
		}
	}
	res.PTR = ReversePTR(cfg.PublicIP, cfg.Hostname)
	return res, nil
}

// step runs f, which returns (id, state, detail, err) and records the outcome; the id is returned.
func (c *Client) step(res *Result, name string, f func() (id, state, detail string, err error)) string {
	id, state, detail, err := f()
	if err != nil {
		res.add(name, StateError, err.Error())
		return ""
	}
	res.add(name, state, detail)
	return id
}

// stepErr is step without an id.
func (c *Client) stepErr(res *Result, name string, f func() (state, detail string, err error)) {
	c.step(res, name, func() (string, string, string, error) {
		s, d, err := f()
		return "", s, d, err
	})
}

// ensureDomain creates the domain or brings its DKIM and report address to the wanted values.
func (c *Client) ensureDomain(ctx context.Context, cfg Config, res *Result) (string, error) {
	want := map[string]any{
		// RSA-2048 always, Ed25519 beside it: Gmail, Microsoft 365 and Yahoo only verify RSA.
		"dkimManagement":   map[string]any{"@type": "Automatic", "algorithms": map[string]any{"Dkim1Ed25519Sha256": true, "Dkim1RsaSha256": true}, "rsaKeySize": "rsa2048"},
		"reportAddressUri": "mailto:postmaster@" + cfg.Domain,
	}
	list, err := c.all(ctx, "Domain", map[string]any{"name": cfg.Domain})
	if err != nil {
		return "", err
	}
	for _, d := range list {
		if d.str("name") != cfg.Domain {
			continue
		}
		id := d.str("id")
		if domainMatches(d, want) {
			res.add("Domínio "+cfg.Domain+" (DKIM RSA 2048, relatórios)", StateOK, "")
			return id, nil
		}
		if err := c.update(ctx, "Domain", id, want); err != nil {
			return "", err
		}
		res.add("Domínio "+cfg.Domain+" (DKIM RSA 2048, relatórios)", StateUpdated, "")
		return id, nil
	}
	fields := map[string]any{"name": cfg.Domain, "certificateManagement": map[string]any{"@type": "Manual"},
		"dnsManagement": map[string]any{"@type": "Manual"}, "subAddressing": map[string]any{"@type": "Enabled"}}
	for k, v := range want {
		fields[k] = v
	}
	id, err := c.create(ctx, "Domain", fields)
	if err != nil {
		return "", err
	}
	res.add("Domínio "+cfg.Domain+" (DKIM RSA 2048, relatórios)", StateCreated, "")
	return id, nil
}

// domainMatches reports whether the stored domain already carries the wanted DKIM settings and
// report address (the algorithm set is compared as a set; extra algorithms are not a difference
// as long as RSA is on).
func domainMatches(d object, want map[string]any) bool {
	if d.str("reportAddressUri") != want["reportAddressUri"] {
		return false
	}
	dk := d.obj("dkimManagement")
	if dk.str("@type") != "Automatic" || dk.str("rsaKeySize") != "rsa2048" {
		return false
	}
	algs := dk.obj("algorithms")
	return algs["Dkim1RsaSha256"] == true
}

// ensureCert registers the certificate files the panel keeps as a Certificate object, once.
func (c *Client) ensureCert(ctx context.Context, cfg Config) (id, state, detail string, err error) {
	if cfg.CertFile == "" {
		return "", StateOK, "sem certificado em arquivo", nil
	}
	certs, err := c.all(ctx, "Certificate", nil)
	if err != nil {
		return "", "", "", err
	}
	for _, o := range certs {
		if o.obj("certificate").str("filePath") == cfg.CertFile && o.obj("privateKey").str("filePath") == cfg.KeyFile {
			return o.str("id"), StateOK, "", nil
		}
	}
	if !cfg.CertReady {
		return "", StatePending, "o certificado do endereço do servidor ainda não foi emitido; o painel tenta de novo quando ele existir", nil
	}
	id, err = c.create(ctx, "Certificate", map[string]any{
		"certificate": map[string]any{"@type": "File", "filePath": cfg.CertFile},
		"privateKey":  map[string]any{"@type": "File", "filePath": cfg.KeyFile},
	})
	if err != nil {
		return "", "", "", err
	}
	return id, StateCreated, "", nil
}

// ensureSystem sets the greeting name, the default domain and certificate, and advertises
// submission (587 with STARTTLS) to mail clients.
func (c *Client) ensureSystem(ctx context.Context, cfg Config, domID, certID string) (string, string, error) {
	cur, err := c.singleton(ctx, "SystemSettings")
	if err != nil {
		return "", "", err
	}
	want := map[string]any{"defaultHostname": cfg.Hostname, "defaultDomainId": domID}
	if certID != "" {
		want["defaultCertificateId"] = certID
	}
	// services is a map: merge so a service the person configured is kept.
	services := map[string]any{}
	for k, v := range cur.obj("services") {
		services[k] = v
	}
	smtp, _ := services["smtp"].(map[string]any)
	if smtp == nil {
		smtp = map[string]any{}
	}
	smtp = cloneMap(smtp)
	smtp["cleartext"] = true
	services["smtp"] = smtp
	want["services"] = services
	same := true
	for k, v := range want {
		if !reflect.DeepEqual(normalize(cur[k]), normalize(v)) {
			same = false
		}
	}
	if same {
		return StateOK, "", nil
	}
	if domID == "" {
		return "", "", errors.New("o domínio padrão não foi criado")
	}
	if err := c.update(ctx, "SystemSettings", "singleton", want); err != nil {
		return "", "", err
	}
	return StateUpdated, "", nil
}

// ensureListener makes sure something listens on 587 (it does not exist by default), binding
// the same addresses as the port 25 listener.
func (c *Client) ensureListener(ctx context.Context, res *Result) (string, string, error) {
	ls, err := c.all(ctx, "NetworkListener", nil)
	if err != nil {
		return "", "", err
	}
	var binds []string
	for _, l := range ls {
		for addr := range l.obj("bind") {
			host, port, ok := splitBind(addr)
			if port == "587" {
				return StateOK, "", nil
			}
			if ok && port == "25" {
				binds = append(binds, host)
			}
		}
	}
	bind := map[string]any{}
	for _, h := range binds {
		bind[h+":587"] = true
	}
	if len(bind) == 0 {
		bind["[::]:587"] = true
	}
	if _, err := c.create(ctx, "NetworkListener", map[string]any{"name": listenerName, "protocol": "smtp", "bind": bind, "implicitTls": false, "useTls": true}); err != nil {
		return "", "", err
	}
	res.RestartNeeded = true
	return StateCreated, "se a porta 587 não abrir, reinicie o servidor de e-mail", nil
}

func splitBind(addr string) (host, port string, ok bool) {
	i := strings.LastIndex(addr, ":")
	if i < 0 {
		return "", "", false
	}
	return addr[:i], addr[i+1:], true
}

// ensureSingleton updates a singleton when any wanted field differs.
func (c *Client) ensureSingleton(ctx context.Context, typ string, want map[string]any) (string, string, error) {
	cur, err := c.singleton(ctx, typ)
	if err != nil {
		return "", "", err
	}
	same := true
	for k, v := range want {
		if !reflect.DeepEqual(normalize(cur[k]), normalize(v)) {
			same = false
		}
	}
	if same {
		return StateOK, "", nil
	}
	if err := c.update(ctx, typ, "singleton", want); err != nil {
		return "", "", err
	}
	return StateUpdated, "", nil
}

// ensureMTASTS turns the policy on in testing mode when it is off; it never lowers enforce.
func (c *Client) ensureMTASTS(ctx context.Context) (string, string, error) {
	cur, err := c.singleton(ctx, "MtaSts")
	if err != nil {
		return "", "", err
	}
	if m := cur.str("mode"); m != "" && m != "disabled" {
		return StateOK, "modo " + m, nil
	}
	if err := c.update(ctx, "MtaSts", "singleton", map[string]any{"mode": "testing"}); err != nil {
		return "", "", err
	}
	return StateUpdated, "modo de teste", nil
}

// ensureRoleAccounts creates postmaster@ (with a generated password, shown once) and makes
// abuse@ an alias of it, so reports and complaints land in one mailbox.
func (c *Client) ensureRoleAccounts(ctx context.Context, cfg Config, domID string, res *Result) (string, string, error) {
	if domID == "" {
		return "", "", errors.New("o domínio não foi criado")
	}
	accts, err := c.all(ctx, "Account", map[string]any{"domainId": domID})
	if err != nil {
		return "", "", err
	}
	var post object
	hasAbuse := false
	for _, a := range accts {
		switch a.str("name") {
		case "postmaster":
			post = a
		case "abuse":
			hasAbuse = true
		}
	}
	alias := func(i int) any { return map[string]any{"name": "abuse", "domainId": domID} }
	if post == nil {
		pw, err := RandomPassword()
		if err != nil {
			return "", "", err
		}
		fields := userFields("postmaster", domID, pw)
		if !hasAbuse {
			fields["aliases"] = map[string]any{"0": alias(0)}
		}
		if _, err := c.create(ctx, "Account", fields); err != nil {
			return "", "", err
		}
		res.Postmaster = pw
		return StateCreated, "postmaster@" + cfg.Domain + " criada; a senha aparece só agora", nil
	}
	if hasAbuse || hasAliasNamed(post, "abuse") {
		return StateOK, "", nil
	}
	aliases := aliasMap(post["aliases"])
	aliases[strconv.Itoa(len(aliases))] = alias(len(aliases))
	if err := c.update(ctx, "Account", post.str("id"), map[string]any{"aliases": aliases}); err != nil {
		return "", "", err
	}
	return StateUpdated, "abuse@ passou a cair na caixa postmaster@", nil
}

func hasAliasNamed(acct object, name string) bool {
	for _, v := range aliasMap(acct["aliases"]) {
		if m, ok := v.(map[string]any); ok && m["name"] == name {
			return true
		}
	}
	return false
}

// aliasMap reads a List encoded either as {"0":…} or as an array into the map form.
func aliasMap(v any) map[string]any {
	out := map[string]any{}
	switch t := v.(type) {
	case map[string]any:
		for k, e := range t {
			out[k] = e
		}
	case []any:
		for i, e := range t {
			out[strconv.Itoa(i)] = e
		}
	}
	return out
}

// ensureRelay creates or updates the smart host route and points outgoing mail at it; without
// a relay it only undoes what it did before.
func (c *Client) ensureRelay(ctx context.Context, cfg Config) (string, string, error) {
	routes, err := c.all(ctx, "MtaRoute", nil)
	if err != nil {
		return "", "", err
	}
	var cur object
	for _, r := range routes {
		if r.str("name") == relayRoute {
			cur = r
		}
	}
	strat, err := c.singleton(ctx, "MtaOutboundStrategy")
	if err != nil {
		return "", "", err
	}
	via := map[string]any{"match": map[string]any{"0": map[string]any{"if": "is_local_domain(rcpt_domain)", "then": "'local'"}}, "else": "'" + relayRoute + "'"}
	direct := map[string]any{"match": map[string]any{"0": map[string]any{"if": "is_local_domain(rcpt_domain)", "then": "'local'"}}, "else": "'mx'"}
	isRoute := func(v any, want map[string]any) bool { return reflect.DeepEqual(normalize(v), normalize(want)) }

	if cfg.Relay == nil {
		if cur != nil && isRoute(strat["route"], via) {
			if err := c.update(ctx, "MtaOutboundStrategy", "singleton", map[string]any{"route": direct}); err != nil {
				return "", "", err
			}
			return StateUpdated, "relay desligado: a entrega volta a ser direta", nil
		}
		return StateOK, "entrega direta (sem relay)", nil
	}
	rl := cfg.Relay
	port := rl.Port
	if port == 0 {
		port = 587
	}
	fields := map[string]any{"host": rl.Host, "port": port, "protocol": "smtp", "implicitTls": port == 465}
	if rl.User != "" {
		fields["auth"] = map[string]any{"@type": "Basic", "username": rl.User, "secret": map[string]any{"@type": "EnvironmentVariable", "variableName": rl.PasswordEnv}}
	} else {
		fields["auth"] = map[string]any{"@type": "None"}
	}
	state := StateOK
	if cur == nil {
		fields["@type"], fields["name"] = "Relay", relayRoute
		if _, err := c.create(ctx, "MtaRoute", fields); err != nil {
			return "", "", err
		}
		state = StateCreated
	} else if !routeMatches(cur, fields) {
		if err := c.update(ctx, "MtaRoute", cur.str("id"), fields); err != nil {
			return "", "", err
		}
		state = StateUpdated
	}
	switch {
	case isRoute(strat["route"], via):
	case isRoute(strat["route"], direct):
		if err := c.update(ctx, "MtaOutboundStrategy", "singleton", map[string]any{"route": via}); err != nil {
			return "", "", err
		}
		if state == StateOK {
			state = StateUpdated
		}
	default:
		return StateWarning, "o relay existe, mas a regra de rotas de saída foi personalizada e não foi alterada", nil
	}
	return state, "", nil
}

func routeMatches(cur object, want map[string]any) bool {
	for k, v := range want {
		if !reflect.DeepEqual(normalize(cur[k]), normalize(v)) {
			return false
		}
	}
	return true
}

// userFields is the body that creates a mailbox account (the shape of the documentation's example).
func userFields(local, domID, password string) map[string]any {
	return map[string]any{
		"@type": "User", "name": local, "domainId": domID,
		"credentials":      map[string]any{"0": map[string]any{"@type": "Password", "secret": password}},
		"aliases":          map[string]any{},
		"memberGroupIds":   map[string]any{},
		"quotas":           map[string]any{},
		"roles":            map[string]any{"@type": "User"},
		"permissions":      map[string]any{"@type": "Inherit"},
		"encryptionAtRest": map[string]any{"@type": "Disabled"},
	}
}

// ReadRecords returns the DNS records the server wants for domain (its dnsZoneFile).
func (c *Client) ReadRecords(ctx context.Context, domain string) ([]Record, error) {
	if err := validate.Domain(domain); err != nil || domain == "" {
		return nil, fmt.Errorf("domínio inválido: %q", domain)
	}
	list, err := c.all(ctx, "Domain", map[string]any{"name": domain})
	if err != nil {
		return nil, err
	}
	for _, d := range list {
		if d.str("name") == domain {
			return ParseZone(d.str("dnsZoneFile"), domain), nil
		}
	}
	return nil, ErrNoDomain
}

// RandomPassword is a 24-character random password for a mailbox created by the panel.
func RandomPassword() (string, error) {
	b := make([]byte, 12)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// normalize turns a value into plain JSON types so maps built in Go compare with decoded ones.
func normalize(v any) any {
	b, err := json.Marshal(v)
	if err != nil {
		return v
	}
	var out any
	_ = json.Unmarshal(b, &out)
	return out
}

func cloneMap(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}
