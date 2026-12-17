package deploy

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"

	"github.com/viniciusdev772/br_panel/internal/cloudflare"
	"github.com/viniciusdev772/br_panel/internal/nginx"
	"github.com/viniciusdev772/br_panel/internal/node"
	"github.com/viniciusdev772/br_panel/internal/store"
	"github.com/viniciusdev772/br_panel/internal/validate"
)

// nodePublicIP returns the public IPv4 known for the remote server name.
func (d *Deployer) nodePublicIP(name string) (string, error) {
	n, ok := d.Store.GetNode(name)
	if !ok {
		return "", fmt.Errorf("o servidor %q não existe mais no painel", name)
	}
	raw := strings.TrimSpace(n.PublicIP)
	if raw == "" {
		return "", fmt.Errorf("o servidor %s não tem IP público conhecido pelo painel; aguarde o agente reconectar ou confira em Servidores", name)
	}
	ip := net.ParseIP(raw)
	if ip == nil || ip.To4() == nil || ip.IsPrivate() || ip.IsLoopback() || ip.IsUnspecified() {
		return "", fmt.Errorf("o IP conhecido do servidor %s (%q) não é um IPv4 público válido; confira em Servidores", name, raw)
	}
	return ip.To4().String(), nil
}

// panelPublicIP returns this server's public IPv4 (configured in Settings or detected).
func (d *Deployer) panelPublicIP() (string, error) {
	if ip := strings.TrimSpace(d.Settings().PublicIP); ip != "" {
		return ip, nil
	}
	return cloudflare.ServerIP()
}

// lbDNSTTL is the low TTL (in seconds) used for DNS load-balanced A records (docs/adr/0011).
const lbDNSTTL = 120

// ensureDNSAt points domain's A record at ip using EnsureDNS (or Cloudflare settings when nil).
// Without a DNS integration configured it logs the manual A record and never fails the deploy.
func (d *Deployer) ensureDNSAt(ctx context.Context, log io.Writer, domain, ip string) {
	if validate.IsAutoDomain(domain) {
		return // sslip.io answers for itself; it is not a zone of the account
	}
	var (
		res string
		err error
	)
	if d.EnsureDNS != nil {
		res, err = d.EnsureDNS(ctx, domain, ip)
	} else {
		cf := cloudflare.New(d.Settings().CloudflareEmail, d.Settings().CloudflareToken)
		if cf != nil {
			res, err = cf.EnsureA(ctx, domain, ip)
		}
	}
	switch {
	case err != nil:
		fmt.Fprintf(log, "AVISO: não foi possível ajustar o DNS (%v). Crie ou atualize o registro A %s -> %s manualmente.\n", err, domain, ip)
	case res == "":
		fmt.Fprintf(log, "DNS não configurado no painel: crie o registro A %s -> %s no seu provedor de DNS.\n", domain, ip)
	default:
		fmt.Fprintf(log, "DNS: %s -> %s (%s)\n", domain, ip, res)
	}
}

// knownPublicIPs returns the public IPv4 addresses known to belong to the panel itself and every
// connected server in Store, so SetA can adopt or clean up legacy unmarked A records created before
// load balancing without ever touching third-party A records.
func (d *Deployer) knownPublicIPs() []string {
	seen := map[string]bool{}
	var out []string
	add := func(raw string) {
		raw = strings.TrimSpace(raw)
		ip := net.ParseIP(raw)
		if ip == nil || ip.To4() == nil || ip.IsPrivate() || ip.IsLoopback() || ip.IsUnspecified() {
			return
		}
		s := ip.To4().String()
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	if ip, err := d.panelPublicIP(); err == nil {
		add(ip)
	}
	for _, n := range d.Store.ListNodes() {
		add(n.PublicIP)
	}
	return out
}

// setDNSAt reconciles the set of A records for domain to ips using SetDNS (or Cloudflare settings
// when nil), passing knownPublicIPs as adopt. Without DNS integration configured it never fails:
// it logs and records an event with the exact A records the operator should maintain manually.
// When untouched foreign A records remain in the zone, it warns both in the log and the event feed.
func (d *Deployer) setDNSAt(ctx context.Context, log io.Writer, domain string, ips []string) error {
	if validate.IsAutoDomain(domain) {
		return nil
	}
	if len(ips) == 0 {
		return errors.New("a lista de IPs saudáveis está vazia; o DNS não foi alterado")
	}
	if log == nil {
		log = io.Discard
	}
	adopt := d.knownPublicIPs()
	var (
		res     string
		foreign []string
		err     error
	)
	if d.SetDNS != nil {
		res, foreign, err = d.SetDNS(ctx, domain, ips, adopt)
	} else {
		cf := cloudflare.New(d.Settings().CloudflareEmail, d.Settings().CloudflareToken)
		if cf != nil {
			res, foreign, err = cf.SetA(ctx, domain, ips, adopt, lbDNSTTL)
		}
	}
	if len(foreign) > 0 {
		msg := fmt.Sprintf("Registros A que o painel não conhece continuam no DNS de %s: %s. Eles recebem tráfego fora da verificação de saúde; remova-os se não forem seus.", domain, strings.Join(foreign, ", "))
		fmt.Fprintln(log, "AVISO: "+msg)
		d.Store.AddEventT("lb", "warn", "lb", domain, msg)
	}
	list := strings.Join(ips, ", ")
	switch {
	case err != nil:
		fmt.Fprintf(log, "AVISO: não foi possível ajustar os registros A de %s (%v). Mantenha manualmente: %s -> %s (TTL %d s).\n", domain, err, domain, list, lbDNSTTL)
		d.Store.AddEventT("", "warn", "lb", domain, fmt.Sprintf("Falha ao atualizar DNS de %s (%v). Registros A esperados: %s", domain, err, list))
		return err
	case res == "":
		msg := fmt.Sprintf("DNS não configurado no painel: mantenha os registros A de %s apontando para %s (TTL %d s)", domain, list, lbDNSTTL)
		fmt.Fprintln(log, msg)
		d.Store.AddEventT("", "info", "lb", domain, msg)
		return nil
	default:
		fmt.Fprintf(log, "DNS: %s -> %s (%s)\n", domain, list, res)
		return nil
	}
}

// listDNSAt returns the current A records published for domain when a DNS integration is configured.
func (d *Deployer) listDNSAt(ctx context.Context, domain string) ([]string, bool, error) {
	if validate.IsAutoDomain(domain) {
		return nil, false, nil
	}
	if d.ListDNS != nil {
		ips, err := d.ListDNS(ctx, domain)
		if err != nil {
			return nil, true, err
		}
		if ips == nil {
			return nil, false, nil
		}
		return ips, true, nil
	}
	cf := cloudflare.New(d.Settings().CloudflareEmail, d.Settings().CloudflareToken)
	if cf == nil {
		return nil, false, nil
	}
	ips, err := cf.ListA(ctx, domain)
	return ips, true, err
}

// siteDomains lists the main domain of a followed by its extra domains.
func siteDomains(a store.App) []string {
	out := make([]string, 0, 1+len(a.Web.Domains))
	if a.Domain != "" {
		out = append(out, a.Domain)
	}
	for _, x := range a.Web.Domains {
		out = append(out, x.Name)
	}
	return out
}

// EnsureEdgeTools installs nginx and certbot on srv when either is missing or was left
// half-configured by a failed install, so publishing a domain never stops at "nginx: executable
// file not found". where names the server in messages ("neste servidor", "no servidor x"). A srv
// without an Nginx edge (a test double, an old agent) is left alone: its caller reports that.
func EnsureEdgeTools(ctx context.Context, log io.Writer, srv node.Node, where string) error {
	edge, ok := srv.(node.Edge)
	if !ok {
		return nil
	}
	st, err := edge.NginxStatus(ctx, "")
	if err != nil {
		return fmt.Errorf("verificar Nginx %s: %w", where, err)
	}
	var missing []string
	if !st.Nginx {
		missing = append(missing, "nginx")
	}
	if !st.Certbot {
		missing = append(missing, "certbot")
	}
	if len(missing) == 0 {
		return nil
	}
	pk, ok := srv.(node.Packager)
	if !ok {
		return fmt.Errorf("instale %s manualmente %s: ele não suporta instalação automática de pacotes", strings.Join(missing, " e "), where)
	}
	fmt.Fprintf(log, "instalando %s %s…\n", strings.Join(missing, " e "), where)
	if err := pk.InstallPackages(ctx, log, missing); err != nil {
		return fmt.Errorf("instalar %s %s: %w", strings.Join(missing, ", "), where, err)
	}
	return nil
}

// prepareRemoteEdge ensures nginx and certbot are installed on a's remote server and applies its
// vhost. It does not touch DNS, certificates or the panel's own vhost, so callers (single-server
// edge or DNS load-balanced members) can reconcile DNS first and only then leave the panel
// (leavePanelEdge): when any step here fails, the panel's vhost still routes the domain.
func (d *Deployer) prepareRemoteEdge(ctx context.Context, log io.Writer, a store.App) (node.Edge, nginx.Site, string, error) {
	srv := d.serverFor(a)
	edge, ok := srv.(node.Edge)
	if !ok {
		return nil, nginx.Site{}, "", fmt.Errorf("o servidor %s não suporta borda Nginx: atualize o agente", a.Node)
	}
	pubIP, err := d.nodePublicIP(a.Node)
	if err != nil {
		return nil, nginx.Site{}, "", err
	}
	if err := EnsureEdgeTools(ctx, log, srv, "no servidor "+a.Node); err != nil {
		return nil, nginx.Site{}, "", err
	}

	site := d.site(a)
	if err := edge.NginxApply(ctx, log, site); err != nil {
		return nil, nginx.Site{}, "", fmt.Errorf("aplicar Nginx no servidor %s: %w", a.Node, err)
	}
	return edge, site, pubIP, nil
}

// leavePanelEdge removes the panel's own vhost of a once the edge on a's server took over (vhost
// applied there, DNS pointed at it). Containers on another server always answer on loopback as
// well (publishIPs), so they switch at once. Systemd instances still listening on the private
// network keep the panel's vhost: a deploy moves them right after (moveToNodeEdge), and outside a
// deploy the next one does, so the vhost on the server and the instances never disagree.
func (d *Deployer) leavePanelEdge(ctx context.Context, log io.Writer, a store.App) {
	if !a.IsDocker() && d.instanceHost(a) != "" {
		return
	}
	d.dropPanelVhost(ctx, log, a)
}

// dropPanelVhost removes the panel's vhost of a, if any; a failure only warns (the app then keeps
// listening on the private network, see viaPanel).
func (d *Deployer) dropPanelVhost(ctx context.Context, log io.Writer, a store.App) {
	if !d.nginx().Published(a.Name) {
		return
	}
	if err := d.nginx().Remove(ctx, log, a.Name); err != nil {
		fmt.Fprintf(log, "AVISO: não consegui remover o vhost antigo do painel: %v\n", err)
		return
	}
	fmt.Fprintf(log, "a borda do servidor %s assumiu %s: vhost do painel removido\n", a.Node, a.Domain)
}

// moveToNodeEdge finishes the switch of a systemd app to its own server's edge, after the deploy
// published there: the panel's vhost goes, the instances move from the private network to
// loopback (rolling restart) and the vhost on the server follows them. Containers never need it.
func (d *Deployer) moveToNodeEdge(ctx context.Context, log io.Writer, a store.App, m mountSetup) error {
	if !a.EdgeOnNode() || a.IsDocker() || d.instanceHost(a) == "" {
		return nil
	}
	d.dropPanelVhost(ctx, log, a)
	if d.instanceHost(a) != "" {
		return nil // the panel's vhost stayed: everything keeps using the private network
	}
	fmt.Fprintln(log, "as instâncias passam a escutar só em 127.0.0.1 no próprio servidor")
	for k := 0; k < a.Replicas; k++ {
		if err := d.writeInstance(a, k, m); err != nil {
			return err
		}
	}
	if err := d.restartInstances(ctx, a, log); err != nil {
		return err
	}
	return d.reloadSite(ctx, log, a)
}

// issueRemoteEdgeCerts requests missing Let's Encrypt certificates on edge for every non-auto
// domain of a and reapplies site when at least one certificate was issued. Certificate failures
// only warn so HTTP keeps working.
func (d *Deployer) issueRemoteEdgeCerts(ctx context.Context, log io.Writer, a store.App, edge node.Edge, site nginx.Site, pubIP string) {
	email := d.Settings().AcmeEmail
	if email == "" {
		fmt.Fprintln(log, "SSL não configurado: informe o e-mail do Let's Encrypt em Configurações para emitir certificados automaticamente.")
		return
	}
	anyIssued := false
	for _, dom := range siteDomains(a) {
		if validate.IsAutoDomain(dom) {
			fmt.Fprintf(log, "%s é um endereço automático (sslip.io): fica em HTTP. O Let's Encrypt limita os certificados do sslip.io inteiro (todos os usuários do mundo dividem a mesma cota), então o painel não pede um. Para HTTPS, use um domínio próprio.\n", dom)
			continue
		}
		issued, err := edge.NginxCert(ctx, log, dom, email)
		if err != nil {
			fmt.Fprintf(log, "AVISO: não foi possível emitir o certificado no servidor %s (%v). Confira se o DNS de %s aponta para %s; o site segue em HTTP e o próximo deploy tenta de novo.\n", a.Node, err, dom, pubIP)
			continue
		}
		if issued {
			anyIssued = true
		}
	}
	if anyIssued {
		if err := edge.NginxApply(ctx, log, site); err != nil {
			fmt.Fprintf(log, "AVISO: certificado emitido, mas não consegui recarregar o Nginx no servidor %s: %v\n", a.Node, err)
		}
	}
}

// publishRemoteEdge configures Nginx and Let's Encrypt on the app's own remote server
// (docs/adr/0011): ensures nginx and certbot are installed, applies the vhost on the server,
// points DNS at the server's public IP (or reconciles all healthy IPs when the domain belongs to a
// DNS load-balancing group), requests certificates (certificate errors only warn, keeping the site
// on HTTP) and only then removes the panel's old vhost, which routes the domain until here.
func (d *Deployer) publishRemoteEdge(ctx context.Context, log io.Writer, a store.App) error {
	edge, site, pubIP, err := d.prepareRemoteEdge(ctx, log, a)
	if err != nil {
		return err
	}
	if _, inLB := d.Store.GetLBGroup(a.Domain); inLB {
		_ = d.syncLBDNS(ctx, log, a.Domain)
	} else {
		for _, dom := range siteDomains(a) {
			d.ensureDNSAt(ctx, log, dom, pubIP)
		}
	}
	d.issueRemoteEdgeCerts(ctx, log, a, edge, site, pubIP)
	d.leavePanelEdge(ctx, log, a)
	return nil
}

// removeRemoteEdge best-effort deletes the vhost of a on its remote server (for example when
// switching back from node edge to panel edge, deleting the app or removing its domain).
func (d *Deployer) removeRemoteEdge(ctx context.Context, log io.Writer, a store.App) {
	if !a.Remote() {
		return
	}
	edge, ok := d.serverFor(a).(node.Edge)
	if !ok {
		return
	}
	if err := edge.NginxRemove(ctx, log, a.Name); err != nil {
		fmt.Fprintf(log, "AVISO: não consegui remover o vhost no servidor %s: %v\n", a.Node, err)
	}
}

// reloadSite updates the vhost on whichever server owns the edge of a (without issuing certs).
func (d *Deployer) reloadSite(ctx context.Context, log io.Writer, a store.App) error {
	if a.EdgeOnNode() {
		edge, ok := d.serverFor(a).(node.Edge)
		if !ok {
			return fmt.Errorf("o servidor %s não suporta borda Nginx: atualize o agente", a.Node)
		}
		return edge.NginxApply(ctx, log, d.site(a))
	}
	return d.nginx().Reload(ctx, log, d.site(a))
}

// errNoPanelIP avoids duplicating the fallback log text when panelPublicIP fails.
var errNoPanelIP = errors.New("não foi possível descobrir o IP público deste servidor")
