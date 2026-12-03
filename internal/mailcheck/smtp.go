package mailcheck

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"
)

const (
	smtpTimeout   = 8 * time.Second
	certWarnAfter = 14 * 24 * time.Hour
)

// smtpConn is a minimal SMTP client: just enough to read replies and send fixed commands.
type smtpConn struct {
	c net.Conn
	r *bufio.Reader
}

func newSMTP(c net.Conn) *smtpConn { return &smtpConn{c: c, r: bufio.NewReader(c)} }

// reply reads one (possibly multi-line) reply and returns its code and lines without the code.
func (s *smtpConn) reply() (int, []string, error) {
	var lines []string
	for range 100 {
		_ = s.c.SetReadDeadline(time.Now().Add(smtpTimeout))
		l, err := s.r.ReadString('\n')
		l = strings.TrimRight(l, "\r\n")
		if err != nil && len(l) < 4 {
			return 0, lines, err
		}
		if len(l) < 4 {
			return 0, lines, fmt.Errorf("resposta SMTP inválida")
		}
		code, cerr := strconv.Atoi(l[:3])
		if cerr != nil {
			return 0, lines, fmt.Errorf("resposta SMTP inválida")
		}
		lines = append(lines, l[4:])
		if l[3] != '-' {
			return code, lines, nil
		}
	}
	return 0, lines, fmt.Errorf("resposta SMTP longa demais")
}

func (s *smtpConn) cmd(format string, a ...any) (int, []string, error) {
	_ = s.c.SetWriteDeadline(time.Now().Add(smtpTimeout))
	if _, err := fmt.Fprintf(s.c, format+"\r\n", a...); err != nil {
		return 0, nil, err
	}
	return s.reply()
}

func (s *smtpConn) close() {
	_ = s.c.SetWriteDeadline(time.Now().Add(time.Second))
	_, _ = fmt.Fprint(s.c, "QUIT\r\n")
	_ = s.c.Close()
}

func (in *Input) dialPort(ctx context.Context, port int) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, smtpTimeout)
	defer cancel()
	return in.Dialer.DialContext(ctx, "tcp4", net.JoinHostPort(in.IPv4, strconv.Itoa(port)))
}

func (in *Input) tlsConfig() *tls.Config {
	// The chain is verified by hand in certVerdict so the message can say what is wrong.
	return &tls.Config{ServerName: in.Host, InsecureSkipVerify: true, MinVersion: tls.VersionTLS10}
}

// certVerdict judges the certificate a server presented for host.
func certVerdict(in *Input, st tls.ConnectionState) (State, string, string) {
	if len(st.PeerCertificates) == 0 {
		return Error, "O servidor não apresentou certificado.", "Instale um certificado para " + in.Host + "."
	}
	leaf := st.PeerCertificates[0]
	inter := x509.NewCertPool()
	for _, c := range st.PeerCertificates[1:] {
		inter.AddCert(c)
	}
	now := in.Now()
	_, err := leaf.Verify(x509.VerifyOptions{DNSName: in.Host, Roots: in.Roots, Intermediates: inter, CurrentTime: now})
	if err != nil {
		var (
			hn  x509.HostnameError
			ua  x509.UnknownAuthorityError
			inv x509.CertificateInvalidError
		)
		switch {
		case asErr(err, &hn):
			return Error, fmt.Sprintf("O certificado não é válido para %s (vale para %s).", in.Host, strings.Join(leaf.DNSNames, ", ")), "Emita o certificado de " + in.Host + "; o nome do servidor de e-mail precisa estar nele."
		case asErr(err, &inv) && inv.Reason == x509.Expired:
			return Error, fmt.Sprintf("O certificado venceu em %s.", leaf.NotAfter.Format("02/01/2006")), "Renove o certificado; o painel faz isso sozinho quando o domínio está acessível pela porta 80."
		case asErr(err, &ua):
			return Error, "O certificado não é de uma autoridade confiável (autoassinado ou cadeia incompleta).", "Use o certificado Let's Encrypt do painel e garanta que a cadeia completa (fullchain) é a entregue."
		}
		return Error, "Certificado inválido: " + err.Error(), "Reemita o certificado de " + in.Host + "."
	}
	left := leaf.NotAfter.Sub(now)
	if left < certWarnAfter {
		return Warn, fmt.Sprintf("O certificado vence em %d dias (%s).", int(left.Hours()/24), leaf.NotAfter.Format("02/01/2006")), "A renovação deveria ter acontecido; confira se o domínio ainda responde na porta 80 e se o painel copiou o certificado novo para o servidor de e-mail."
	}
	return OK, fmt.Sprintf("Certificado válido para %s até %s.", in.Host, leaf.NotAfter.Format("02/01/2006")), ""
}

func asErr[T error](err error, target *T) bool {
	for err != nil {
		if t, ok := err.(T); ok {
			*target = t
			return true
		}
		u, ok := err.(interface{ Unwrap() error })
		if !ok {
			return false
		}
		err = u.Unwrap()
	}
	return false
}

// checkSMTP25 talks to the server's own port 25: greeting, EHLO and STARTTLS certificate.
func checkSMTP25(ctx context.Context, in *Input) (helo, tlsItem Item) {
	helo = Item{ID: "helo", Title: "Apresentação do servidor (porta 25)"}
	tlsItem = Item{ID: "tls25", Title: "Criptografia na porta 25 (STARTTLS)"}
	conn, err := in.dialPort(ctx, 25)
	if err != nil {
		helo.State = Error
		helo.Detail = fmt.Sprintf("Não consegui conectar na porta 25 de %s (%v). Sem ela ninguém entrega e-mail para você.", in.IPv4, err)
		helo.Fix = "Confira se o contêiner de e-mail está rodando e se o firewall do servidor e o do provedor liberam a porta 25 de entrada."
		tlsItem.State, tlsItem.Detail = Skip, "Depende de a porta 25 responder."
		return
	}
	s := newSMTP(conn)
	defer s.close()
	code, lines, err := s.reply()
	if err != nil || code != 220 {
		helo.State = Error
		helo.Detail = "A porta 25 abriu, mas o servidor não deu a saudação esperada (220)."
		helo.Fix = "Veja os registros do servidor de e-mail."
		tlsItem.State, tlsItem.Detail = Skip, "Depende da saudação do servidor."
		return
	}
	bannerHost := ""
	if f := strings.Fields(lines[0]); len(f) > 0 {
		bannerHost = lower(f[0])
	}
	ecode, elines, err := s.cmd("EHLO %s", in.Host)
	ehloHost := ""
	if err == nil && ecode == 250 && len(elines) > 0 {
		if f := strings.Fields(elines[0]); len(f) > 0 {
			ehloHost = lower(f[0])
		}
	}
	want := lower(in.Host)
	switch {
	case bannerHost != want || (ehloHost != "" && ehloHost != want):
		helo.State = Warn
		helo.Detail = fmt.Sprintf("O servidor se apresenta como %q (saudação) e %q (EHLO), mas o nome certo é %s. Servidores de destino comparam isso com o DNS reverso.", bannerHost, ehloHost, in.Host)
		helo.Fix = "Defina o nome do servidor (hostname) do e-mail como " + in.Host + "."
	default:
		helo.State = OK
		helo.Detail = fmt.Sprintf("O servidor se apresenta como %s, igual ao nome do DNS.", in.Host)
	}
	starttls := false
	for _, l := range elines {
		if strings.EqualFold(strings.TrimSpace(l), "STARTTLS") {
			starttls = true
		}
	}
	if !starttls {
		tlsItem.State = Error
		tlsItem.Detail = "O servidor não oferece STARTTLS na porta 25: o e-mail chegaria sem criptografia, e o Gmail avisa o destinatário."
		tlsItem.Fix = "Configure o certificado no servidor de e-mail."
		return
	}
	if c, _, err := s.cmd("STARTTLS"); err != nil || c != 220 {
		tlsItem.State, tlsItem.Detail = Error, "O servidor recusou iniciar a criptografia (STARTTLS)."
		tlsItem.Fix = "Configure o certificado no servidor de e-mail."
		return
	}
	tc := tls.Client(s.c, in.tlsConfig())
	hctx, cancel := context.WithTimeout(ctx, smtpTimeout)
	defer cancel()
	if err := tc.HandshakeContext(hctx); err != nil {
		tlsItem.State, tlsItem.Detail = Error, "Falha na negociação de criptografia: "+err.Error()
		tlsItem.Fix = "Confira o certificado do servidor de e-mail."
		return
	}
	tlsItem.State, tlsItem.Detail, tlsItem.Fix = certVerdict(in, tc.ConnectionState())
	if tlsItem.State == Error {
		// Receivers rarely validate the certificate on port 25 (opportunistic TLS): a warning here,
		// the hard error belongs to the ports users connect to.
		tlsItem.State = Warn
	}
	return
}

// checkImplicitTLS verifies the certificate on a port that starts TLS right away (465, 993).
func checkImplicitTLS(ctx context.Context, in *Input, port int, id, what string) Item {
	it := Item{ID: id, Title: fmt.Sprintf("Certificado da porta %d (%s)", port, what)}
	conn, err := in.dialPort(ctx, port)
	if err != nil {
		it.State = Error
		it.Detail = fmt.Sprintf("Não consegui conectar na porta %d: %v.", port, err)
		it.Fix = fmt.Sprintf("Confira se o servidor de e-mail está rodando e se o firewall do servidor e o do provedor liberam a porta %d.", port)
		return it
	}
	defer conn.Close()
	tc := tls.Client(conn, in.tlsConfig())
	hctx, cancel := context.WithTimeout(ctx, smtpTimeout)
	defer cancel()
	if err := tc.HandshakeContext(hctx); err != nil {
		it.State, it.Detail = Error, "Falha na negociação de criptografia: "+err.Error()
		it.Fix = "Confira o certificado do servidor de e-mail."
		return it
	}
	it.State, it.Detail, it.Fix = certVerdict(in, tc.ConnectionState())
	return it
}

// checkOpenRelay asks the server's own port 25 whether it would carry mail from a stranger to a
// third party. It stops at RCPT TO: no DATA is ever sent, so nothing is delivered.
func checkOpenRelay(ctx context.Context, in *Input) Item {
	it := Item{ID: "open-relay", Title: "Servidor fechado para estranhos (relay aberto)"}
	conn, err := in.dialPort(ctx, 25)
	if err != nil {
		it.State, it.Detail = Skip, "Não consegui conectar na porta 25 para testar."
		return it
	}
	s := newSMTP(conn)
	defer s.close()
	if c, _, err := s.reply(); err != nil || c != 220 {
		it.State, it.Detail = Skip, "O servidor não deu a saudação esperada."
		return it
	}
	if c, _, err := s.cmd("EHLO relaycheck.invalid"); err != nil || c != 250 {
		it.State, it.Detail = Skip, "O servidor não aceitou o EHLO."
		return it
	}
	ok := func(c int) bool { return c >= 200 && c < 300 }
	mc, _, err := s.cmd("MAIL FROM:<relaycheck@relaycheck.invalid>")
	if err != nil {
		it.State, it.Detail = Skip, "A conexão caiu durante o teste."
		return it
	}
	if ok(mc) {
		rc, _, err := s.cmd("RCPT TO:<relaycheck@example.net>")
		if err != nil {
			it.State, it.Detail = Skip, "A conexão caiu durante o teste."
			return it
		}
		if ok(rc) {
			_, _, _ = s.cmd("RSET")
			it.State = Error
			it.Detail = "O servidor aceitou entregar uma mensagem de um desconhecido para outro domínio. Qualquer um poderia usá-lo para mandar spam em seu nome e o IP entraria em listas de bloqueio."
			it.Fix = "Exija autenticação para enviar (porta 587/465) e desligue o relay para clientes sem login. Se o teste vem de uma rede liberada no servidor, revise a lista de redes confiáveis."
			return it
		}
	}
	it.State = OK
	it.Detail = "O servidor recusou receber e reenviar mensagem de um desconhecido para outro domínio (nada foi enviado no teste)."
	return it
}
