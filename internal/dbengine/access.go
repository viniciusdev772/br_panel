package dbengine

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net/netip"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/viniciusdev772/br_panel/internal/node"
	"github.com/viniciusdev772/br_panel/internal/store"
	"github.com/viniciusdev772/br_panel/internal/systemd"
)

// External access ("acesso externo") with a list of allowed addresses and TLS.
//
// Who may connect is enforced twice where the engine allows it: by a firewall table of its own
// (nftables, one table per database, loaded by a small oneshot unit so it survives reboots and
// works the same on the panel's server and on another one) and, for PostgreSQL, by pg_hba.conf.
// The firewall is applied BEFORE the port is opened, and a database that cannot get its firewall
// stays private. Nothing here touches the "brpanel" table the network agent keeps.

// MaxAllowedIPs bounds the list (the rules are regenerated and written as a whole).
const MaxAllowedIPs = 64

// AccessPolicy is the external-access policy of a database as the engines see it.
type AccessPolicy struct {
	Prefixes    []netip.Prefix // canonical allowed sources; empty with AnyIP false and Legacy false means none
	AnyIP       bool           // any address may connect (the admin confirmed it)
	TLS         bool
	TLSRequired bool
	// Legacy is a database that was public before the policy existed: any address, no TLS.
	Legacy bool
}

// everyone reports whether no source restriction applies.
func (p AccessPolicy) everyone() bool { return p.AnyIP || p.Legacy }

// ParseAllowedIPs reads a list of IPs and CIDR ranges separated by commas, spaces or new lines,
// and returns them in canonical form (a bare address becomes /32 or /128, host bits are cleared).
// "Everyone" (a /0 range) is refused: it must be asked for explicitly.
func ParseAllowedIPs(text string) ([]string, error) {
	seen := map[string]bool{}
	var out []string
	for _, f := range strings.FieldsFunc(text, func(r rune) bool { return r == ',' || r == ';' || r == ' ' || r == '\n' || r == '\r' || r == '\t' }) {
		if len(f) > 64 {
			return nil, fmt.Errorf("endereço inválido: %.20q…", f)
		}
		var p netip.Prefix
		if strings.Contains(f, "/") {
			var err error
			if p, err = netip.ParsePrefix(f); err != nil {
				return nil, fmt.Errorf("faixa de IP inválida: %q", f)
			}
		} else {
			a, err := netip.ParseAddr(f)
			if err != nil {
				return nil, fmt.Errorf("endereço IP inválido: %q", f)
			}
			if a.Zone() != "" {
				return nil, fmt.Errorf("endereço não permitido: %q", f)
			}
			p = netip.PrefixFrom(a, a.BitLen())
		}
		a := p.Addr().Unmap()
		if a.Zone() != "" || a.IsUnspecified() || a.IsMulticast() {
			return nil, fmt.Errorf("endereço não permitido: %q", f)
		}
		bits := p.Bits()
		if p.Addr().Is4In6() {
			bits -= 96
		}
		if bits <= 0 {
			return nil, fmt.Errorf("a faixa %q liberaria o mundo todo; para isso confirme \"qualquer IP\"", f)
		}
		c := netip.PrefixFrom(a, bits).Masked()
		if s := c.String(); !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	if len(out) > MaxAllowedIPs {
		return nil, fmt.Errorf("no máximo %d endereços", MaxAllowedIPs)
	}
	sort.Strings(out)
	return out, nil
}

func prefixesOf(ips []string) []netip.Prefix {
	var out []netip.Prefix
	for _, s := range ips {
		if p, err := netip.ParsePrefix(s); err == nil {
			out = append(out, p)
		}
	}
	return out
}

// accessPolicy reads the stored policy of d.
func (m *Manager) accessPolicy(d store.Database) AccessPolicy {
	a, ok := m.Store.GetDBAccess(d.Name)
	if !ok {
		return AccessPolicy{Legacy: true}
	}
	return AccessPolicy{Prefixes: prefixesOf(a.AllowedIPs), AnyIP: a.AnyIP, TLS: a.TLS, TLSRequired: a.TLSRequired}
}

// TLSSupported tells whether the panel can offer TLS for the database: PostgreSQL and MySQL/MariaDB
// that run as services (a container would need the certificate mounted into the image).
func TLSSupported(d store.Database) bool {
	return d.Runtime != store.RuntimeDocker && (Kind(d.Kind) == Postgres || Kind(d.Kind) == MySQL)
}

// sslActive: the engine serves TLS while the database is public and the policy asks for it.
func sslActive(inst Instance) bool {
	return inst.Public && inst.Access.TLS && TLSSupported(inst.Database)
}

// ---- engine configuration ----

// pgHBAPublicLines is the pg_hba.conf text for external clients: one line per allowed address
// (hostssl when TLS is on, so a client that does not encrypt is refused), or the whole IPv4 range
// for a database open to everyone. Addresses come from netip, never from the raw form text.
func pgHBAPublicLines(inst Instance) string {
	typ := "host"
	if sslActive(inst) {
		typ = "hostssl"
	}
	var srcs []string
	if inst.Access.everyone() {
		srcs = []string{"0.0.0.0/0"}
	} else {
		for _, p := range inst.Access.Prefixes {
			srcs = append(srcs, p.String())
		}
	}
	var b strings.Builder
	for _, s := range srcs {
		fmt.Fprintf(&b, "%s all all %s scram-sha-256 %s\n", typ, s, pgHBAMarker)
	}
	return b.String()
}

// pgSSLArgs are the postgres options that turn TLS on.
func pgSSLArgs(inst Instance) string {
	if !sslActive(inst) {
		return ""
	}
	return fmt.Sprintf(" -c ssl=on -c ssl_cert_file=%s -c ssl_key_file=%s", tlsCert(inst), tlsKey(inst))
}

// mysqlSSLArgs are the mysqld options that turn TLS on (and, when asked, make it mandatory).
func mysqlSSLArgs(inst Instance) string {
	if !sslActive(inst) {
		return ""
	}
	s := fmt.Sprintf(" --ssl-cert=%s --ssl-key=%s", tlsCert(inst), tlsKey(inst))
	if inst.Access.TLSRequired {
		s += " --require-secure-transport=ON"
	}
	return s
}

func tlsCert(inst Instance) string { return filepath.Join(inst.Dir, "server.crt") }
func tlsKey(inst Instance) string  { return filepath.Join(inst.Dir, "server.key") }

// ensureTLS creates the self-signed certificate once; both files are 0600 and owned by the
// database user (the key must not be readable by others for PostgreSQL to accept it).
func ensureTLS(r runner, inst Instance) error {
	if !sslActive(inst) {
		return nil
	}
	if _, err := r.readFile(tlsKey(inst)); err == nil {
		if _, err := r.readFile(tlsCert(inst)); err == nil {
			return nil
		}
	}
	certPEM, keyPEM, err := selfSigned(inst.Name)
	if err != nil {
		return err
	}
	if err := r.writeFile(tlsKey(inst), keyPEM, 0o600); err != nil {
		return err
	}
	return r.writeFile(tlsCert(inst), certPEM, 0o600)
}

func selfSigned(cn string) (certPEM, keyPEM []byte, err error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 120))
	if err != nil {
		return nil, nil, err
	}
	tpl := &x509.Certificate{
		SerialNumber: serial, Subject: pkix.Name{CommonName: cn, Organization: []string{"BR Panel"}},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().AddDate(10, 0, 0),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames: []string{cn},
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		return nil, nil, err
	}
	kb, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return nil, nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kb}), nil
}

// externalURL is the connection string for clients outside the server: with TLS asked for when
// the database serves it.
func (m *Manager) externalURL(d store.Database, e engine, inst Instance, host string) string {
	u := e.url(inst, host)
	if !d.Public || !TLSSupported(d) {
		return u
	}
	if pol := m.accessPolicy(d); pol.TLS {
		if Kind(d.Kind) == Postgres {
			return u + "?sslmode=require"
		}
		return u + "?ssl-mode=REQUIRED"
	}
	return u
}

// ---- firewall ----

func fwUnitName(db string) string { return "brpaneldbfw-" + db + ".service" }

func fwTable(db string) string { return "brpanel_db_" + strings.ReplaceAll(db, "-", "_") }

func (m *Manager) fwRulesFile(db string) string {
	return filepath.Join(m.DBRoot(), db, "firewall.nft")
}

// renderFirewall is the nftables script of one database: only the allowed sources (plus loopback
// and the private network between the servers) reach the port; everything else is dropped.
// A systemd database is judged in the input chain, a container database in the forward chain on
// the connection's original destination port (Docker rewrites the destination before the filter).
func renderFirewall(db string, port int, docker bool, allowed []netip.Prefix) string {
	t := fwTable(db)
	var v4, v6 []string
	v4 = append(v4, "127.0.0.0/8", node.WGNetwork.String())
	v6 = append(v6, "::1")
	for _, p := range allowed {
		if p.Addr().Is4() {
			v4 = append(v4, p.String())
		} else {
			v6 = append(v6, p.String())
		}
	}
	match := fmt.Sprintf("tcp dport %d", port)
	chain, hook := "input", "input"
	if docker {
		match = fmt.Sprintf("meta l4proto tcp ct original proto-dst %d", port)
		chain, hook = "forward", "forward"
	}
	var b strings.Builder
	b.WriteString("# Gerado pelo BR Panel — não edite.\n")
	fmt.Fprintf(&b, "table inet %s\ndelete table inet %s\n", t, t)
	fmt.Fprintf(&b, "table inet %s {\n\tchain %s {\n\t\ttype filter hook %s priority -10; policy accept;\n", t, chain, hook)
	fmt.Fprintf(&b, "\t\t%s ip saddr { %s } accept\n", match, strings.Join(v4, ", "))
	if len(v6) > 0 {
		fmt.Fprintf(&b, "\t\t%s ip6 saddr { %s } accept\n", match, strings.Join(v6, ", "))
	}
	fmt.Fprintf(&b, "\t\t%s drop\n\t}\n}\n", match)
	return b.String()
}

func renderFirewallUnit(db, nft, rules string) string {
	t := fwTable(db)
	return fmt.Sprintf("# Gerado pelo BR Panel — não edite.\n[Unit]\nDescription=BR Panel: firewall do banco %s\nDefaultDependencies=no\nBefore=network-pre.target\nWants=network-pre.target\n\n"+
		"[Service]\nType=oneshot\nRemainAfterExit=yes\nExecStart=\"%s\" -f \"%s\"\nExecStop=-\"%s\" delete table inet %s\n\n[Install]\nWantedBy=multi-user.target\n",
		db, systemd.Escape(nft), systemd.Escape(rules), systemd.Escape(nft), t)
}

// accessState is what Manager keeps for this file and dbstats.go.
type accessState struct {
	// LocalNode is how the panel's own server is driven (units and files); nil means node.Local.
	// Tests replace it.
	LocalNode node.Node
	stats     statsCache
}

// fwNode is the server a database's firewall lives on.
func (m *Manager) fwNode(d store.Database) node.Node {
	if d.Node != "" {
		return m.serverFor(d)
	}
	if m.LocalNode != nil {
		return m.LocalNode
	}
	return node.Local{}
}

// wantFirewall: a public database with a list of allowed sources.
func wantFirewall(d store.Database, p AccessPolicy) bool {
	return d.Public && !p.everyone() && len(p.Prefixes) > 0
}

// applyFirewall writes the rules and the unit and (re)loads them.
func (m *Manager) applyFirewall(ctx context.Context, d store.Database, p AccessPolicy) error {
	n := m.fwNode(d)
	var f finder = localFinder{}
	if d.Node != "" {
		f = runner{runUser: m.Settings().DBUser, rn: n, rdir: filepath.Join(m.DBRoot(), d.Name)}
	}
	nft := f.which([]string{"/usr/sbin", "/sbin", "/usr/local/sbin"}, "nft")
	if nft == "" {
		return errors.New("o programa nft não está instalado no servidor do banco; instale o pacote nftables para limitar os IPs")
	}
	rules := m.fwRulesFile(d.Name)
	unit := filepath.Join(m.Settings().UnitDir, fwUnitName(d.Name))
	body := renderFirewall(d.Name, d.Port, d.Runtime == store.RuntimeDocker, p.Prefixes)
	if err := n.WriteFile(rules, []byte(body), 0o644); err != nil {
		return fmt.Errorf("gravar as regras de firewall: %w", err)
	}
	if err := n.WriteFile(unit, []byte(renderFirewallUnit(d.Name, nft, rules)), 0o644); err != nil {
		return fmt.Errorf("gravar a unit do firewall: %w", err)
	}
	name := fwUnitName(d.Name)
	for _, args := range [][]string{{"daemon-reload"}, {"enable", name}, {"restart", name}} {
		if out, err := n.Ctl(args...); err != nil {
			return fmt.Errorf("firewall do banco (systemctl %s): %s", args[0], firstLine(strings.TrimSpace(out+" "+err.Error())))
		}
	}
	return nil
}

// removeFirewall takes the rules down and deletes their files (best effort: a missing one is fine).
func (m *Manager) removeFirewall(d store.Database) {
	n := m.fwNode(d)
	unit := filepath.Join(m.Settings().UnitDir, fwUnitName(d.Name))
	if !n.Exists(unit) {
		return
	}
	_, _ = n.Ctl("disable", "--now", fwUnitName(d.Name))
	_ = n.Remove(unit)
	_ = n.Remove(m.fwRulesFile(d.Name))
	_, _ = n.Ctl("daemon-reload")
}

// ---- changing the policy ----

// AccessOpts is what the "Acesso externo" form posts.
type AccessOpts struct {
	Public     bool
	AllowedIPs string // text: IPs and CIDRs separated by commas, spaces or new lines
	AnyIP      bool   // "qualquer IP" confirmed
	TLS        string // "" (on when the engine supports it), "on" or "off"
	// TLSRequired (MySQL/MariaDB) makes every TCP client use TLS, local apps included.
	TLSRequired bool
}

// AccessInfo is the policy as the screens show it.
type AccessInfo struct {
	Public       bool     `json:"public"`
	AllowedIPs   []string `json:"allowed_ips"`
	AnyIP        bool     `json:"any_ip"`
	Legacy       bool     `json:"legacy"` // public before the policy existed: open to every address
	TLS          bool     `json:"tls"`
	TLSSupported bool     `json:"tls_supported"`
	TLSRequired  bool     `json:"tls_required"`
	Firewall     bool     `json:"firewall"` // the rules are in place
}

// AccessOf reports a database's external-access policy.
func (m *Manager) AccessOf(d store.Database) AccessInfo {
	p := m.accessPolicy(d)
	out := AccessInfo{Public: d.Public, AllowedIPs: []string{}, AnyIP: p.AnyIP, Legacy: p.Legacy && d.Public,
		TLS: p.TLS && TLSSupported(d), TLSSupported: TLSSupported(d), TLSRequired: p.TLSRequired}
	for _, x := range p.Prefixes {
		out.AllowedIPs = append(out.AllowedIPs, x.String())
	}
	if wantFirewall(d, p) {
		out.Firewall = m.fwNode(d).Exists(filepath.Join(m.Settings().UnitDir, fwUnitName(d.Name)))
	}
	return out
}

// SetAccess turns external access on or off with its list of sources and TLS. Turning it on needs
// either a list of addresses or the explicit "qualquer IP" confirmation. The firewall is loaded
// before the port opens, and a failure leaves the database private.
func (m *Manager) SetAccess(ctx context.Context, name string, o AccessOpts) error {
	d, ok := m.Store.GetDatabase(name)
	if !ok {
		return errors.New("banco não encontrado")
	}
	ips, err := ParseAllowedIPs(o.AllowedIPs)
	if err != nil {
		return err
	}
	if o.Public && !o.AnyIP && len(ips) == 0 {
		return errors.New("informe os IPs que podem conectar (ex.: 203.0.113.7 ou 198.51.100.0/24) ou confirme que qualquer IP pode conectar")
	}
	if o.AnyIP {
		ips = nil
	}
	tls := TLSSupported(d)
	switch o.TLS {
	case "", "on":
		if o.TLS == "on" && !tls {
			return errors.New("TLS ainda não está disponível para este banco (só PostgreSQL e MySQL/MariaDB como serviço)")
		}
	case "off":
		tls = false
	default:
		return errors.New("valor de TLS inválido (use on ou off)")
	}
	required := o.TLSRequired && tls && Kind(d.Kind) == MySQL
	oldAcc, hadOld := m.Store.GetDBAccess(name)
	next := store.DBAccess{DB: name, AllowedIPs: ips, AnyIP: o.AnyIP, TLS: tls, TLSRequired: required}
	if !o.Public { // closing keeps the list the admin had typed
		if hadOld {
			next = oldAcc
		} else {
			next = store.DBAccess{DB: name, TLS: tls}
		}
	}
	if err := m.Store.SetDBAccess(next); err != nil {
		return err
	}
	rollback := func() {
		if hadOld {
			_ = m.Store.SetDBAccess(oldAcc)
		} else {
			_ = m.Store.DeleteDBAccess(name) // back to the legacy policy, which has no row
		}
	}
	tlsChanged := (hadOld && oldAcc.TLS) != next.TLS || (hadOld && oldAcc.TLSRequired) != next.TLSRequired
	pol := m.accessPolicy(d)
	d.Public = o.Public
	// 1. firewall first: nothing is exposed until it is loaded
	if wantFirewall(d, pol) {
		if err := m.applyFirewall(ctx, d, pol); err != nil {
			rollback()
			return err
		}
	}
	// 2. engine configuration and the port
	cur, _ := m.Store.GetDatabase(name)
	if cur.Public != o.Public {
		if err := m.SetPublic(name, o.Public); err != nil {
			return err
		}
	} else if o.Public {
		if err := m.reapplyAccess(ctx, name, tlsChanged); err != nil {
			return err
		}
	}
	// 3. a policy that needs no firewall takes the old one away
	if !wantFirewall(d, pol) {
		m.removeFirewall(d)
	}
	m.record("database", name, "Acesso externo: "+accessSummary(o.Public, ips, o.AnyIP))
	return nil
}

func accessSummary(public bool, ips []string, anyIP bool) string {
	switch {
	case !public:
		return "desativado"
	case anyIP:
		return "qualquer IP"
	}
	return "somente " + strings.Join(ips, ", ")
}

// reapplyAccess rewrites the engine's access files for a database that stays public. A TLS change
// restarts it; a change of addresses only reloads pg_hba.conf.
func (m *Manager) reapplyAccess(ctx context.Context, name string, restart bool) error {
	d, _ := m.Store.GetDatabase(name)
	if isDockerDB(d) { // the firewall is the only layer of a container database
		return nil
	}
	inst, e, bins, err := m.get(name)
	if err != nil {
		return err
	}
	if err := e.configure(m.runnerFor(inst), inst, bins); err != nil {
		return err
	}
	if !restart && Kind(d.Kind) == Postgres {
		c, err := m.engCtx(name)
		if err != nil {
			return err
		}
		_, err = c.sql(ctx, "postgres", "SELECT pg_reload_conf();\n")
		return err
	}
	if inst.Remote() {
		return m.remoteReapply(inst, e, bins)
	}
	if err := m.writeUnit(inst, e, bins); err != nil {
		return err
	}
	_, _ = systemd.Ctl("daemon-reload")
	if out, err := systemd.Ctl("restart", systemd.DBUnitName(name)); err != nil {
		return fmt.Errorf("%s", out)
	}
	return nil
}
