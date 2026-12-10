package deploy

import (
	"context"
	"crypto/x509"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/viniciusdev772/br_panel/internal/store"
	"github.com/viniciusdev772/br_panel/internal/validate"
)

// lbMemberHealth is the in-memory health state tracked per member app.
type lbMemberHealth struct {
	healthy     bool
	consecFails int
	consecOK    int
	lastError   string
	lastCheck   time.Time
}

// lbState holds the in-memory health tracking for DNS load-balanced members and test hooks.
type lbState struct {
	mu      sync.Mutex
	members map[string]*lbMemberHealth // keyed by app name (each app belongs to at most one group)
	allDown map[string]bool            // keyed by domain: suppresses repeated all-down alert spam

	// Test hooks (nil in production).
	interval  time.Duration
	now       func() time.Time
	probe     func(ctx context.Context, domain, ip, path string, anyStatus bool) error
	probePort string
	rootCAs   *x509.CertPool
}

// LBMemberStatus describes one member of a DNS load-balancing group.
type LBMemberStatus struct {
	App       string    `json:"app"`
	Node      string    `json:"node"`
	PublicIP  string    `json:"public_ip,omitempty"`
	Leader    bool      `json:"leader"`
	Position  int       `json:"position"`
	Healthy   bool      `json:"healthy"`
	InDNS     bool      `json:"in_dns"`
	Fails     int       `json:"consecutive_failures"`
	LastError string    `json:"last_error,omitempty"`
	LastCheck time.Time `json:"last_check,omitempty"`
}

// LBGroupStatus is the live state of a DNS load-balancing group exposed by LBStatus and /api/lb*.
type LBGroupStatus struct {
	Domain        string           `json:"domain"`
	Leader        string           `json:"leader"`
	CreatedAt     time.Time        `json:"created_at"`
	Members       []LBMemberStatus `json:"members"`
	DNSConfigured bool             `json:"dns_configured"`
	DNSRecords    []string         `json:"dns_records,omitempty"`
	DNSError      string           `json:"dns_error,omitempty"`
}

func (d *Deployer) lbHealthOf(app string) lbMemberHealth {
	d.lb.mu.Lock()
	defer d.lb.mu.Unlock()
	if h, ok := d.lb.members[app]; ok {
		return *h
	}
	return lbMemberHealth{healthy: true}
}

func (d *Deployer) resetLBState(app string) {
	d.lb.mu.Lock()
	defer d.lb.mu.Unlock()
	if d.lb.members == nil {
		d.lb.members = map[string]*lbMemberHealth{}
	}
	d.lb.members[app] = &lbMemberHealth{healthy: true}
}

func (d *Deployer) dropLBState(app string) {
	d.lb.mu.Lock()
	defer d.lb.mu.Unlock()
	delete(d.lb.members, app)
}

func cleanLBDomain(domain string) string {
	return strings.ToLower(strings.TrimSuffix(strings.TrimSpace(domain), "."))
}

// LBAdd adds appName (the leader or one of its clones) to the DNS load-balancing group of domain.
// When appName is a clone, the clone receives the same domain (and extra domains) in the Nginx
// vhost of its own server without removing the domain from the leader, DNS is updated with one A
// record per healthy member (TTL 120 s), and certificates are requested on the clone's server.
func (d *Deployer) LBAdd(ctx context.Context, domain, appName string) (LBGroupStatus, error) {
	domain = cleanLBDomain(domain)
	appName = strings.TrimSpace(appName)
	if err := validate.Domain(domain); err != nil {
		return LBGroupStatus{}, fmt.Errorf("domínio inválido: %w", err)
	}
	if err := validate.Name(appName); err != nil {
		return LBGroupStatus{}, fmt.Errorf("nome de aplicação inválido: %w", err)
	}

	leader, ok := d.findDomainLeader(domain)
	if !ok {
		return LBGroupStatus{}, fmt.Errorf("nenhuma aplicação tem %q como domínio principal", domain)
	}
	if !leader.EdgeOnNode() {
		return LBGroupStatus{}, fmt.Errorf("a aplicação líder %s precisa ter borda no próprio servidor (edge=node) em um servidor remoto", leader.Name)
	}
	if _, err := d.nodePublicIP(leader.Node); err != nil {
		return LBGroupStatus{}, fmt.Errorf("líder %s: %w", leader.Name, err)
	}

	member, ok := d.Store.Get(appName)
	if !ok {
		return LBGroupStatus{}, fmt.Errorf("aplicação %q não encontrada: %w", appName, store.ErrNotFound)
	}
	if member.Name != leader.Name && member.ClonedFrom != leader.Name {
		return LBGroupStatus{}, fmt.Errorf("a aplicação %s não é um clone do líder %s", member.Name, leader.Name)
	}
	if !member.EdgeOnNode() {
		return LBGroupStatus{}, fmt.Errorf("a aplicação %s precisa ter borda no próprio servidor (edge=node) em um servidor remoto", member.Name)
	}
	if _, err := d.nodePublicIP(member.Node); err != nil {
		return LBGroupStatus{}, fmt.Errorf("membro %s: %w", member.Name, err)
	}
	if existing, inGroup := d.Store.LBGroupOfApp(member.Name); inGroup {
		if existing == domain {
			return LBGroupStatus{}, fmt.Errorf("%s já faz parte do balanceamento de %s: %w", member.Name, domain, store.ErrExists)
		}
		return LBGroupStatus{}, fmt.Errorf("%s já pertence ao balanceamento de %s", member.Name, existing)
	}
	if err := d.checkLBDistinctServer(domain, leader, member); err != nil {
		return LBGroupStatus{}, err
	}

	unlock, err := d.lockApp(ctx, member.Name)
	if err != nil {
		return LBGroupStatus{}, err
	}
	defer unlock()

	log := io.Writer(io.Discard)
	if lf, err := os.OpenFile(d.Paths.LogFile(member.Name), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o640); err == nil {
		defer lf.Close()
		log = lf
	}
	fmt.Fprintf(log, "\n== balanceamento DNS: adicionando %s (%s) a %s em %s ==\n",
		member.Name, member.Node, domain, time.Now().Format(time.RFC3339))

	// Configure the clone's own remote edge with the leader's domain and web options, keeping the
	// leader untouched in SQLite and on its own server.
	var (
		edgeApp   = member
		needVhost = member.Name != leader.Name
	)
	if needVhost {
		edgeApp.Domain = leader.Domain
		edgeApp.Web = leader.Web
	}

	edge, site, pubIP, err := d.prepareRemoteEdge(ctx, log, edgeApp)
	if err != nil {
		return LBGroupStatus{}, err
	}

	if _, err := d.Store.AddLBMember(domain, member.Name); err != nil {
		if needVhost {
			cctx, cancel := detached(time.Minute)
			defer cancel()
			d.removeRemoteEdge(cctx, log, edgeApp)
		}
		return LBGroupStatus{}, err
	}
	d.resetLBState(member.Name)

	if err := d.syncLBDNS(ctx, log, domain); err != nil {
		fmt.Fprintf(log, "AVISO: membro adicionado, mas a atualização do DNS falhou: %v\n", err)
	}
	if needVhost {
		d.issueRemoteEdgeCerts(ctx, log, edgeApp, edge, site, pubIP)
	}
	d.leavePanelEdge(ctx, log, edgeApp)

	fmt.Fprintf(log, "== %s agora atende %s no balanceamento DNS ==\n", member.Name, domain)
	d.Store.AddEvent("lb", domain, fmt.Sprintf("Membro %s (%s, %s) adicionado ao balanceamento de %s", member.Name, member.Node, pubIP, domain))
	return d.LBStatus(ctx, domain)
}

// LBRemove removes appName from the DNS load-balancing group of domain. The leader cannot be
// removed while other members remain. When a clone is removed, the vhost for domain is removed
// from its server and its A record is taken out of DNS.
func (d *Deployer) LBRemove(ctx context.Context, domain, appName string) error {
	domain = cleanLBDomain(domain)
	appName = strings.TrimSpace(appName)
	if err := validate.Domain(domain); err != nil {
		return fmt.Errorf("domínio inválido: %w", err)
	}
	if err := validate.Name(appName); err != nil {
		return fmt.Errorf("nome de aplicação inválido: %w", err)
	}

	g, ok := d.Store.GetLBGroup(domain)
	if !ok {
		return fmt.Errorf("nenhum balanceamento configurado para %s: %w", domain, store.ErrNotFound)
	}
	member, hasApp := d.Store.Get(appName)
	isLeader := g.Leader != "" && g.Leader == appName

	if err := d.Store.RemoveLBMember(domain, appName); err != nil {
		return err
	}
	d.dropLBState(appName)

	log := io.Writer(io.Discard)
	if hasApp {
		if lf, err := os.OpenFile(d.Paths.LogFile(appName), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o640); err == nil {
			defer lf.Close()
			log = lf
		}
	}
	fmt.Fprintf(log, "\n== balanceamento DNS: removendo %s de %s em %s ==\n", appName, domain, time.Now().Format(time.RFC3339))

	if hasApp && !isLeader {
		d.removeRemoteEdge(ctx, log, member)
	}

	if _, stillExists := d.Store.GetLBGroup(domain); stillExists {
		if err := d.syncLBDNS(ctx, log, domain); err != nil {
			fmt.Fprintf(log, "AVISO: membro removido, mas a atualização do DNS falhou: %v\n", err)
		}
	} else if leader, ok := d.findDomainLeader(domain); ok && leader.EdgeOnNode() {
		// Last member (leader) left the LB group: reconcile DNS back to the leader's single IP
		// so any stale LB-owned A records are cleaned up.
		if ip, err := d.nodePublicIP(leader.Node); err == nil {
			_ = d.setDNSAt(ctx, log, domain, []string{ip})
		}
	}

	d.Store.AddEvent("lb", domain, fmt.Sprintf("Membro %s removido do balanceamento de %s", appName, domain))
	return nil
}

// LBStatus returns the current members, public IPs, health state and live DNS A records (when a
// DNS integration is configured) for domain.
func (d *Deployer) LBStatus(ctx context.Context, domain string) (LBGroupStatus, error) {
	domain = cleanLBDomain(domain)
	g, ok := d.Store.GetLBGroup(domain)
	if !ok {
		return LBGroupStatus{}, fmt.Errorf("nenhum balanceamento configurado para %s: %w", domain, store.ErrNotFound)
	}
	return d.buildLBStatus(ctx, g), nil
}

// LBList returns the live status of every configured DNS load-balancing group.
func (d *Deployer) LBList(ctx context.Context) []LBGroupStatus {
	groups := d.Store.ListLBGroups()
	out := make([]LBGroupStatus, 0, len(groups))
	for _, g := range groups {
		out = append(out, d.buildLBStatus(ctx, g))
	}
	return out
}

func (d *Deployer) buildLBStatus(ctx context.Context, g store.LBGroup) LBGroupStatus {
	st := LBGroupStatus{
		Domain:    g.Domain,
		Leader:    g.Leader,
		CreatedAt: g.CreatedAt,
		Members:   make([]LBMemberStatus, 0, len(g.Members)),
	}
	ips, configured, dnsErr := d.listDNSAt(ctx, g.Domain)
	st.DNSConfigured = configured
	if dnsErr != nil {
		st.DNSError = dnsErr.Error()
	} else if len(ips) > 0 {
		st.DNSRecords = ips
	}
	inDNSSet := make(map[string]bool, len(ips))
	for _, ip := range ips {
		inDNSSet[ip] = true
	}

	healthyCount := 0
	for _, m := range g.Members {
		h := d.lbHealthOf(m.App)
		if h.healthy {
			healthyCount++
		}
	}

	for _, m := range g.Members {
		h := d.lbHealthOf(m.App)
		ms := LBMemberStatus{
			App:       m.App,
			Leader:    m.Leader,
			Position:  m.Position,
			Healthy:   h.healthy,
			Fails:     h.consecFails,
			LastError: h.lastError,
			LastCheck: h.lastCheck,
		}
		if a, ok := d.Store.Get(m.App); ok {
			ms.Node = a.Node
			if ip, err := d.nodePublicIP(a.Node); err == nil {
				ms.PublicIP = ip
			}
		}
		if configured && dnsErr == nil {
			ms.InDNS = ms.PublicIP != "" && inDNSSet[ms.PublicIP]
		} else {
			// When DNS is manual or unreadable, reflect whether this member should be in DNS
			// (healthy, or all members unhealthy so DNS kept the last state).
			ms.InDNS = h.healthy || healthyCount == 0
		}
		st.Members = append(st.Members, ms)
	}
	return st
}

// syncLBDNS reconciles DNS A records for domain (and the leader's extra domains) to match all
// currently healthy members of the group. Never sends an empty IP list: if every member is
// unhealthy, it leaves DNS untouched and returns nil.
func (d *Deployer) syncLBDNS(ctx context.Context, log io.Writer, domain string) error {
	g, ok := d.Store.GetLBGroup(domain)
	if !ok {
		return nil
	}
	ips := d.healthyLBIPs(g)
	if len(ips) == 0 {
		return nil // never strip the last A record
	}
	domains := []string{g.Domain}
	if leader, ok := d.Store.Get(g.Leader); ok {
		domains = siteDomains(leader)
		if len(domains) == 0 {
			domains = []string{g.Domain}
		}
	}
	var firstErr error
	for _, dom := range domains {
		if err := d.setDNSAt(ctx, log, dom, ips); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// healthyLBIPs collects the public IPv4 addresses of all healthy members in g.
func (d *Deployer) healthyLBIPs(g store.LBGroup) []string {
	var ips []string
	seen := map[string]bool{}
	for _, m := range g.Members {
		if !d.lbHealthOf(m.App).healthy {
			continue
		}
		a, ok := d.Store.Get(m.App)
		if !ok {
			continue
		}
		ip, err := d.nodePublicIP(a.Node)
		if err != nil || seen[ip] {
			continue
		}
		seen[ip] = true
		ips = append(ips, ip)
	}
	return ips
}

func (d *Deployer) findDomainLeader(domain string) (store.App, bool) {
	for _, a := range d.Store.List() {
		if cleanLBDomain(a.Domain) == domain {
			return a, true
		}
	}
	return store.App{}, false
}

func (d *Deployer) checkLBDistinctServer(domain string, leader, member store.App) error {
	if member.Name != leader.Name && member.Node == leader.Node {
		return fmt.Errorf("o servidor %s já atende este balanceamento com %s; cada membro precisa estar em um servidor diferente", member.Node, leader.Name)
	}
	if g, ok := d.Store.GetLBGroup(domain); ok {
		for _, m := range g.Members {
			if m.App == member.Name {
				continue
			}
			if other, ok := d.Store.Get(m.App); ok && other.Node == member.Node {
				return fmt.Errorf("o servidor %s já atende este balanceamento com %s; cada membro precisa estar em um servidor diferente", member.Node, other.Name)
			}
		}
	}
	return nil
}
