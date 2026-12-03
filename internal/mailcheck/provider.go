package mailcheck

import (
	"fmt"
	"net"
	"strings"
)

// Provider is a VPS provider recognized from the reverse DNS or the host name, with the steps to
// set the PTR record and to get outbound port 25. The links are the provider's own documentation;
// provider policies change, so the texts say "em geral" where it varies by account.
type Provider struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	PTRHow      string `json:"ptr_how"`
	PTRLink     string `json:"ptr_link,omitempty"`
	Port25      string `json:"port25"` // blocked | partial | open | unknown
	Port25How   string `json:"port25_how"`
	Port25Link  string `json:"port25_link,omitempty"`
	TicketReady bool   `json:"ticket_ready"` // PTR is only changed by a support ticket
	Ticket      string `json:"ticket,omitempty"`

	needles []string
}

var providers = []Provider{
	{ID: "aws", Name: "Amazon AWS (EC2)", needles: []string{"amazonaws.com", ".compute.internal"},
		PTRHow:  "Associe um Elastic IP à instância, crie antes o registro A de {host} e peça o DNS reverso no formulário \"Request to remove email sending limitations\" (ou, em algumas regiões, em EC2 > Elastic IPs > Actions > Update reverse DNS).",
		PTRLink: "https://docs.aws.amazon.com/AWSEC2/latest/UserGuide/Using_Elastic_Addressing_Reverse_DNS.html",
		Port25:  "blocked", Port25How: "A AWS limita a porta 25 de saída por padrão. Envie o formulário de remoção do limite (o mesmo do DNS reverso). Se preferir não esperar, use um relay como o Amazon SES pela porta 587.",
		Port25Link: "https://repost.aws/knowledge-center/ec2-port-25-throttle", TicketReady: true},
	{ID: "gcp", Name: "Google Cloud", needles: []string{"googleusercontent.com", "bc.googleusercontent.com"},
		PTRHow:  "No Google Cloud o DNS reverso da VM é definido no IP externo (Rede VPC > Endereços IP > editar > DNS público/PTR). Reserve o IP como estático antes.",
		PTRLink: "https://cloud.google.com/compute/docs/instances/create-ptr-record",
		Port25:  "blocked", Port25How: "O Google Cloud bloqueia a porta 25 de saída e não a libera. Use um relay (smarthost) pela porta 587.",
		Port25Link: "https://cloud.google.com/compute/docs/tutorials/sending-mail"},
	{ID: "azure", Name: "Microsoft Azure", needles: []string{"cloudapp.azure.com", "cloudapp.net", "azure.com"},
		PTRHow:  "No portal do Azure abra o IP público > Configuração > \"Nome do DNS reverso\" e informe {host}. O registro A precisa existir antes.",
		PTRLink: "https://learn.microsoft.com/azure/dns/dns-reverse-dns-for-azure-services",
		Port25:  "blocked", Port25How: "O Azure bloqueia a porta 25 de saída na maioria das assinaturas (liberada só em contratos Enterprise/MCA-E). Use um relay pela porta 587.",
		Port25Link: "https://learn.microsoft.com/azure/virtual-network/troubleshoot-outbound-smtp-connectivity"},
	{ID: "oracle", Name: "Oracle Cloud (OCI)", needles: []string{"oraclecloud.com", "oraclevcn.com"},
		PTRHow:      "A Oracle não oferece tela para o DNS reverso do IP público: abra um chamado de suporte pedindo o PTR.",
		Port25:      "blocked",
		Port25How:   "A Oracle bloqueia a porta 25 de saída em contas criadas depois de 23/06/2021. É possível pedir aumento de limite pelo suporte; mais rápido é usar um relay pela porta 587.",
		Port25Link:  "https://docs.oracle.com/en-us/iaas/releasenotes/changes/f7e95770-9844-43db-916c-6ccbaf2cfe24/",
		TicketReady: true},
	{ID: "digitalocean", Name: "DigitalOcean", needles: []string{"digitalocean.com", "digitaloceanspaces"},
		PTRHow:  "Na DigitalOcean o DNS reverso é automático: renomeie o Droplet para exatamente {host}. O registro A precisa existir.",
		PTRLink: "https://docs.digitalocean.com/products/networking/dns/how-to/",
		Port25:  "blocked", Port25How: "A DigitalOcean bloqueia as portas 25, 465 e 587 de saída em Droplets e não desbloqueia. Use um relay por uma porta que não seja dessas (2525 ou 2587, conforme o provedor do relay) ou por API.",
		Port25Link: "https://docs.digitalocean.com/support/why-is-smtp-blocked/"},
	{ID: "hetzner", Name: "Hetzner", needles: []string{"your-server.de", "hetzner"},
		PTRHow:  "No Hetzner Console abra o servidor > Rede > IP > \"Editar DNS reverso\" e informe {host}. O registro A precisa existir.",
		PTRLink: "https://docs.hetzner.com/networking/networks/faq/#how-do-i-set-the-reverse-dns-entry",
		Port25:  "blocked", Port25How: "A Hetzner Cloud bloqueia as portas 25 e 465 de saída. O desbloqueio pode ser pedido ao suporte depois do primeiro mês e da primeira fatura paga. Enquanto isso, use um relay pela porta 587.",
		Port25Link: "https://docs.hetzner.com/cloud/servers/faq/#why-can-i-not-send-any-mails-from-my-server"},
	{ID: "vultr", Name: "Vultr", needles: []string{"vultr.com", "vultrusercontent.com", "choopa.net"},
		PTRHow:  "No painel da Vultr abra a instância > Settings > IPv4 (ou IPv6) > \"Reverse DNS\" e informe {host}.",
		PTRLink: "https://docs.vultr.com/support/products/network/dns/how-do-i-configure-reverse-dns-for-my-vultr-instance",
		Port25:  "blocked", Port25How: "A Vultr bloqueia a porta 25 de saída por padrão; o desbloqueio é pedido por chamado e costuma ser negado para contas novas. Use um relay pela porta 587 se for negado.",
		Port25Link: "https://docs.vultr.com/support/products/compute/instances/why-is-smtp-blocked"},
	{ID: "linode", Name: "Linode (Akamai)", needles: []string{"linode.com", "linodeusercontent.com", "akamaitechnologies.com"},
		PTRHow:  "No Cloud Manager abra o Linode > aba Network > IP > \"Edit RDNS\" e informe {host}. O registro A precisa existir.",
		PTRLink: "https://techdocs.akamai.com/cloud-computing/docs/configure-rdns-reverse-dns-on-a-compute-instance",
		Port25:  "partial", Port25How: "Contas novas podem ter as portas 25, 465 e 587 de saída bloqueadas até pedir liberação ao suporte. Se a conta é antiga, pode já estar aberta.",
		Port25Link: "https://www.akamai.com/cloud/guides/running-a-mail-server/"},
	{ID: "contabo", Name: "Contabo", needles: []string{"contaboserver.net", "contabo"},
		PTRHow:  "No painel my.contabo.com abra \"Reverse DNS Management\" e informe {host} para o IP (caminho do próprio painel; se não aparecer, abra um chamado).",
		PTRLink: "https://my.contabo.com/rdns",
		Port25:  "unknown", Port25How: "A Contabo não é consistente: em alguns servidores a porta 25 de saída está aberta, em outros não. Se o teste acusar bloqueio, peça a liberação ao suporte ou use um relay pela porta 587.",
		TicketReady: true},
	{ID: "ovh", Name: "OVHcloud", needles: []string{"ovh.net", "ovh.us", "ovh.ca", "ovh.com", "ovhcloud"},
		PTRHow:  "No Espaço Cliente da OVH abra Bare Metal Cloud > IP, use o menu do IP > \"Alterar o reverso\" e informe {host}.",
		PTRLink: "https://help.ovhcloud.com/csm/en-ie-vps-configure-reverse-dns?id=kb_article_view&sysparm_article=KB0047679",
		Port25:  "unknown", Port25How: "A OVH varia por produto: em alguns a porta 25 de saída está aberta, em outros restrita. Se o teste acusar bloqueio, abra um chamado ou use um relay pela porta 587."},
	{ID: "hostinger", Name: "Hostinger", needles: []string{"hostinger", "hstgr.cloud", "hstgr.io"},
		PTRHow:      "Na Hostinger o DNS reverso é pedido por chamado de suporte (ou no hPanel, em VPS > Configurações > Nome do host, quando disponível).",
		Port25:      "open",
		Port25How:   "A Hostinger não bloqueia a porta 25 de saída nos VPS. Se o teste acusar bloqueio, confira o firewall do próprio VPS e fale com o suporte.",
		Port25Link:  "https://www.hostinger.com/support/7854530-is-smtp-port-25-blocked-on-vps/",
		TicketReady: true},
	{ID: "locaweb", Name: "Locaweb", needles: []string{"locaweb.com.br", "locaweb"},
		PTRHow:      "Na Locaweb o DNS reverso é pedido por chamado de suporte.",
		Port25:      "blocked",
		Port25How:   "O Cloud Server PRO da Locaweb tem filtro fixo na porta 25 de saída. Use a porta 587 (ou 2525) de um relay.",
		TicketReady: true},
	{ID: "magalu", Name: "Magalu Cloud", needles: []string{"magalu", "luizalabs"},
		PTRHow:      "Peça o DNS reverso pelo suporte da Magalu Cloud.",
		Port25:      "unknown",
		Port25How:   "Não há informação pública confiável sobre a porta 25 de saída da Magalu Cloud: confie no teste do painel. Se estiver bloqueada, pergunte ao suporte ou use um relay pela porta 587.",
		TicketReady: true},
}

// DetectProvider returns the provider whose domain appears in any of the names (reverse DNS, host
// name), or nil. Names are matched in lower case; the first name that matches wins.
func DetectProvider(names ...string) *Provider {
	for _, n := range names {
		n = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(n), "."))
		if n == "" {
			continue
		}
		for i := range providers {
			for _, nd := range providers[i].needles {
				if strings.Contains(n, nd) {
					p := providers[i]
					return &p
				}
			}
		}
	}
	return nil
}

// PTRRequest is the ready-to-send support text asking for the reverse DNS.
func PTRRequest(ip4, ip6, host string) string {
	ips := ip4
	if ip6 != "" {
		ips += " (and " + ip6 + ")"
	}
	return fmt.Sprintf("Please set the PTR/rDNS record of %s to %s. The matching A/AAAA record of %s already points to the same address. It is for a mail server, so a forward-confirmed reverse DNS is required.", ips, host, host)
}

// withTexts fills the {host} placeholders and the ticket text.
func (p *Provider) withTexts(ip4, ip6, host string) *Provider {
	if p == nil {
		return nil
	}
	q := *p
	q.PTRHow = strings.ReplaceAll(q.PTRHow, "{host}", host)
	q.Ticket = PTRRequest(ip4, ip6, host)
	return &q
}

// genericPTR says whether a reverse DNS name looks like the provider's default for the address
// (the IP written in the name, or words like compute, static, dynamic, vps, pool).
func genericPTR(name, ip string) bool {
	name = strings.ToLower(strings.TrimSuffix(name, "."))
	if name == "" {
		return false
	}
	if p := net.ParseIP(ip); p != nil && p.To4() != nil {
		o := p.To4()
		dash := fmt.Sprintf("%d-%d-%d-%d", o[0], o[1], o[2], o[3])
		dot := fmt.Sprintf("%d.%d.%d.%d", o[0], o[1], o[2], o[3])
		rev := fmt.Sprintf("%d.%d.%d.%d", o[3], o[2], o[1], o[0])
		dashRev := fmt.Sprintf("%d-%d-%d-%d", o[3], o[2], o[1], o[0])
		for _, s := range []string{dash, dot, rev, dashRev} {
			if strings.Contains(name, s) {
				return true
			}
		}
	}
	// Four numbers in the first label ("ec2-203-0-113-9" style) with any separator.
	first := strings.SplitN(name, ".", 2)[0]
	digitGroups, cur := 0, false
	for _, r := range first {
		if r >= '0' && r <= '9' {
			if !cur {
				digitGroups++
			}
			cur = true
		} else {
			cur = false
		}
	}
	if digitGroups >= 4 {
		return true
	}
	for _, w := range []string{"compute", "static", "dynamic", "dyn.", "dhcp", "vps", "pool", "broadband", "customer", "cust.", "clients.", "ec2-", "host-", "ip-"} {
		if strings.Contains(name, w) {
			return true
		}
	}
	return false
}
